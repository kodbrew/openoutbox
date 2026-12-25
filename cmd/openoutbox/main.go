// Command openoutbox is the OpenOutbox service and its operator commands.
//
//	openoutbox serve                 API (gRPC / Connect) + sender; two or more replicas, one leader sends
//	openoutbox migrate               apply database migrations
//	openoutbox healthcheck           exit 0 when the local API answers (container health check)
//	openoutbox admin <command> ...   applications, sender rules, tokens and operator actions
//	openoutbox user password-link    a one-time password link for a locked-out admin (recovery)
//
// Configuration is read from the environment (OPENOUTBOX_*, see package env); every variable also has a _FILE form
// (Docker secret path).
package main

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"math"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"filippo.io/age"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/sesv2"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/emersion/go-smtp"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/acme"

	"github.com/kodbrew/openoutbox/internal/admin"
	"github.com/kodbrew/openoutbox/internal/api"
	"github.com/kodbrew/openoutbox/internal/auth"
	"github.com/kodbrew/openoutbox/internal/certs"
	"github.com/kodbrew/openoutbox/internal/cloudflare"
	"github.com/kodbrew/openoutbox/internal/db"
	"github.com/kodbrew/openoutbox/internal/dispatch"
	"github.com/kodbrew/openoutbox/internal/domains"
	"github.com/kodbrew/openoutbox/internal/dsn"
	"github.com/kodbrew/openoutbox/internal/env"
	"github.com/kodbrew/openoutbox/internal/feedback"
	"github.com/kodbrew/openoutbox/internal/limiter"
	"github.com/kodbrew/openoutbox/internal/obs"
	"github.com/kodbrew/openoutbox/internal/pepper"
	"github.com/kodbrew/openoutbox/internal/retention"
	"github.com/kodbrew/openoutbox/internal/sched"
	"github.com/kodbrew/openoutbox/internal/secretbox"
	"github.com/kodbrew/openoutbox/internal/sendctl"
	"github.com/kodbrew/openoutbox/internal/ses"
	"github.com/kodbrew/openoutbox/internal/smtpsrv"
	"github.com/kodbrew/openoutbox/internal/store"
	"github.com/kodbrew/openoutbox/internal/token"
	"github.com/kodbrew/openoutbox/internal/vaultcopy"
)

var version = "dev" // set with -ldflags "-X main.version=<sha>"

// processStart is when this process started: the admin UI's first-run window counts from it.
var processStart = time.Now()

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	// Operator commands log with the plain JSON logger; serve initialises full telemetry (spans, metrics) itself.
	log := obs.NewLogger(os.Stdout, obs.ParseLevel(os.Getenv("LOG_LEVEL")))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var err error
	switch os.Args[1] {
	case "serve":
		err = serve(ctx)
	case "migrate":
		err = migrate(ctx)
	case "admin":
		err = adminCmd(ctx, os.Args[2:], os.Stdout)
	case "user":
		err = userCmd(ctx, os.Args[2:], os.Stdout)
	case "healthcheck":
		err = healthcheck()
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		log.Error("openoutbox failed", obs.Err(err), slog.String("event", "process.error"))
		os.Exit(1)
	}
}

// apiMux is the API listener's routes: the API and /healthz. The admin UI, its first-run setup included, is served
// only on its own listener (admin.Server.Routes).
func apiMux(apiSrv *api.Server) *http.ServeMux {
	mux := http.NewServeMux()
	api.Mount(mux, apiSrv) // openoutbox.v1 and the legacy kodbrew.mail.v1 service names
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	return mux
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: openoutbox serve | migrate | healthcheck | user password-link [flags] | admin <noop|app-create|app-from-name|rule-add|reserve|domain-set|domain-dns|token-create|token-revoke|reputation-reset|zone-allow|unsuppress|pause|resume|limit-set> [flags]")
}

// devMode: OPENOUTBOX_ENV=development (KB_ENV=development is accepted for compatibility).
func devMode() bool { return env.Get("ENV") == "development" || os.Getenv("KB_ENV") == "development" }

// limiterConfig is the sending state machine's configuration, the same in the leader's limiter and in every replica's
// view of the shared state (send_control). The rate comes from sendctl.Settings.
func limiterConfig() limiter.Config {
	return limiter.Config{WarmupStart: 1, WarmupStep: 30 * time.Second, CooldownBase: 60 * time.Second, CooldownMax: 15 * time.Minute}
}

// keepWaiting is the order in which a setting that stopped the queue can be removed without releasing the waiting mail.
const keepWaiting = "to keep waiting mail where it is, run `openoutbox migrate`, then `openoutbox admin pause -by <name> -reason <text>`, " +
	"and only then remove the setting and start; without the pause, waiting mail goes out at once"

