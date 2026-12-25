package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"

	"github.com/kodbrew/openoutbox/deploy"
	"github.com/kodbrew/openoutbox/internal/api"
	"github.com/kodbrew/openoutbox/internal/db"
	"github.com/kodbrew/openoutbox/internal/pepper"
	"github.com/kodbrew/openoutbox/internal/sendctl"
	"github.com/kodbrew/openoutbox/internal/ses"
	"github.com/kodbrew/openoutbox/internal/store"
	"github.com/kodbrew/openoutbox/internal/testdb"
)

func TestAdminServerTimeouts(t *testing.T) {
	s := newAdminServer(":8081", http.NotFoundHandler())
	if s.ReadHeaderTimeout != 10*time.Second || s.ReadTimeout != 30*time.Second || s.WriteTimeout != 60*time.Second ||
		s.IdleTimeout != 120*time.Second || s.MaxHeaderBytes != 64<<10 {
		t.Fatalf("admin server: header %v read %v write %v idle %v max header %d", s.ReadHeaderTimeout, s.ReadTimeout,
			s.WriteTimeout, s.IdleTimeout, s.MaxHeaderBytes)
	}
}

// TestAPIListenerHasNoAdminRoutes: the first-run setup (and the rest of the admin UI) is served on the admin listener
// only; the API listener answers 404.
func TestAPIListenerHasNoAdminRoutes(t *testing.T) {
	mux := apiMux(&api.Server{})
	for _, rq := range []struct{ method, path, body string }{
		{"GET", "/admin/api/first-run", ""},
		{"POST", "/admin/api/first-run", `{"email":"a@example.org","name":"","password":"a long enough password","password_confirm":"a long enough password"}`},
		{"GET", "/admin/", ""},
		{"POST", "/admin/api/session/login", `{}`},
	} {
		r := httptest.NewRequest(rq.method, "http://127.0.0.1:8080"+rq.path, strings.NewReader(rq.body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != http.StatusNotFound {
			t.Errorf("%s %s on the API listener: %d, want 404", rq.method, rq.path, w.Code)
		}
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "http://127.0.0.1:8080/healthz", nil))
	if w.Code != http.StatusNoContent {
		t.Fatalf("healthz: %d", w.Code)
	}
}

func TestUserCommandIsPasswordLinkOnly(t *testing.T) {
	for _, args := range [][]string{nil, {"create", "-email", "a@example.org", "-admin"}} {
		err := userCmd(t.Context(), args, &strings.Builder{})
		if err == nil || !strings.Contains(err.Error(), "usage: openoutbox user password-link") {
			t.Errorf("user %v: %v", args, err)
		}
	}
}

// A pepper under 32 characters is refused before the database is opened, for serve and the operator commands alike.
func TestShortPepperRefused(t *testing.T) {
	t.Setenv("OPENOUTBOX_DATABASE_URL", "postgres://openoutbox@127.0.0.1:1/none?connect_timeout=1")
	t.Setenv("OPENOUTBOX_TOKEN_PEPPER", "short")
	t.Setenv("OPENOUTBOX_DATA_DIR", t.TempDir())
	for _, generate := range []bool{true, false} {
		_, _, _, err := openStore(t.Context(), generate, false, cmdLogger())
		if err == nil || !strings.Contains(err.Error(), "OPENOUTBOX_TOKEN_PEPPER (or _FILE) of 32+ characters is required") {
			t.Fatalf("generate=%v: %v", generate, err)
		}
	}
}

// serve and the operator commands resolve the pepper through openStore: only serve generates it, and a command then
// reads the same file from OPENOUTBOX_DATA_DIR.
func TestOpenStorePepper(t *testing.T) {
	pool := testdb.New(t)
	t.Setenv("OPENOUTBOX_DATABASE_URL", pool.Config().ConnString())
	for _, v := range []string{"OPENOUTBOX_TOKEN_PEPPER", "OPENOUTBOX_TOKEN_PEPPER_FILE", "KBMAIL_TOKEN_PEPPER", "KBMAIL_TOKEN_PEPPER_FILE"} {
		t.Setenv(v, "")
	}
	dir := t.TempDir()
	t.Setenv("OPENOUTBOX_DATA_DIR", dir)
	if _, _, _, err := openStore(t.Context(), false, false, cmdLogger()); !errors.Is(err, pepper.ErrNone) {
		t.Fatalf("command before the first start: %v, want ErrNone", err)
	}
	_, served, closeServe, err := openStore(t.Context(), true, false, cmdLogger())
	if err != nil {
		t.Fatal(err)
	}
	closeServe()
	if _, err := os.Stat(filepath.Join(dir, pepper.FileName)); err != nil {
		t.Fatal(err)
	}
	_, cmd, closeCmd, err := openStore(t.Context(), false, false, cmdLogger())
	if err != nil {
		t.Fatal(err)
	}
	closeCmd()
	if !bytes.Equal(served, cmd) {
		t.Fatal("the command resolved another pepper")
	}
}

// freshDatabase is an empty database (no schema, no goose version table) for serve's start path; the URL is set as
// OPENOUTBOX_DATABASE_URL, with no explicit pepper and an empty data directory.
func freshDatabase(t *testing.T) (*pgxpool.Pool, string) {
	t.Helper()
	pool := testdb.New(t)
	if _, err := pool.Exec(context.Background(), `DROP SCHEMA public CASCADE; CREATE SCHEMA public`); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OPENOUTBOX_DATABASE_URL", pool.Config().ConnString())
	for _, v := range []string{"OPENOUTBOX_TOKEN_PEPPER", "OPENOUTBOX_TOKEN_PEPPER_FILE", "KBMAIL_TOKEN_PEPPER", "KBMAIL_TOKEN_PEPPER_FILE",
		"OPENOUTBOX_DB_POOLER", "KBMAIL_DB_POOLER", "KBMAIL_AUTO_MIGRATE"} {
		t.Setenv(v, "")
	}
	dir := t.TempDir()
	t.Setenv("OPENOUTBOX_DATA_DIR", dir)
	return pool, dir
}

func schemaVersion(t *testing.T, pool *pgxpool.Pool) int64 {
	t.Helper()
	var v int64
	if err := pool.QueryRow(context.Background(), `SELECT max(version_id) FROM goose_db_version WHERE is_applied`).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func latestMigration(t *testing.T) int64 {
	t.Helper()
	files, err := fs.Glob(deploy.Migrations, "migrations/*.sql")
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	v, err := goose.NumericComponent(files[len(files)-1])
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// OPENOUTBOX_AUTO_MIGRATE=true: serve's start path migrates a fresh database, then generates the pepper; a second
// start changes nothing.
func TestAutoMigrateFreshDatabase(t *testing.T) {
	pool, dir := freshDatabase(t)
	t.Setenv("OPENOUTBOX_AUTO_MIGRATE", "true")
	_, first, closeFirst, err := openServeStore(t.Context(), cmdLogger())
	if err != nil {
		t.Fatal(err)
	}
	closeFirst()
	want := latestMigration(t)
	if got := schemaVersion(t, pool); got != want {
		t.Fatalf("schema version %d, want %d", got, want)
	}
	if _, err := os.Stat(filepath.Join(dir, pepper.FileName)); err != nil {
		t.Fatalf("pepper not generated: %v", err)
	}
	_, second, closeSecond, err := openServeStore(t.Context(), cmdLogger())
	if err != nil {
		t.Fatal(err)
	}
	closeSecond()
	if !bytes.Equal(first, second) || schemaVersion(t, pool) != want {
		t.Fatal("the second start changed the pepper or the schema")
	}
	r, err := db.Migrate(t.Context(), pool)
	if err != nil || r.Applied != 0 || r.From != want || r.To != want {
		t.Fatalf("migrate again: %+v %v, want a no-op", r, err)
	}
}

// Parallel starts with OPENOUTBOX_AUTO_MIGRATE=true on one fresh database all succeed, and the schema is current.
func TestAutoMigrateConcurrent(t *testing.T) {
	pool, _ := freshDatabase(t)
	t.Setenv("OPENOUTBOX_AUTO_MIGRATE", "true")
	t.Setenv("OPENOUTBOX_TOKEN_PEPPER", "explicit-pepper-explicit-pepper-explicit")
	const n = 3
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			_, _, closeDB, err := openServeStore(t.Context(), cmdLogger())
			if err == nil {
				closeDB()
			}
			errs[i] = err
		})
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("start %d: %v", i, err)
		}
	}
	if got, want := schemaVersion(t, pool), latestMigration(t); got != want {
		t.Fatalf("schema version %d, want %d", got, want)
	}
	var rows int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM goose_db_version WHERE version_id > 0`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if files, _ := fs.Glob(deploy.Migrations, "migrations/*.sql"); rows != len(files) {
		t.Fatalf("%d migrations recorded, want %d (each once)", rows, len(files))
	}
}

// Without OPENOUTBOX_AUTO_MIGRATE, serve never migrates: an unmigrated database stops the start with the migrate hint.
func TestNoAutoMigrateOnUnmigratedDatabase(t *testing.T) {
	_, dir := freshDatabase(t)
	for _, v := range []string{"", "false"} {
		t.Setenv("OPENOUTBOX_AUTO_MIGRATE", v)
		_, _, _, err := openServeStore(t.Context(), cmdLogger())
		if !errors.Is(err, pepper.ErrNotMigrated) || !strings.Contains(err.Error(), "run `openoutbox migrate` first") {
			t.Fatalf("AUTO_MIGRATE=%q: %v", v, err)
		}
	}
	if es, _ := os.ReadDir(dir); len(es) != 0 {
		t.Fatal("something was written to the data directory")
	}
}

func TestAutoMigrateRefusals(t *testing.T) {
	freshDatabase(t)
	t.Setenv("OPENOUTBOX_AUTO_MIGRATE", "maybe")
	if _, _, _, err := openServeStore(t.Context(), cmdLogger()); err == nil || err.Error() != "OPENOUTBOX_AUTO_MIGRATE must be true or false" {
		t.Fatalf("invalid value: %v", err)
	}
	t.Setenv("OPENOUTBOX_AUTO_MIGRATE", "true")
	t.Setenv("OPENOUTBOX_DB_POOLER", "1")
	if _, _, _, err := openServeStore(t.Context(), cmdLogger()); err == nil || !strings.Contains(err.Error(), "direct database connection") {
		t.Fatalf("with the pooler: %v", err)
	}
}

// admin app-from-name sets, keeps and removes the default display name, and writes one audit row per change.
func TestAdminAppFromName(t *testing.T) {
	pool := testdb.New(t)
	t.Setenv("OPENOUTBOX_DATABASE_URL", pool.Config().ConnString())
	t.Setenv("OPENOUTBOX_TOKEN_PEPPER", strings.Repeat("a1", 32))
	run := func(args ...string) error { return adminCmd(t.Context(), args, io.Discard) }
	if err := run("app-create", "-app", "shop", "-name", "Shop", "-hourly-limit", "7"); err != nil {
		t.Fatal(err)
	}
	state := func() (name string, hourly, audits int) {
		t.Helper()
		if err := pool.QueryRow(t.Context(), `SELECT default_from_name, hourly_limit,
			(SELECT count(*) FROM audit_log WHERE action = 'app.update' AND actor = 'cli' AND target = 'shop') FROM apps WHERE slug = 'shop'`).
			Scan(&name, &hourly, &audits); err != nil {
			t.Fatal(err)
		}
		return name, hourly, audits
	}
	for i, c := range []struct {
		set, want string
		audits    int
	}{{"Çiçek Okulları", "Çiçek Okulları", 1}, {" Çiçek Okulları ", "Çiçek Okulları", 1}, {"", "", 2}} {
		if err := run("app-from-name", "-app", "shop", "-name", c.set); err != nil {
			t.Fatal(err)
		}
		if name, hourly, audits := state(); name != c.want || hourly != 7 || audits != c.audits {
			t.Fatalf("step %d: name %q, hourly limit %d, %d audit rows", i, name, hourly, audits)
		}
	}
	for _, args := range [][]string{
		{"app-from-name", "-app", "shop"},
		{"app-from-name", "-app", "nobody", "-name", "x"},
		{"app-from-name", "-app", "shop", "-name", "a\r\nBcc: x@example.com"},
		{"app-from-name", "-app", "shop", "-name", strings.Repeat("ş", 101)},
	} {
		if err := run(args...); err == nil {
			t.Errorf("%q: no error", args)
		}
	}
	if name, _, audits := state(); name != "" || audits != 2 {
		t.Fatalf("a refused change left name %q, %d audit rows", name, audits)
	}
}

// admin limit-set is the panel's manual limit from the command line: same bounds, same audit action.
func TestLimitSetCommand(t *testing.T) {
	pool := testdb.New(t)
	t.Setenv("OPENOUTBOX_DATABASE_URL", pool.Config().ConnString())
	t.Setenv("OPENOUTBOX_TOKEN_PEPPER", strings.Repeat("test-pepper-", 4))
	if _, err := pool.Exec(t.Context(), `UPDATE send_control SET account_max_rate = 14`); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := adminCmd(t.Context(), append([]string{"limit-set"}, args...), &out)
		return out.String(), err
	}
	for _, tc := range []struct{ limit, value, out string }{
		{"rate", "20", "rate limit: 20 (SES allows 14, so 14 applies)\n"},
		{"daily", "20000", "daily limit: 20000\n"},
		{"rate", "auto", "rate limit: auto\n"},
	} {
		if out, err := run("-limit", tc.limit, "-value", tc.value, "-by", "ops"); err != nil || out != tc.out {
			t.Fatalf("%v: %q, %v", tc, out, err)
		}
	}
	for _, bad := range [][]string{
		{"-limit", "rate", "-value", "5"}, {"-limit", "rate", "-value", "0", "-by", "ops"}, {"-limit", "rate", "-value", "NaN", "-by", "ops"},
		{"-limit", "rate", "-by", "ops"}, {"-limit", "hourly", "-value", "5", "-by", "ops"}, {"-limit", "daily", "-value", "Inf", "-by", "ops"},
	} {
		if _, err := run(bad...); err == nil {
			t.Errorf("%v was accepted", bad)
		}
	}
	var rate, daily *float64
	var audits int
	if err := pool.QueryRow(t.Context(), `SELECT manual_rate, manual_daily, (SELECT count(*) FROM audit_log
		WHERE action = 'sending.limit' AND actor = 'cli' AND after->>'by' = 'ops') FROM send_control`).Scan(&rate, &daily, &audits); err != nil {
		t.Fatal(err)
	}
	if rate != nil || daily == nil || *daily != 20000 || audits != 3 {
		t.Fatalf("rate %v, daily %v, %d audit rows", rate, daily, audits)
	}
}

// The limits of the environment: what is not a number is left out with a warning, zero or less stops the start.
func TestSendSettings(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "gone")
	for _, tc := range []struct {
		rate, daily, listen, rateFile string
		wantRate, wantDaily           float64
		warning, err                  string
	}{
		{wantDaily: 50000},
		{rate: "0.5", daily: "1000", listen: ":2525", wantRate: 0.5, wantDaily: 1000},
		{rate: " 12 ", daily: "\t900\n", wantRate: 12, wantDaily: 900},
		{rate: "  ", wantDaily: 50000},
		{rate: "12/s", wantDaily: 50000, warning: "OPENOUTBOX_MAX_RATE is not a number"},
		{rate: "NaN", wantDaily: 50000, warning: "OPENOUTBOX_MAX_RATE"},
		{rate: "Inf", wantDaily: 50000, warning: "OPENOUTBOX_MAX_RATE"},
		{rate: "7", daily: "many", wantRate: 7, wantDaily: 50000, warning: "OPENOUTBOX_ACCOUNT_DAILY is not a number"},
		{rate: "0", err: "OPENOUTBOX_MAX_RATE must be above 0, not 0: to keep waiting mail where it is, run `openoutbox migrate`, then `openoutbox admin pause"},
		{rate: "-1", err: "and only then remove the setting and start"},
		{daily: "0", err: "OPENOUTBOX_ACCOUNT_DAILY must be above 0"},
		{rateFile: missing, err: "OPENOUTBOX_MAX_RATE_FILE"},
	} {
		t.Setenv("OPENOUTBOX_MAX_RATE", tc.rate)
		t.Setenv("OPENOUTBOX_MAX_RATE_FILE", tc.rateFile)
		t.Setenv("OPENOUTBOX_ACCOUNT_DAILY", tc.daily)
		t.Setenv("OPENOUTBOX_SMTP_LISTEN", tc.listen)
		s, warnings, err := sendSettings()
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("%+v: error %v", tc, err)
			}
			continue
		}
		if err != nil || s.MaxRate != tc.wantRate || s.AccountDaily != tc.wantDaily || s.Relay != (tc.listen != "") {
			t.Errorf("%+v: %+v, %v", tc, s, err)
		}
		if got := strings.Join(warnings, "; "); !strings.Contains(got, tc.warning) || (tc.warning == "") != (got == "") {
			t.Errorf("%+v: warnings %q", tc, got)
		}
	}
}

