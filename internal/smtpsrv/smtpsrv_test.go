package smtpsrv_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/smtp"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kodbrew/openoutbox/internal/api"
	"github.com/kodbrew/openoutbox/internal/ses"
	"github.com/kodbrew/openoutbox/internal/smtpsrv"
	"github.com/kodbrew/openoutbox/internal/store"
	"github.com/kodbrew/openoutbox/internal/testdb"
	"github.com/kodbrew/openoutbox/internal/token"
)

const host = "smtp.example.com"

// selfSigned writes a certificate for host into dir and returns a pool that trusts it.
func selfSigned(t *testing.T, dir string) (string, string, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: host}, DNSNames: []string{host},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	kb, _ := x509.MarshalECPrivateKey(key)
	cf, kf := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	if err := os.WriteFile(cf, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(kf, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb}), 0o600); err != nil {
		t.Fatal(err)
	}
	c, _ := x509.ParseCertificate(der)
	pool := x509.NewCertPool()
	pool.AddCert(c)
	return cf, kf, pool
}

type env struct {
	addr   string
	pool   *x509.CertPool
	st     *store.Store
	id     string
	secret string
	auth   store.App
	logs   *syncBuf
	ses    *fakeSES
	db     *pgxpool.Pool
	api    *api.Server
	b      *smtpsrv.Backend
}

// syncBuf collects the server's log lines (written from the server goroutines, read by the test).
type syncBuf struct {
	mu  sync.Mutex
	buf strings.Builder
}