// sendSettings is the environment's part of the sending limits (sendctl.Settings.Rate and Daily decide what applies).
// A limit that is not a number is left out, with a warning for the log. One of 0 or less is an error: earlier releases
// stopped the queue with it, so taking it as "automatic" could release mail that was meant to wait. The settings
// returned with an error have the automatic value in its place.
func sendSettings() (s sendctl.Settings, warnings []string, err error) {
	s = sendctl.Settings{SES: env.Get("SENDER") == "ses", Relay: env.Get("SMTP_LISTEN") != "",
		RelayRate: env.Float("RELAY_RATE", 2), RelayDaily: env.Int("RELAY_DAILY", 5000)}
	for _, name := range []string{"RELAY_RATE", "RELAY_DAILY"} {
		_, _, _, ferr := env.Lookup(name)
		err = errors.Join(err, ferr)
	}
	for _, v := range []struct {
		name string
		def  float64
		dst  *float64
	}{
		{"MAX_RATE", 0, &s.MaxRate},
		{"ACCOUNT_DAILY", 50000, &s.AccountDaily},
	} {
		*v.dst = v.def
		raw, _, _, ferr := env.Lookup(v.name)
		err = errors.Join(err, ferr)
		if raw = strings.TrimSpace(raw); raw == "" {
			continue
		}
		f, perr := strconv.ParseFloat(raw, 64)
		switch {
		case errors.Is(perr, strconv.ErrSyntax) || math.IsNaN(f) || math.IsInf(f, 1):
			warnings = append(warnings, fmt.Sprintf("%s is not a number (%q): the automatic value is used", env.Name(v.name), raw))
		case f <= 0:
			err = errors.Join(err, fmt.Errorf("%s must be above 0, not %s: %s", env.Name(v.name), raw, keepWaiting))
		default:
			*v.dst = f
		}
	}
	return s, warnings, err
}

// sharedControl is the send_control reader / writer.
func sharedControl(st *store.Store, settings sendctl.Settings, log *slog.Logger) *sendctl.Shared {
	return &sendctl.Shared{Store: st, Limits: limiterConfig(), Settings: settings, Log: log}
}

// operatorControl is sharedControl for a command: pausing must work whatever is wrong with the limits' settings, which
// serve reports.
func operatorControl(st *store.Store, log *slog.Logger) *sendctl.Shared {
	settings, _, _ := sendSettings()
	return sharedControl(st, settings, log)
}

// reportWait is how long a bounce report waits for room in the account's limits before it is given up.
const reportWait = 6 * time.Hour

// reportSender sends the relay's bounce reports within the account's limits: each waits for its turn, and is counted.
type reportSender struct {
	ses.Sender
	ctl *sendctl.Shared
	log *slog.Logger
	one chan struct{} // capacity 1: the reports stand in line one at a time, so many bounces do not push mail back
}

func (r reportSender) Send(ctx context.Context, m ses.Raw) (string, error) {
	wctx, cancel := context.WithTimeout(ctx, reportWait)
	defer cancel()
	select {
	case r.one <- struct{}{}:
		defer func() { <-r.one }()
	case <-wctx.Done():
		return "", wctx.Err()
	}
	if err := r.ctl.TakeReport(wctx, len(m.To)); err != nil {
		return "", err
	}
	id, err := r.Sender.Send(ctx, m)
	if err != nil {
		return id, err
	}
	if cerr := store.Persist(ctx, time.Now().Add(time.Minute), func(ctx context.Context) error {
		return r.ctl.Store.ReportSent(ctx, len(m.To))
	}); cerr != nil {
		r.log.WarnContext(ctx, "bounce report not counted against the daily limit", obs.Err(cerr), slog.String("event", "relay.dsn_not_counted"))
	}
	return id, nil
}

// openServeStore is serve's openStore: with OPENOUTBOX_AUTO_MIGRATE=true it applies pending migrations first (before
// the pepper check, which needs its table), and it may generate the pepper. The operator commands never migrate.
func openServeStore(ctx context.Context, log *slog.Logger, extra ...db.Option) (*store.Store, []byte, func(), error) {
	autoMigrate, err := env.Bool("AUTO_MIGRATE", false)
	if err != nil {
		return nil, nil, nil, err
	}
	if autoMigrate && env.Get("DB_POOLER") == "1" {
		return nil, nil, nil, errors.New("OPENOUTBOX_AUTO_MIGRATE needs a direct database connection, not a pooler: " +
			"unset OPENOUTBOX_DB_POOLER, or run `openoutbox migrate` over a direct connection instead")
	}
	return openStore(ctx, true, autoMigrate, log, extra...)
}

// openStore opens the database and the store with the resolved token pepper (resolvePepper), which it also returns
// for the other keys derived from it (secretbox). Only serve passes generate and migrate; operator commands never
// create a pepper or change the schema.
func openStore(ctx context.Context, generate, migrate bool, log *slog.Logger, extra ...db.Option) (*store.Store, []byte, func(), error) {
	url, err := env.String("DATABASE_URL", "")
	if err != nil || url == "" {
		return nil, nil, nil, errors.Join(errors.New("OPENOUTBOX_DATABASE_URL (or _FILE) is required"), err)
	}
	explicit, err := env.String("TOKEN_PEPPER", "")
	if err != nil {
		return nil, nil, nil, err
	}
	if explicit != "" && len(explicit) < pepper.MinLen { // refused before connecting, as before
		return nil, nil, nil, errors.New("OPENOUTBOX_TOKEN_PEPPER (or _FILE) of 32+ characters is required")
	}
	opts := extra
	if env.Get("DB_POOLER") == "1" {
		opts = append(opts, db.WithPooler())
	}
	pool, err := db.Open(ctx, url, opts...)
	if err != nil {
		return nil, nil, nil, err
	}
	if migrate {
		if err := applyMigrations(ctx, pool, log); err != nil {
			pool.Close()
			return nil, nil, nil, err
		}
	}
	p, err := resolvePepper(ctx, pool, generate, log)
	if err != nil {
		pool.Close()
		return nil, nil, nil, err
	}
	return store.New(pool, p), p, pool.Close, nil
}