// A wrong setting stops the start before the database is changed.
func TestWrongLimitStopsBeforeTheMigration(t *testing.T) {
	pool, _ := freshDatabase(t)
	t.Setenv("OPENOUTBOX_AUTO_MIGRATE", "true")
	t.Setenv("OPENOUTBOX_MAX_RATE", "0")
	if err := serve(t.Context()); err == nil || !strings.Contains(err.Error(), "OPENOUTBOX_MAX_RATE") {
		t.Fatalf("serve: %v", err)
	}
	var migrated bool
	if err := pool.QueryRow(t.Context(), `SELECT to_regclass('goose_db_version') IS NOT NULL`).Scan(&migrated); err != nil || migrated {
		t.Fatalf("migrated %v, %v", migrated, err)
	}
}

// The order that the error names keeps the waiting mail: on a database of the release before, migrate, pause, then start
// without the setting.
func TestOrderAfterARateOfZero(t *testing.T) {
	pool, _ := freshDatabase(t)
	t.Setenv("OPENOUTBOX_TOKEN_PEPPER", strings.Repeat("test-pepper-", 4))
	t.Setenv("OPENOUTBOX_MAX_RATE", "0")
	pause := []string{"pause", "-by", "ops", "-reason", "upgrade"}
	if err := adminCmd(t.Context(), pause, io.Discard); err == nil {
		t.Fatal("pause worked before the migration: the order can be shorter")
	}
	if err := migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := adminCmd(t.Context(), pause, io.Discard); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OPENOUTBOX_MAX_RATE", "")
	settings, _, err := sendSettings()
	if err != nil {
		t.Fatal(err)
	}
	ctl := sharedControl(store.New(pool, []byte(strings.Repeat("test-pepper-", 4))), settings, cmdLogger())
	if rest, err := ctl.Take(t.Context(), 1, 0); rest == 0 || err != nil {
		t.Fatalf("a message may go out after the start: %s, %v", rest, err)
	}
}