func (b *syncBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	db := testdb.New(t)
	st := store.New(db, []byte("test-pepper-test-pepper-test-pep"))
	auth, err := st.CreateApp(ctx, store.App{Slug: "sso", Name: "SSO", MaxPriority: 1, DefaultPriority: 1, HourlyLimit: 2})
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []error{
		st.AddSenderRule(ctx, auth.ID, "noreply@example.org"),
		st.ReserveSender(ctx, auth.ID, "noreply@example.org"),
		st.SetDomainStatus(ctx, "example.org", "ready", ""),
	} {
		if step != nil {
			t.Fatal(step)
		}
	}
	id, secret, err := st.CreateToken(ctx, auth.ID, token.Live, []string{"send"}, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	cf, kf, pool := selfSigned(t, t.TempDir())
	certs, err := smtpsrv.NewCertReloader(cf, kf)
	if err != nil {
		t.Fatal(err)
	}
	logs := &syncBuf{}
	log := slog.New(slog.NewJSONHandler(logs, nil))
	fs := &fakeSES{}
	apiSrv := &api.Server{Store: st, Log: log, TestAllow: api.TestAllow("mailtest@example.org"), Sender: fs}
	b := &smtpsrv.Backend{
		Auth: func(ctx context.Context, id, secret string) (store.Principal, error) {
			return st.Authenticate(ctx, secret, id)
		},
		Submit: apiSrv.Submit, Log: log,
		RelaySender: apiSrv.RelaySender, RelayReplyTo: apiSrv.RelayReplyTo, RelayBlocked: apiSrv.RelayRecipientBlocked,
		Relay: apiSrv.Relay,
	}
	srv := smtpsrv.NewServer("127.0.0.1:0", host, b, certs.GetCertificate)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return &env{addr: ln.Addr().String(), pool: pool, st: st, id: id, secret: secret, auth: auth, logs: logs, ses: fs,
		db: db, api: apiSrv, b: b}
}

// client connects to the listener but names the server host, as SSO does through the network alias.
func (e *env) client(t *testing.T) *smtp.Client {
	t.Helper()
	conn, err := net.Dial("tcp", e.addr)
	if err != nil {
		t.Fatal(err)
	}
	c, err := smtp.NewClient(conn, host)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// dial connects, does STARTTLS (verifying the certificate for host) and, when user is set, AUTH PLAIN.
func (e *env) dial(t *testing.T, user, pass string) (*smtp.Client, error) {
	t.Helper()
	c := e.client(t)
	if err := c.StartTLS(&tls.Config{ServerName: host, RootCAs: e.pool}); err != nil {
		t.Fatal(err)
	}
	if user != "" {
		if err := c.Auth(smtp.PlainAuth("", user, pass, host)); err != nil {
			c.Close()
			return nil, err
		}
	}
	return c, nil
}

func rawMsg(from, msgID string) string {
	return "From: Acme <" + from + ">\r\nTo: kisi@example.com\r\nSubject: =?utf-8?q?Parola_s=C4=B1f=C4=B1rlama?=\r\n" +
		"Message-ID: <" + msgID + ">\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nbağlantı\r\n"
}

func deliver(c *smtp.Client, from, to, data string) error {
	if err := c.Mail(from); err != nil {
		return err
	}
	if err := c.Rcpt(to); err != nil {
		return err
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := io.WriteString(w, data); err != nil {
		return err
	}
	return w.Close()
}

func code(err error) string {
	if err == nil {
		return "ok"
	}
	return strings.SplitN(err.Error(), " ", 2)[0]
}

func TestSubmitQueues(t *testing.T) {
	e := newEnv(t)
	c, err := e.dial(t, e.id, e.secret)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := deliver(c, "noreply@example.org", "kisi@example.com", rawMsg("noreply@example.org", "a1@sso")); err != nil {
		t.Fatalf("deliver: %v", err)
	}
	heads, err := e.st.Heads(context.Background(), store.AnySize, store.AnySize)
	if err != nil || len(heads) != 1 || heads[0].Priority != 1 || heads[0].AppSlug != "sso" {
		t.Fatalf("heads = %+v, %v", heads, err)
	}
	o, err := testdb.ClaimNext(context.Background(), e.st, 1, e.auth.ID)
	if err != nil {
		t.Fatal(err)
	}
	if o.Subject != "Parola sıfırlama" || o.Text != "bağlantı\n" || o.FromName != "Acme" || o.Recipients[0] != "kisi@example.com" || o.Tags[ses.TagVia] != "smtp" {
		t.Fatalf("queued = %+v", o)
	}
	// The same Message-ID again is the same message (SSO retry): accepted, not queued twice.
	if err := c.Reset(); err != nil {
		t.Fatal(err)
	}
	if err := deliver(c, "noreply@example.org", "kisi@example.com", rawMsg("noreply@example.org", "a1@sso")); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if heads, _ := e.st.Heads(context.Background(), store.AnySize, store.AnySize); len(heads) != 0 {
		t.Fatalf("retry queued a second message: %+v", heads)
	}
}

func TestAuthRequiresTLSAndValidToken(t *testing.T) {
	e := newEnv(t)
	// Without STARTTLS the server does not even offer AUTH.
	c := e.client(t)
	if ok, _ := c.Extension("AUTH"); ok {
		t.Fatal("AUTH offered before STARTTLS")
	}
	if err := c.Mail("noreply@example.org"); code(err) != "502" && code(err) != "530" {
		t.Fatalf("MAIL without auth: %v", err)
	}
	c.Close()

	if _, err := e.dial(t, e.id, "oobs_live_"+strings.Repeat("A", 43)); code(err) != "535" {
		t.Fatalf("wrong secret: %v", err)
	}
	if _, err := e.dial(t, "oobk_live_0000000000000000", e.secret); code(err) != "535" {
		t.Fatalf("right secret, other id: %v", err)
	}
}

func TestTooManyAuthFailuresCloses(t *testing.T) {
	e := newEnv(t)
	c, err := e.dial(t, "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	for i := 0; i < smtpsrv.MaxAuthFailures; i++ {
		_ = c.Auth(smtp.PlainAuth("", e.id, "wrong", host))
	}
	time.Sleep(300 * time.Millisecond)
	if err := c.Noop(); err == nil {
		t.Fatal("connection still open after repeated auth failures")
	}
}

func TestRefusals(t *testing.T) {
	e := newEnv(t)
	c, err := e.dial(t, e.id, e.secret)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	cases := []struct {
		name, mailFrom, data, want string
	}{
		{"header from differs", "noreply@example.org", rawMsg("other@example.org", "b1"), "550"},
		{"sender not allowed", "billing@example.org", rawMsg("billing@example.org", "b2"), "550"},
		{"bcc recipient", "noreply@example.org", "From: noreply@example.org\r\nTo: baska@example.com\r\nSubject: x\r\n\r\nx\r\n", "550"},
		{"latin1 body", "noreply@example.org", "From: noreply@example.org\r\nContent-Type: text/plain; charset=iso-8859-9\r\n\r\nx\r\n", "554"},
	}
	for _, tc := range cases {
		if err := c.Reset(); err != nil {
			t.Fatal(err)
		}
		if got := code(deliver(c, tc.mailFrom, "kisi@example.com", tc.data)); got != tc.want {
			t.Errorf("%s: %s, want %s", tc.name, got, tc.want)
		}
	}
}

// An envelope refusal (SSO's default MAIL FROM sso@localhost) leaves a smtp.refused line, not only a 553.
func TestEnvelopeRefusalsAreLogged(t *testing.T) {
	e := newEnv(t)
	c, err := e.dial(t, e.id, e.secret)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if got := code(c.Mail("sso@localhost")); got != "553" {
		t.Fatalf("MAIL FROM sso@localhost: %s, want 553", got)
	}
	if err := c.Mail("noreply@example.org"); err != nil {
		t.Fatal(err)
	}
	if got := code(c.Rcpt("kisi@localhost")); got != "553" {
		t.Fatalf("RCPT: %s, want 553", got)
	}
	logs := e.logs.String()
	for _, want := range []string{`"reason":"invalid_mail_from"`, `"reason":"invalid_rcpt"`} {
		if !strings.Contains(logs, want) || !strings.Contains(logs, `"event":"smtp.refused"`) {
			t.Errorf("no smtp.refused line with %s in:\n%s", want, logs)
		}
	}
	if strings.Contains(logs, "localhost") {
		t.Error("the refused address itself must not be logged")
	}
}

func TestHourlyLimitIsTemporary(t *testing.T) {
	e := newEnv(t) // sso hourly limit 2
	c, err := e.dial(t, e.id, e.secret)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	for i, want := range []string{"ok", "ok", "451"} {
		if err := c.Reset(); err != nil {
			t.Fatal(err)
		}
		got := code(deliver(c, "noreply@example.org", "kisi@example.com", rawMsg("noreply@example.org", "h"+string(rune('0'+i)))))
		if got != want {
			t.Fatalf("message %d: %s, want %s", i, got, want)
		}
	}
}