// resolvePepper is the one place the token pepper is read: OPENOUTBOX_TOKEN_PEPPER (or _FILE) when set, otherwise the
// file in OPENOUTBOX_DATA_DIR (generated by serve when the database has no pepper yet), always checked against the
// database's fingerprint (package pepper).
func resolvePepper(ctx context.Context, pool *pgxpool.Pool, generate bool, log *slog.Logger) ([]byte, error) {
	explicit, err := env.String("TOKEN_PEPPER", "")
	if err != nil {
		return nil, err
	}
	dir, err := env.String("DATA_DIR", pepper.DefaultDataDir)
	if err != nil {
		return nil, err
	}
	return pepper.Resolve(ctx, pool, pepper.Options{Explicit: explicit, Dir: dir, Generate: generate, Log: log})
}

// dnsResolver is the resolver of the domain checks and the record lists: DNS over HTTPS through HTTPS_PROXY with
// OPENOUTBOX_DNS_DOH_URL (for hosts without direct DNS), the system's resolver otherwise. A bad URL stops the start.
func dnsResolver(log *slog.Logger) (domains.Resolver, error) {
	raw, err := env.String("DNS_DOH_URL", "")
	if err != nil {
		return nil, err
	}
	res, err := domains.ResolverFromURL(raw, log)
	if err != nil {
		return nil, fmt.Errorf("%s %w (for example https://cloudflare-dns.com/dns-query)", env.Name("DNS_DOH_URL"), err)
	}
	return res, nil
}

// cmdLogger is an operator command's logger: standard error, so that standard output keeps only the command's result.
func cmdLogger() *slog.Logger {
	return obs.NewLogger(os.Stderr, obs.ParseLevel(os.Getenv("LOG_LEVEL")))
}

// applyMigrations is the one migration path of `migrate` and of serve's OPENOUTBOX_AUTO_MIGRATE (db.Migrate: under a
// session advisory lock, so parallel starts apply them once). It logs the versions at INFO, also when nothing ran.
func applyMigrations(ctx context.Context, pool *pgxpool.Pool, log *slog.Logger) error {
	r, err := db.Migrate(ctx, pool)
	if err != nil {
		return err
	}
	log.InfoContext(ctx, "applied migrations", slog.Int64("from_version", r.From), slog.Int64("to_version", r.To),
		slog.Int("migration_count", r.Applied), slog.String("event", "db.migrated"))
	return nil
}

func migrate(ctx context.Context) error {
	url, err := env.String("DATABASE_URL", "")
	if err != nil || url == "" {
		return errors.Join(errors.New("OPENOUTBOX_DATABASE_URL (or _FILE) is required"), err)
	}
	pool, err := db.Open(ctx, url) // direct connection, not through the pooler
	if err != nil {
		return err
	}
	defer pool.Close()
	return applyMigrations(ctx, pool, cmdLogger())
}

// logSender is the sender for development and the test environment: it logs and never calls SES.
type logSender struct{ log *slog.Logger }

func (l logSender) Send(_ context.Context, m ses.Raw) (string, error) {
	l.log.Info("message not sent (OPENOUTBOX_SENDER=log)", slog.Int("rcpt_count", len(m.To)), slog.Int("bytes", len(m.Data)), slog.String("event", "message.dry_run"))
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return "dry-" + hex.EncodeToString(b), nil
}