// Stopping all mail works whatever is wrong with the limits' settings.
func TestPauseWithAWrongLimit(t *testing.T) {
	pool := testdb.New(t)
	t.Setenv("OPENOUTBOX_DATABASE_URL", pool.Config().ConnString())
	t.Setenv("OPENOUTBOX_TOKEN_PEPPER", strings.Repeat("test-pepper-", 4))
	for _, bad := range []string{"0", "twelve"} {
		t.Setenv("OPENOUTBOX_MAX_RATE", bad)
		for _, cmd := range []string{"pause", "resume"} {
			if err := adminCmd(t.Context(), []string{cmd, "-by", "ops", "-reason", "test"}, io.Discard); err != nil {
				t.Errorf("%s with OPENOUTBOX_MAX_RATE=%s: %v", cmd, bad, err)
			}
		}
	}
}

type countingSender struct{ at []time.Time }

func (c *countingSender) Send(context.Context, ses.Raw) (string, error) {
	c.at = append(c.at, time.Now())
	return "id", nil
}

// The relay's bounce reports wait for their turn, for the end of a pause and for room in the day, and count as relay mail.
func TestBounceReportsKeepTheLimits(t *testing.T) {
	ctx := t.Context()
	st := store.New(testdb.New(t), []byte(strings.Repeat("test-pepper-", 4)))
	ctl := sharedControl(st, sendctl.Settings{MaxRate: 2, AccountDaily: 3, Relay: true, RelayRate: 1, RelayDaily: 1}, cmdLogger())
	ctl.CacheFor = time.Nanosecond
	sent := &countingSender{}
	r := reportSender{Sender: sent, ctl: ctl, log: cmdLogger(), one: make(chan struct{}, 1)}
	report := ses.Raw{From: "mailer-daemon@acme.com", To: []string{"a@acme.com"}}
	if rest, err := ctl.Take(ctx, 2, 0); rest != 0 || err != nil { // a queued message to two recipients: one second at 2/s
		t.Fatal(rest, err)
	}
	start := time.Now()
	if _, err := r.Send(ctx, report); err != nil {
		t.Fatal(err)
	}
	if waited := time.Since(start); waited < 900*time.Millisecond {
		t.Errorf("the report went out after %s, next to another message", waited)
	}
	if used, err := st.SentUsage(ctx, time.Now()); err != nil || used.Relay != 1 || used.Total() != 1 || used.RelayFrees.IsZero() {
		t.Errorf("used = %+v, %v", used, err)
	}

	if _, err := ctl.Pause(ctx, time.Now(), "ops", "test"); err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(time.Second, func() { _, _ = ctl.Resume(ctx, time.Now(), "ops", "done") })
	start = time.Now()
	if _, err := r.Send(ctx, report); err != nil { // past the relay's own share, within the account's limit
		t.Fatal(err)
	}
	if time.Since(start) < time.Second {
		t.Error("a report went out during a pause")
	}
	_, _ = r.Send(ctx, report)
	short, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	if _, err := r.Send(short, report); err == nil || len(sent.at) != 3 {
		t.Errorf("a report past the daily limit: %v, %d sent", err, len(sent.at))
	}
}