func serve(ctx context.Context) error {
	tel, err := obs.Init(ctx, version)
	if err != nil {
		return fmt.Errorf("telemetry: %w", err)
	}
	defer func() {
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = tel.Shutdown(sctx) // flush spans and metrics
	}()
	log := tel.Logger()
	metricsPrefix, err := obs.MetricsPrefix(env.Get("METRICS_PREFIX"))
	if err != nil {
		return fmt.Errorf("%s: %w", env.Name("METRICS_PREFIX"), err)
	}
	metrics := obs.NewMetrics(tel.MeterProvider(), metricsPrefix)

	settings, warnings, err := sendSettings() // before a migration: a wrong setting must not leave a half-done upgrade
	if err != nil {
		return err
	}
	for _, w := range warnings {
		log.Warn(w, slog.String("event", "sender.setting_ignored"))
	}
	st, tokenPepper, closeDB, err := openServeStore(ctx, log, db.WithTracer(obs.DBTracer()))
	if err != nil {
		return err
	}
	defer closeDB()

	var sender ses.Sender
	var feedbackSQS feedback.SQS
	var sesDomains domains.SES
	var sesAccount sendctl.AccountAPI
	switch mode := env.Get("SENDER"); mode {
	case "ses":
		region, _ := env.String("SES_REGION", "eu-central-1")
		// Credentials: the standard chain (AWS_SHARED_CREDENTIALS_FILE pointing at a Docker secret in production).
		// obs.Transport: client spans and out_count / out_ms; the base transport honours HTTPS_PROXY (an egress proxy).
		// Timeout is only a backstop: every call has its own deadline (the sender 30 s, the relay smtpsrv.RelaySendTimeout).
		httpClient := &http.Client{Transport: obs.Transport(http.DefaultTransport), Timeout: smtpsrv.RelaySendTimeout + 30*time.Second}
		awsCfg, err := config.LoadDefaultConfig(ctx, config.WithRegion(region), config.WithHTTPClient(httpClient))
		if err != nil {
			return fmt.Errorf("aws config: %w", err)
		}
		sesClient := sesv2.NewFromConfig(awsCfg)
		sender = ses.Client{API: sesClient}
		sesDomains = sesClient
		sesAccount = sesClient
		feedbackSQS = sqs.NewFromConfig(awsCfg)
	case "log", "":
		sender = logSender{log: log}
	default:
		return fmt.Errorf("OPENOUTBOX_SENDER must be ses or log, not %q", mode)
	}

	host, _ := os.Hostname()
	rb := make([]byte, 4)
	_, _ = rand.Read(rb)
	holder := host + "-" + hex.EncodeToString(rb)

	limCfg := limiterConfig()
	limCfg.OnChange = func(from, to limiter.State, at time.Time) {
		log.Warn("sending state changed", slog.String("from", string(from)), slog.String("to_state", string(to)), slog.String("event", "sender.state"))
		metrics.State(string(to))
	}
	ctl := sharedControl(st, settings, log)
	limCfg.MaxRate = ctl.Settings.Rate(store.SendControl{}).Applied // until the first read of the shared state
	lim := limiter.New(limCfg, time.Now())
	// One SES configuration set (OPENOUTBOX_SES_CONFIG_SET) routes delivery events to SNS → SQS; the application is
	// told apart by its message tag (ses.TagApp). Empty: no configuration set, no events.
	configSet, _ := env.String("SES_CONFIG_SET", "")
	d := dispatch.New(dispatch.Config{Holder: holder, Metrics: metrics, Control: ctl,
		ConfigSetFor: func(string) string { return configSet }},
		st, lim, sched.New(sched.Config{Starve: 10 * time.Minute, StarveEvery: time.Second}), sender, log)

	obs.Go(ctx, "queue-report", d.Report)
	if sesAccount != nil { // the leader reads the account's sending rate and 24-hour quota every 15 minutes
		obs.Go(ctx, "account-quota", func(ctx context.Context) { ctl.RunAccountRefresh(ctx, sesAccount, d.Leader, 15*time.Minute) })
	}

	// The SMTP relay (a mail server's outgoing human mail) sends during the transaction, outside the sender's queue: its
	// rate is held by the relay application's limits and the mail server's own throttle; SES throttling answers 451 and
	// the mail server retries.
	apiSrv := &api.Server{Store: st, Log: log, TestAllow: api.TestAllow(strings.Split(env.Get("TEST_ALLOW"), ",")...), Metrics: metrics, Sender: sender,
		ConfigSetFor: func(string) string { return configSet }, Control: ctl}
	mux := apiMux(apiSrv)
	addr, _ := env.String("LISTEN", ":8080")
	// Telemetry outermost, the mux directly inside it (route templates); continues an incoming traceparent.
	srv := &http.Server{Addr: addr, Handler: obs.Middleware(mux, obs.MiddlewareOptions{}), ReadHeaderTimeout: 10 * time.Second, MaxHeaderBytes: 64 << 10}
	srv.Protocols = new(http.Protocols)
	srv.Protocols.SetHTTP1(true)
	srv.Protocols.SetUnencryptedHTTP2(true) // gRPC inside the internal overlay network (h2c)

	errc := make(chan error, 3)
	// SMTP submission: enabled when OPENOUTBOX_SMTP_LISTEN is set. Certificate: OPENOUTBOX_SMTP_ACME=1 obtains it from Let's
	// Encrypt (DNS-01 on Cloudflare; the leader renews, every replica serves it from Postgres), otherwise a file pair.
	var smtpSrv *smtp.Server
	var acmeMgr *certs.Manager
	if smtpAddr, _ := env.String("SMTP_LISTEN", ""); smtpAddr != "" {
		domain, _ := env.String("SMTP_DOMAIN", "")
		if domain == "" {
			return errors.New("OPENOUTBOX_SMTP_DOMAIN (the submission host name in the greeting and the certificate) is required with OPENOUTBOX_SMTP_LISTEN")
		}
		// OPENOUTBOX_SMTP_ALT_NAMES: further host names (comma separated) on the ACME certificate, so one endpoint answers
		// under an old and a new name. A file certificate covers whatever names it was issued for.
		var altNames []string
		for _, n := range strings.Split(env.Get("SMTP_ALT_NAMES"), ",") {
			if n = strings.TrimSpace(n); n != "" {
				altNames = append(altNames, n)
			}
		}
		var getCert func(*tls.ClientHelloInfo) (*tls.Certificate, error)
		if env.Get("SMTP_ACME") == "1" {
			box, err := secretbox.New(tokenPepper, "acme")
			if err != nil {
				return err
			}
			cfToken, err := env.String("CLOUDFLARE_TOKEN", "")
			if err != nil || cfToken == "" {
				return errors.Join(errors.New("OPENOUTBOX_CLOUDFLARE_TOKEN (or _FILE) is required with OPENOUTBOX_SMTP_ACME=1"), err)
			}
			outbound := &http.Client{Transport: obs.Transport(http.DefaultTransport), Timeout: 30 * time.Second}
			directory, _ := env.String("ACME_DIRECTORY", certs.LetsEncrypt)
			acmeMgr = &certs.Manager{
				Domain: domain, AltNames: altNames, Store: st, Box: box, Log: log,
				DNS:    cloudflare.ACMEDNS{Client: &cloudflare.Client{Token: cfToken, HTTP: outbound, Log: log}},
				Client: &acme.Client{DirectoryURL: directory, HTTPClient: outbound},
			}
			getCert = (&certs.Source{Domain: domain, Store: st, Box: box}).GetCertificate
		} else {
			certFile, _ := env.String("SMTP_CERT_PATH", "")
			keyFile, _ := env.String("SMTP_KEY_PATH", "")
			files, err := smtpsrv.NewCertReloader(certFile, keyFile)
			if err != nil {
				return fmt.Errorf("smtp: %w", err)
			}
			getCert = files.GetCertificate
		}
		smtpSrv = smtpsrv.NewServer(smtpAddr, domain, &smtpsrv.Backend{
			Auth: func(ctx context.Context, id, secret string) (store.Principal, error) {
				return st.Authenticate(ctx, secret, id)
			},
			Submit: apiSrv.Submit, Log: log, Metrics: metrics,
			RelaySender: apiSrv.RelaySender, RelayReplyTo: apiSrv.RelayReplyTo, RelayBlocked: apiSrv.RelayRecipientBlocked,
			Relay: apiSrv.Relay,
		}, getCert)
		go func() {
			if err := smtpSrv.ListenAndServe(); err != nil && !errors.Is(err, smtp.ErrServerClosed) {
				errc <- fmt.Errorf("smtp: %w", err)
			}
		}()
		log.Info("smtp submission listening", slog.String("listen", smtpAddr), slog.String("domain", domain),
			slog.String("alt_names", strings.Join(altNames, ",")), slog.Bool("acme", acmeMgr != nil), slog.String("event", "smtp.start"))
	}
	// Sender domains: with SES, the leader sets up registered domains and checks them again. With a Cloudflare token it
	// writes the records of domains in the token's account (auto); every other domain is manual (the operator publishes
	// the records, the leader looks them up). A manual domain's SES identity is created only when missing: one that
	// exists (a deployment that set up its domains by hand) is only read, never changed.
	resolver, err := dnsResolver(log)
	if err != nil {
		return err
	}
	if doh, ok := resolver.(*domains.DoHResolver); ok {
		log.Info("dns over https on", slog.String("event", "dns.doh_start"), slog.String("doh_host", doh.Host()))
	}
	var prov *domains.Provisioner
	if cfToken, _ := env.String("CLOUDFLARE_TOKEN", ""); sesDomains != nil {
		region, _ := env.String("SES_REGION", "eu-central-1")
		prov = &domains.Provisioner{SES: sesDomains, Store: st, Log: log, Region: region, Resolver: resolver}
		if cfToken != "" {
			prov.DNS = &cloudflare.Client{Token: cfToken, Log: log, HTTP: &http.Client{Transport: obs.Transport(http.DefaultTransport), Timeout: 30 * time.Second}}
		}
		obs.Go(ctx, "domains", func(ctx context.Context) {
			t := time.NewTicker(30 * time.Second)
			defer t.Stop()
			for {
				if d.Leader() {
					if err := prov.RunDue(ctx); err != nil && ctx.Err() == nil {
						log.WarnContext(ctx, "domain checks failed", obs.Err(err), slog.String("event", "domain.run_error"))
					}
				}
				select {
				case <-ctx.Done():
					return
				case <-t.C:
				}
			}
		})
		log.Info("sender domain automation started", slog.String("event", "domain.start"), slog.Bool("cloudflare", cfToken != ""))
	}
	// SES delivery events: the leader long-polls the SQS queue and keeps the application reputations.
	if queueURL, _ := env.String("SQS_QUEUE_URL", ""); queueURL != "" && feedbackSQS != nil {
		fb := &feedback.Consumer{SQS: feedbackSQS, QueueURL: queueURL, Store: st, Log: log, Metrics: metrics}
		// OPENOUTBOX_DSN_DOMAINS: sender domains whose relay bounces get a DSN from the service (those without SES email
		// feedback forwarding). Comma-separated; empty = none.
		if v, _ := env.String("DSN_DOMAINS", ""); v != "" {
			doms := map[string]bool{}
			for _, d := range strings.Split(v, ",") {
				if d = strings.ToLower(strings.TrimSpace(d)); d != "" {
					doms[d] = true
				}
			}
			smtpDomain, _ := env.String("SMTP_DOMAIN", "")
			fb.DSN = &dsn.Notifier{Sender: reportSender{Sender: sender, ctl: ctl, log: log, one: make(chan struct{}, 1)}, Domains: doms, Log: log, ReportingMTA: smtpDomain}
			log.Info("relay delivery status notifications on", slog.String("event", "relay.dsn_start"),
				slog.String("domains", strings.Join(slices.Sorted(maps.Keys(doms)), ",")))
		}
		obs.Go(ctx, "feedback", func(ctx context.Context) { fb.Run(ctx, d.Leader) })
		log.Info("ses feedback consumer started", slog.String("event", "feedback.start"))
	}
	// Retention: the leader applies the content / address / row / suppression windows hourly. The mode
	// (OPENOUTBOX_RETENTION: dry-run (default; counts only), on, off) and the periods come from the environment; the admin
	// UI may override them in the settings table, and every run reads the effective values.
	retCfg, err := retention.FromEnv()
	if err != nil {
		return err
	}
	ret := &retention.Job{Store: st, Log: log, Settings: func(ctx context.Context) (retention.Config, error) {
		stored, err := st.Settings(ctx)
		if err != nil {
			return retention.Config{}, err
		}
		c, _ := retention.Effective(stored, retCfg)
		return c, nil
	}}
	obs.Go(ctx, "retention", func(ctx context.Context) { ret.Run(ctx, d.Leader) })
	log.Info("retention job started", slog.String("event", "retention.start"), slog.String("env_mode", string(retCfg.Mode)))
	// Admin UI: always on, on its own listener (OPENOUTBOX_ADMIN_LISTEN, default :8081), apart from the API.
	adminCfg, err := admin.ConfigFromEnv()
	if err != nil {
		return err
	}
	region, _ := env.String("SES_REGION", "eu-central-1")
	adm := &admin.Server{Store: st, Log: log, Cfg: adminCfg, Control: ctl, Thresholds: feedback.Thresholds{}.Policy(),
		Domains: prov, Region: region, Retention: retCfg, TestSend: apiSrv.SubmitWith, Started: processStart,
		Resolver: resolver}
	if adminCfg.OIDC.Issuer != "" {
		adm.OIDC = auth.NewOIDC(adminCfg.OIDC)
	}
	amux := http.NewServeMux()
	adm.Routes(amux)
	// The first-run setup (no user yet) opens only if the users table is empty now, for admin.FirstRunWindow from this
	// process's start; it is served on this listener only, never on the API's. When the check fails (an unmigrated
	// database) it stays closed until a restart; the rest of the service runs on.
	if err := adm.StartFirstRun(ctx); err != nil {
		log.Error("first-run check failed; the setup screen stays closed", obs.Err(err),
			slog.String("event", "admin.first_run_check_failed"))
	}
	adminSrv := newAdminServer(adminCfg.Listen, obs.Middleware(amux, obs.MiddlewareOptions{}))
	go func() {
		if err := adminSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errc <- fmt.Errorf("admin: %w", err)
		}
	}()
	log.Info("admin ui listening", slog.String("event", "admin.start"), slog.String("listen", adminCfg.Listen),
		slog.Bool("local_auth", adminCfg.LocalAuth), slog.Bool("oidc", adm.OIDC != nil))
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errc <- err
		}
	}()
	if acmeMgr != nil {
		// The leader checks the certificate at start and every 6 hours; Ensure renews 30 days before expiry.
		obs.Go(ctx, "acme-renewer", func(ctx context.Context) {
			t := time.NewTicker(time.Minute)
			defer t.Stop()
			var next time.Time
			for {
				if d.Leader() && time.Now().After(next) {
					if err := acmeMgr.Ensure(ctx); err != nil {
						next = time.Now().Add(15 * time.Minute) // retry sooner after a failure
					} else {
						next = time.Now().Add(6 * time.Hour)
					}
				}
				select {
				case <-ctx.Done():
					return
				case <-t.C:
				}
			}
		})
	}
	dctx, cancelD := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer obs.Recover(dctx, "sender") // a panic becomes one process.crashed line, not a multi-line stack
		_ = d.Run(dctx)
		close(done)
	}()
	log.Info("openoutbox started", slog.String("version", version), slog.String("listen", addr), slog.String("event", "process.start"))

	select {
	case <-ctx.Done():
	case err = <-errc:
	}
	sctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_ = srv.Shutdown(sctx)
	_ = adminSrv.Shutdown(sctx)
	if smtpSrv != nil {
		_ = smtpSrv.Shutdown(sctx)
	}
	cancelD()
	<-done
	log.Info("openoutbox stopped", slog.String("event", "process.stop"))
	return err
}

func healthcheck() error {
	addr, _ := env.String("LISTEN", ":8080")
	if strings.HasPrefix(addr, ":") {
		addr = "127.0.0.1" + addr // the IPv4 loopback, not "localhost" (K-43: it may resolve to ::1 first)
	}
	c := http.Client{Timeout: 3 * time.Second}
	res, err := c.Get("http://" + addr + "/healthz")
	if err != nil {
		return err
	}
	res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		return fmt.Errorf("healthz: %d", res.StatusCode)
	}
	return nil
}

// setFromName sets the display name the application's mail gets when a request, or an SMTP message, names none.
func setFromName(ctx context.Context, st *store.Store, slug, name string, out io.Writer) error {
	if !admin.ValidFromName(name) {
		return errors.New("-name must be one line of at most 100 characters")
	}
	return st.InTx(ctx, func(tx *store.Store) error {
		a, err := tx.AppBySlug(ctx, slug)
		if err != nil {
			return fmt.Errorf("application %q: %w", slug, err)
		}
		before := a.DefaultFromName
		if before != name {
			a.DefaultFromName = name
			if err := tx.UpdateApp(ctx, a); err != nil {
				return err
			}
			if err := tx.Audit(ctx, store.AuditEntry{Actor: "cli", Action: "app.update", Target: a.Slug,
				Before: map[string]any{"default_from_name": before}, After: map[string]any{"default_from_name": name}}); err != nil {
				return err
			}
		}
		fmt.Fprintf(out, "app %s: default display name %q (was %q)\n", a.Slug, name, before)
		return nil
	})
}