// SES took a bounce report, but it cannot be counted for longer than one try: it is tried again.
func TestBounceReportIsCountedLater(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := store.New(testdb.New(t), []byte(strings.Repeat("test-pepper-", 4)))
	tx, err := st.Pool().Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Pool().Exec(ctx, `INSERT INTO relay_reports (recipients, sent_at) VALUES (1, now() - interval '26 hours')`); err != nil {
		t.Fatal(err)
	}
	released := make(chan time.Time, 1)
	r := reportSender{Sender: senderFunc(func() { // the write also removes the old row, which someone holds
		if _, err := tx.Exec(ctx, `SELECT 1 FROM relay_reports FOR UPDATE`); err != nil {
			t.Error(err)
		}
		time.AfterFunc(7*time.Second, func() { _ = tx.Rollback(ctx); released <- time.Now() })
	}), ctl: sharedControl(st, sendctl.Settings{MaxRate: 2, AccountDaily: 3, Relay: true, RelayRate: 1, RelayDaily: 1}, cmdLogger()),
		log: cmdLogger(), one: make(chan struct{}, 1)}
	if _, err := r.Send(ctx, ses.Raw{From: "mailer-daemon@acme.com", To: []string{"a@acme.com"}}); err != nil {
		t.Fatal(err)
	}
	var at time.Time
	if err := st.Pool().QueryRow(ctx, `SELECT sent_at FROM relay_reports`).Scan(&at); err != nil {
		t.Fatal(err)
	}
	if behind := (<-released).Sub(at); behind > 6*time.Second {
		t.Errorf("counted %s before it was committed", behind)
	}
}

type senderFunc func()

func (f senderFunc) Send(context.Context, ses.Raw) (string, error) { f(); return "id", nil }