func adminCmd(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 {
		usage()
		return errors.New("admin: command required")
	}
	st, _, closeDB, err := openStore(ctx, false, false, cmdLogger())
	if err != nil {
		return err
	}
	defer closeDB()
	fs := flag.NewFlagSet("admin "+args[0], flag.ContinueOnError)
	appSlug := fs.String("app", "", "application slug")
	switch args[0] {
	case "noop":
		// A deployment can run this as a one-off job on every deploy: it proves the image, the secrets and the database
		// are reachable, and changes nothing.
		if err := st.Pool().Ping(ctx); err != nil {
			return err
		}
		fmt.Fprintln(out, "admin noop: database reachable")
		return nil
	case "app-create":
		name := fs.String("name", "", "display name")
		maxP := fs.Int("max-priority", 2, "highest class allowed: 1 critical, 2 transactional, 3 bulk")
		defP := fs.Int("default-priority", 0, "class when the request names none (default: max-priority, at least 2)")
		weight := fs.Int("weight", 1, "fair-queue weight")
		hourly := fs.Int("hourly-limit", 1000, "messages per hour")
		daily := fs.Int("daily-limit", 10000, "messages per day")
		actsFor := fs.String("acts-for", "", "comma-separated applications this one may send on behalf of")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		var af []string
		if *actsFor != "" {
			af = strings.Split(*actsFor, ",")
		}
		a, err := st.CreateApp(ctx, store.App{Slug: *appSlug, Name: *name, MaxPriority: *maxP, DefaultPriority: *defP,
			Weight: *weight, HourlyLimit: *hourly, DailyLimit: *daily, ActsFor: af})
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "app %s created (%s)\n", a.Slug, a.ID)
		return nil
	case "app-from-name":
		name := fs.String("name", "", "default display name, up to 100 characters")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		set := false
		fs.Visit(func(f *flag.Flag) { set = set || f.Name == "name" })
		if !set {
			return errors.New(`-name is required (-name "" removes the default)`)
		}
		return setFromName(ctx, st, *appSlug, strings.TrimSpace(*name), out)
	case "rule-add", "reserve":
		val := fs.String("value", "", "rule (local@domain, *@domain or prefix*@domain) or address to reserve")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		a, err := st.AppBySlug(ctx, *appSlug)
		if err != nil {
			return err
		}
		if args[0] == "rule-add" {
			err = st.AddSenderRule(ctx, a.ID, *val)
		} else {
			err = st.ReserveSender(ctx, a.ID, *val)
		}
		if err == nil {
			fmt.Fprintf(out, "%s %s: %s\n", args[0], a.Slug, *val)
		}
		return err
	case "domain-set":
		domain := fs.String("domain", "", "domain")
		status := fs.String("status", "ready", "pending | verifying | ready | broken | external")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		return st.SetDomainStatus(ctx, *domain, *status, "set by admin")
	case "domain-dns":
		// The records a sender domain needs, with what public DNS has for each (the manual DNS mode's to-do list).
		domain := fs.String("domain", "", "domain")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		dom, err := st.DomainByName(ctx, *domain)
		if err != nil {
			return fmt.Errorf("domain %q: %w", *domain, err)
		}
		region, _ := env.String("SES_REGION", "eu-central-1")
		resolver, err := dnsResolver(cmdLogger())
		if err != nil {
			return err
		}
		recs, err := domains.LookupDomain(ctx, resolver, dom, region)
		if err != nil {
			return err
		}
		mode := dom.DNSMode
		if mode == "" {
			mode = "undecided"
		}
		fmt.Fprintf(out, "%s: status %s %s, dns mode %s\n", dom.Domain, dom.Status, dom.Detail, mode)
		if len(dom.DKIMTokens) == 0 {
			fmt.Fprintln(out, "the SES identity is not created yet: the DKIM records appear after the domain's first check")
		}
		if dom.IdentityOrigin == store.IdentityExisting {
			fmt.Fprintln(out, "the SES identity existed already: OpenOutbox uses its current settings and does not change them")
		}
		tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "TYPE\tNAME\tVALUE\tSTATUS")
		for _, r := range recs {
			val := r.Value
			if r.Priority > 0 {
				val = fmt.Sprintf("%d %s", r.Priority, r.Value)
			}
			status := r.Status
			if !r.Required {
				status += " (recommended)"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", r.Type, r.Name, val, status)
		}
		return tw.Flush()
	case "token-create":
		mode := fs.String("mode", "test", "live or test")
		scopes := fs.String("scopes", "send,read", "comma-separated scopes")
		label := fs.String("label", "", "label shown in the panel")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		a, err := st.AppBySlug(ctx, *appSlug)
		if err != nil {
			return err
		}
		// The secret never leaves in plaintext (an admin job's stdout usually ends up in a log store): it is sealed to the
		// operator's age recipients (OPENOUTBOX_VAULT_AGE_RECIPIENTS) and printed as one KBMAIL-SECRET-AGE line. Only a local
		// development run (OPENOUTBOX_ENV=development) may print it plainly.
		recipientsText, _ := env.String("VAULT_AGE_RECIPIENTS", "")
		var rs []age.Recipient
		if !devMode() {
			if rs, err = vaultcopy.Recipients(recipientsText); err != nil {
				return fmt.Errorf("token-create refused: %w", err)
			}
		}
		id, secret, err := st.CreateToken(ctx, a.ID, token.Mode(*mode), strings.Split(*scopes, ","), *label, nil)
		if err != nil {
			return err
		}
		// The secret's name in the operator's vault. Kept from earlier releases: host wrappers file the sealed copy under it.
		name := a.Slug + ".kbmail_" + *mode + "_token"
		fmt.Fprintf(os.Stderr, "token %s created for %s (secret name %s); the secret is not stored\n", id, a.Slug, name)
		if rs == nil {
			fmt.Fprintln(out, secret)
			return nil
		}
		line, err := vaultcopy.Line(name, secret, rs)
		if err != nil {
			_ = st.RevokeToken(ctx, id) // never leave a token whose secret nobody can recover
			return err
		}
		fmt.Fprintln(out, line)
		return nil
	case "zone-allow":
		zone := fs.String("zone", "", "zone the application may register senders in (DomainService), e.g. acme.example")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if err := st.AllowZone(ctx, *appSlug, *zone); err != nil {
			return err
		}
		fmt.Fprintf(out, "%s may register senders in %s\n", *appSlug, *zone)
		return nil
	case "unsuppress":
		addr := fs.String("address", "", "suppressed address")
		domain := fs.String("domain", "", "sender domain (e.g. globex.example)")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		n, err := st.UnsuppressAny(ctx, *addr, *domain)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "unsuppress %s: %d entries removed\n", *domain, n)
		return nil
	case "reputation-reset":
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if err := st.ResetReputation(ctx, *appSlug); err != nil {
			return err
		}
		fmt.Fprintf(out, "reputation stop lifted for %s\n", *appSlug)
		return nil
	case "pause", "resume":
		// Stops (or resumes, with a warmup) ALL sending, queue and relay, on every replica within a second. Who and why
		// are required: they stay on the send_control row and are logged as the audit line (sender.manual_pause|resume).
		by := fs.String("by", "", "who (operator or agent name)")
		why := fs.String("reason", "", "why (short text, no personal data)")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		ctl := operatorControl(st, obs.NewLogger(os.Stdout, obs.ParseLevel(os.Getenv("LOG_LEVEL"))))
		op := ctl.Pause
		if args[0] == "resume" {
			op = ctl.Resume
		}
		c, err := op(ctx, time.Now(), strings.TrimSpace(*by), strings.TrimSpace(*why))
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "sending state: %s\n", c.State)
		return nil
	case "limit-set":
		// The panel's manual sending limits, for an operator who cannot reach it. Audited like a change in the panel.
		name := fs.String("limit", "", "rate (recipients per second) or daily (recipients per 24 hours)")
		val := fs.String("value", "", "a number, or auto for the automatic value")
		by := fs.String("by", "", "who (operator or agent name)")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if strings.TrimSpace(*by) == "" {
			return errors.New("limit-set needs -by")
		}
		var value *float64
		if *val != "auto" {
			v, err := strconv.ParseFloat(*val, 64)
			if err != nil {
				return fmt.Errorf("-value must be a number or auto, not %q", *val)
			}
			value = &v
		}
		return st.InTx(ctx, func(tx *store.Store) error {
			ctl := operatorControl(tx, cmdLogger())
			limit := sendctl.LimitName(*name)
			if limit != sendctl.LimitRate && limit != sendctl.LimitDaily {
				return fmt.Errorf("-limit must be rate or daily, not %q", *name)
			}
			before, after, err := ctl.SetManual(ctx, time.Now(), limit, value, nil)
			if err != nil {
				return err
			}
			au := sendctl.ManualAudit(after, limit)
			au["by"] = strings.TrimSpace(*by)
			if err := tx.Audit(ctx, store.AuditEntry{Actor: "cli", Action: "sending.limit", Target: string(limit),
				Before: sendctl.ManualAudit(before, limit), After: au}); err != nil {
				return err
			}
			note := ""
			ses := after.AccountMaxRate
			if limit == sendctl.LimitDaily {
				ses = after.AccountMax24h
			}
			if value != nil && ses > 0 && *value > ses {
				note = fmt.Sprintf(" (SES allows %g, so %g applies)", ses, ses)
			}
			fmt.Fprintf(out, "%s limit: %s%s\n", limit, *val, note)
			return nil
		})
	case "token-revoke":
		id := fs.String("id", "", "token id (oobk_... or kbmk_...)")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		return st.RevokeToken(ctx, *id)
	}
	usage()
	return fmt.Errorf("admin: unknown command %q", args[0])
}

// newAdminServer is the admin UI's listener. Every phase has a deadline, so a slow or idle client cannot hold a
// connection (the panel's requests are small; none streams).
func newAdminServer(addr string, h http.Handler) *http.Server {
	return &http.Server{Addr: addr, Handler: h, MaxHeaderBytes: 64 << 10,
		ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 60 * time.Second,
		IdleTimeout: 120 * time.Second}
}
