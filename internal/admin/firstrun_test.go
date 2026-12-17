package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kodbrew/openoutbox/internal/auth"
	"github.com/kodbrew/openoutbox/internal/obs"
	"github.com/kodbrew/openoutbox/internal/store"
	"github.com/kodbrew/openoutbox/internal/testdb"
)

// clock is a settable time for the first-run window (no sleeping in tests).
type clock struct{ ns atomic.Int64 }

func (c *clock) now() time.Time      { return time.Unix(0, c.ns.Load()) }
func (c *clock) set(t time.Time)     { c.ns.Store(t.UnixNano()) }
func newClock(t time.Time) *clock    { c := &clock{}; c.set(t); return c }
func (c *clock) add(d time.Duration) { c.set(c.now().Add(d)) }

// logBuffer collects the server's log lines.
type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

var firstRunStart = time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)

// newFirstRunEnv is a panel whose process started at firstRunStart, on an empty database (seed adds users before the start).
func newFirstRunEnv(t *testing.T, local bool, seed ...string) (*tenv, *clock, *logBuffer) {
	t.Helper()
	ctx := context.Background()
	st := store.New(testdb.New(t), []byte("test-pepper-test-pepper-test-pep"))
	for _, email := range seed {
		if _, err := st.CreateUser(ctx, email, "", store.RoleAdmin, auth.HashPassword("correct horse battery")); err != nil {
			t.Fatal(err)
		}
	}
	clk := newClock(firstRunStart)
	logs := &logBuffer{}
	srv := &Server{Store: st, Log: slog.New(slog.NewJSONHandler(logs, nil)), Now: clk.now, Started: firstRunStart,
		Cfg: Config{PublicURL: origin, SessionTTL: time.Hour, LocalAuth: local}}
	mux := http.NewServeMux()
	srv.Routes(mux)
	if err := srv.StartFirstRun(ctx); err != nil {
		t.Fatal(err)
	}
	return &tenv{t: t, st: st, srv: srv, mux: mux}, clk, logs
}

type firstRunStatus struct {
	State    string     `json:"state"`
	ClosesAt *time.Time `json:"closes_at"`
}

func (e *tenv) firstRunState() firstRunStatus {
	e.t.Helper()
	w := e.do(session{}, "GET", "/admin/api/first-run", nil)
	if w.Code != 200 {
		e.t.Fatalf("first-run state: %d %s", w.Code, w.Body)
	}
	var s firstRunStatus
	decodeBody(e.t, w, &s)
	return s
}

func firstAdmin(email, pw, confirm string) map[string]string {
	return map[string]string{"email": email, "name": "First Admin", "password": pw, "password_confirm": confirm}
}

const goodPassword = "a long enough password"

func (e *tenv) createFirst(email string) *httptest.ResponseRecorder {
	return e.do(session{}, "POST", "/admin/api/first-run", firstAdmin(email, goodPassword, goodPassword))
}

func (e *tenv) userCount() int {
	e.t.Helper()
	var n int
	if err := e.st.Pool().QueryRow(context.Background(), `SELECT count(*) FROM users`).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

// TestFirstRunCreatesAdmin: with no user, inside the window, the screen creates an admin, signs it in and audits it
// with the client's address and user agent; afterwards the setup is refused and the panel shows the sign-in.
func TestFirstRunCreatesAdmin(t *testing.T) {
	e, clk, logs := newFirstRunEnv(t, true)
	if !strings.Contains(logs.String(), `"level":"WARN","msg":"first-run setup open until 2026-12-17T09:15:00Z; anyone who can reach the admin listener can create the first admin"`) {
		t.Fatalf("start-up log: %s", logs)
	}
	clk.add(14 * time.Minute)
	if s := e.firstRunState(); s.State != "open" || s.ClosesAt == nil || !s.ClosesAt.Equal(firstRunStart.Add(FirstRunWindow)) {
		t.Fatalf("state = %+v", s)
	}
	b, _ := json.Marshal(firstAdmin("Owner@Example.org", goodPassword, goodPassword))
	r := httptest.NewRequest("POST", origin+"/admin/api/first-run", bytes.NewReader(b))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", origin)
	r.Header.Set("User-Agent", "TestBrowser/1.0")
	r.RemoteAddr = "198.51.100.7:4567"
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, r)
	if w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	var created struct{ User userView }
	decodeBody(t, w, &created)
	if created.User.Email != "owner@example.org" || created.User.Role != store.RoleAdmin || created.User.Name != "First Admin" {
		t.Fatalf("created %+v", created.User)
	}
	// Signed in at once, as an admin.
	var cookie string
	for _, c := range w.Result().Cookies() {
		if c.Name == "__Host-oob_admin" {
			cookie = c.Value
		}
	}
	var me struct {
		User userView `json:"user"`
		CSRF string   `json:"csrf_token"`
	}
	decodeBody(t, e.do(session{cookie: cookie}, "GET", "/admin/api/session", nil), &me)
	if me.User.Email != "owner@example.org" || me.CSRF == "" {
		t.Fatalf("session after setup: %+v", me)
	}
	if w := e.do(session{cookie: cookie, csrf: me.CSRF}, "GET", "/admin/api/users", nil); w.Code != 200 {
		t.Fatalf("admin route after setup: %d", w.Code)
	}
	// The audit row has the address and the user agent; the password is nowhere in it.
	var actor, action, after string
	if err := e.st.Pool().QueryRow(context.Background(), `SELECT actor, action, after::text FROM audit_log`).Scan(&actor, &action, &after); err != nil {
		t.Fatal(err)
	}
	var a map[string]string
	_ = json.Unmarshal([]byte(after), &a)
	if actor != "owner@example.org" || action != "user.create" || a["via"] != "first_run" || a["ip"] != "198.51.100.7" ||
		a["user_agent"] != "TestBrowser/1.0" || a["role"] != "admin" || strings.Contains(after, goodPassword) {
		t.Fatalf("audit row: %s %s %s", actor, action, after)
	}
	// The creation is logged at WARN with the user id only; the email, address and user agent stay in the audit row.
	if l := logs.String(); !strings.Contains(l, `"level":"WARN","msg":"first admin created on the first-run screen"`) ||
		!strings.Contains(l, `"user_id":"`+created.User.ID+`"`) || strings.Contains(l, "owner@example.org") ||
		strings.Contains(l, "198.51.100.7") || strings.Contains(l, "TestBrowser") || strings.Contains(l, goodPassword) {
		t.Fatalf("log: %s", l)
	}
	// Set up now: refused while the window is still open, and the page goes to the sign-in.
	if s := e.firstRunState(); s.State != "done" || s.ClosesAt != nil {
		t.Fatalf("state after setup = %+v", s)
	}
	if w := e.createFirst("second@example.org"); w.Code != http.StatusConflict || errCode(t, w) != "already_set_up" {
		t.Fatalf("second setup: %d %s", w.Code, w.Body)
	}
	if n := e.userCount(); n != 1 {
		t.Fatalf("%d users", n)
	}
}

// TestFirstRunTimesOut: at the end of the window the screen refuses with the timed-out answer and creates nobody.
func TestFirstRunTimesOut(t *testing.T) {
	e, clk, _ := newFirstRunEnv(t, true)
	clk.add(FirstRunWindow - time.Second)
	if s := e.firstRunState(); s.State != "open" {
		t.Fatalf("a second before the end: %+v", s)
	}
	clk.add(time.Second)
	if s := e.firstRunState(); s.State != "timed_out" || s.ClosesAt != nil {
		t.Fatalf("at the end: %+v", s)
	}
	w := e.createFirst("late@example.org")
	if w.Code != http.StatusGone || errCode(t, w) != "setup_timed_out" ||
		!strings.Contains(w.Body.String(), "Setup timed out. Restart the container to open it again.") {
		t.Fatalf("late setup: %d %s", w.Code, w.Body)
	}
	if n := e.userCount(); n != 0 {
		t.Fatalf("%d users", n)
	}
}

// TestFirstRunOnlyWhenEmptyAtStart: a process that started with users never opens the screen, even when the users
// go away later; one that was never armed does not either.
func TestFirstRunOnlyWhenEmptyAtStart(t *testing.T) {
	e, _, logs := newFirstRunEnv(t, true, "root@example.org")
	if strings.Contains(logs.String(), "first_run_open") {
		t.Fatalf("window announced with a user present: %s", logs)
	}
	if s := e.firstRunState(); s.State != "done" {
		t.Fatalf("with a user: %+v", s)
	}
	if w := e.createFirst("intruder@example.org"); w.Code != http.StatusConflict || errCode(t, w) != "already_set_up" {
		t.Fatalf("setup with a user: %d %s", w.Code, w.Body)
	}
	if _, err := e.st.Pool().Exec(context.Background(), `DELETE FROM users`); err != nil {
		t.Fatal(err)
	}
	if w := e.createFirst("intruder@example.org"); w.Code != http.StatusConflict {
		t.Fatalf("after deleting every user: %d %s", w.Code, w.Body)
	}
	// A fresh server over the now empty table that was never armed refuses too.
	srv := &Server{Store: e.st, Log: discard(), Cfg: Config{PublicURL: origin, SessionTTL: time.Hour, LocalAuth: true}}
	mux := http.NewServeMux()
	srv.Routes(mux)
	e2 := &tenv{t: t, st: e.st, srv: srv, mux: mux}
	if s := e2.firstRunState(); s.State != "timed_out" {
		t.Fatalf("never armed: %+v", s)
	}
	if w := e2.createFirst("intruder@example.org"); w.Code != http.StatusGone {
		t.Fatalf("never armed setup: %d %s", w.Code, w.Body)
	}
	if n := e.userCount(); n != 0 {
		t.Fatalf("%d users", n)
	}
}

// TestFirstRunConcurrent: parallel submissions create exactly one admin; the others get already_set_up.
func TestFirstRunConcurrent(t *testing.T) {
	e, _, _ := newFirstRunEnv(t, true)
	const n = 8
	codes := make([]int, n)
	errs := make([]string, n)
	var wg sync.WaitGroup
	gate := make(chan struct{})
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			b, _ := json.Marshal(firstAdmin(fmt.Sprintf("admin%d@example.org", i), goodPassword, goodPassword))
			r := httptest.NewRequest("POST", origin+"/admin/api/first-run", bytes.NewReader(b))
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Origin", origin)
			r.RemoteAddr = fmt.Sprintf("198.51.100.%d:1000", i+1)
			w := httptest.NewRecorder()
			<-gate
			e.mux.ServeHTTP(w, r)
			codes[i], errs[i] = w.Code, errCode(t, w)
		}()
	}
	close(gate)
	wg.Wait()
	created := 0
	for i, c := range codes {
		switch {
		case c == http.StatusCreated:
			created++
		case c == http.StatusConflict && errs[i] == "already_set_up":
		default:
			t.Errorf("request %d: %d %s", i, c, errs[i])
		}
	}
	var admins, audits int
	ctx := context.Background()
	_ = e.st.Pool().QueryRow(ctx, `SELECT count(*) FROM users WHERE role = 'admin'`).Scan(&admins)
	_ = e.st.Pool().QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action = 'user.create'`).Scan(&audits)
	if created != 1 || admins != 1 || audits != 1 || e.userCount() != 1 {
		t.Fatalf("created %d, admins %d, audit rows %d, users %d", created, admins, audits, e.userCount())
	}
}

// TestFirstRunCreateFirstAdminStore: the store refuses a second first admin, inside the same lock.
func TestFirstRunCreateFirstAdminStore(t *testing.T) {
	e, _, _ := newFirstRunEnv(t, true)
	ctx := context.Background()
	var wg sync.WaitGroup
	var ok, refused atomic.Int32
	for i := range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := e.st.InTx(ctx, func(tx *store.Store) error {
				_, err := tx.CreateFirstAdmin(ctx, fmt.Sprintf("s%d@example.org", i), "", "x")
				if err == nil {
					time.Sleep(20 * time.Millisecond) // hold the lock while the others wait on it
				}
				return err
			})
			switch {
			case err == nil:
				ok.Add(1)
			case errors.Is(err, store.ErrAlreadySetUp):
				refused.Add(1)
			default:
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if ok.Load() != 1 || refused.Load() != 5 {
		t.Fatalf("ok %d, refused %d", ok.Load(), refused.Load())
	}
}

// TestFirstRunRateLimit: each client gets limitPerAccount attempts per window; another client is not affected.
func TestFirstRunRateLimit(t *testing.T) {
	e, _, logs := newFirstRunEnv(t, true)
	for i := range limitPerAccount {
		if w := e.do(session{}, "POST", "/admin/api/first-run", firstAdmin("a@example.org", "short", "short")); w.Code != 400 {
			t.Fatalf("attempt %d: %d %s", i, w.Code, w.Body)
		}
	}
	if w := e.createFirst("a@example.org"); w.Code != http.StatusTooManyRequests || errCode(t, w) != "rate_limited" {
		t.Fatalf("over the limit: %d %s", w.Code, w.Body)
	}
	if strings.Contains(logs.String(), `"reason":"rate_limited"`) {
		t.Fatalf("rate-limited refusal logged: %s", logs)
	}
	b, _ := json.Marshal(firstAdmin("b@example.org", goodPassword, goodPassword))
	r := httptest.NewRequest("POST", origin+"/admin/api/first-run", bytes.NewReader(b))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", origin)
	r.RemoteAddr = "203.0.113.9:1000"
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, r)
	if w.Code != http.StatusCreated {
		t.Fatalf("another client: %d %s", w.Code, w.Body)
	}
}

// TestFirstRunPasswordRules: the server checks the length, the confirmation and the email itself.
func TestFirstRunPasswordRules(t *testing.T) {
	e, _, _ := newFirstRunEnv(t, true)
	for name, c := range map[string]struct {
		body map[string]string
		code string
	}{
		"11 characters":   {firstAdmin("a@example.org", "elevenchars", "elevenchars"), "invalid"},
		"no confirm":      {firstAdmin("a@example.org", goodPassword, ""), "password_mismatch"},
		"confirm differs": {firstAdmin("a@example.org", goodPassword, goodPassword+"!"), "password_mismatch"},
		"bad email":       {firstAdmin("not-an-email", goodPassword, goodPassword), "invalid"},
		"long name": {map[string]string{"email": "a@example.org", "name": strings.Repeat("n", 201), "password": goodPassword,
			"password_confirm": goodPassword}, "invalid"},
	} {
		if w := e.do(session{}, "POST", "/admin/api/first-run", c.body); w.Code != 400 || errCode(t, w) != c.code {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	if w := e.do(session{}, "POST", "/admin/api/first-run", firstAdmin("a@example.org", "twelve chars", "twelve chars")); w.Code != 201 {
		t.Fatalf("12 characters: %d %s", w.Code, w.Body)
	}
}

// TestFirstRunOriginAndCSRF: the same checks as the sign-in: a same-origin Origin and a JSON body.
func TestFirstRunOriginAndCSRF(t *testing.T) {
	e, _, _ := newFirstRunEnv(t, true)
	b, _ := json.Marshal(firstAdmin("a@example.org", goodPassword, goodPassword))
	r := httptest.NewRequest("POST", origin+"/admin/api/first-run", bytes.NewReader(b))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", "https://evil.example")
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden || errCode(t, w) != "forbidden" {
		t.Fatalf("cross origin: %d %s", w.Code, w.Body)
	}
	for _, ct := range []string{"application/x-www-form-urlencoded", "text/plain", ""} {
		r = httptest.NewRequest("POST", origin+"/admin/api/first-run", bytes.NewReader(b))
		if ct != "" {
			r.Header.Set("Content-Type", ct)
		}
		r.Header.Set("Origin", origin)
		w = httptest.NewRecorder()
		e.mux.ServeHTTP(w, r)
		if w.Code != http.StatusUnsupportedMediaType {
			t.Errorf("content type %q: %d %s", ct, w.Code, w.Body)
		}
	}
	// Over plain http by IP the origin must match too.
	r = httptest.NewRequest("POST", "http://192.0.2.10:8081/admin/api/first-run", bytes.NewReader(b))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", "http://192.0.2.99:8081")
	w = httptest.NewRecorder()
	e.mux.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("other IP origin: %d", w.Code)
	}
	if n := e.userCount(); n != 0 {
		t.Fatalf("%d users", n)
	}
}

// TestFirstRunSSOOnly: with password sign-in off there is no setup screen; the identity provider makes the first admin.
// The status answers "sso" on any host (the sign-in page needs it to show the SSO button), and without an admin group
// the start-up log says at ERROR that nobody can become admin.
func TestFirstRunSSOOnly(t *testing.T) {
	e, _, logs := newFirstRunEnv(t, false)
	if strings.Contains(logs.String(), "first_run_open") {
		t.Fatalf("window announced with password sign-in off: %s", logs)
	}
	if s := e.firstRunState(); s.State != "sso" {
		t.Fatalf("state = %+v", s)
	}
	if w := e.createFirst("a@example.org"); w.Code != http.StatusForbidden {
		t.Fatalf("setup: %d %s", w.Code, w.Body)
	}
	// By name over plain http, from an untrusted peer: still "sso", not first_run_host_not_allowed.
	r := httptest.NewRequest("GET", "http://panel.example.com:8081/admin/api/first-run", nil)
	r.RemoteAddr = "203.0.113.5:1000"
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, r)
	var st firstRunStatus
	if w.Code != 200 {
		t.Fatalf("sso by name over http: %d %s", w.Code, w.Body)
	}
	decodeBody(t, w, &st)
	if st.State != "sso" || st.ClosesAt != nil {
		t.Fatalf("sso by name over http: %+v", st)
	}
	if l := logs.String(); !strings.Contains(l, `"level":"ERROR"`) || !strings.Contains(l, `"event":"admin.no_admin_possible"`) ||
		!strings.Contains(l, "OPENOUTBOX_OIDC_ADMIN_GROUP") {
		t.Fatalf("no ERROR for an SSO-only instance without an admin group: %s", l)
	}
}

// TestFirstRunSSOOnlyAdminPossible: the ERROR is only for an instance where nobody can become admin: not with an admin
// group, and not when an enabled admin exists already.
func TestFirstRunSSOOnlyAdminPossible(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]struct {
		group string
		seed  []string
	}{
		"admin group set":         {group: "outbox-admins"},
		"an admin exists already": {seed: []string{"root@example.org"}},
	} {
		st := store.New(testdb.New(t), []byte("test-pepper-test-pepper-test-pep"))
		for _, email := range c.seed {
			if _, err := st.CreateUser(ctx, email, "", store.RoleAdmin, ""); err != nil {
				t.Fatal(err)
			}
		}
		logs := &logBuffer{}
		srv := &Server{Store: st, Log: slog.New(slog.NewJSONHandler(logs, nil)), Started: firstRunStart,
			Cfg: Config{PublicURL: origin, SessionTTL: time.Hour, OIDCAdminGroup: c.group}}
		if err := srv.StartFirstRun(ctx); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(logs.String(), "no_admin_possible") {
			t.Errorf("%s: %s", name, logs)
		}
	}
}

// TestFirstRunSSOOnlyDisabledAdmin: a disabled admin cannot sign in, so it does not count.
func TestFirstRunSSOOnlyDisabledAdmin(t *testing.T) {
	ctx := context.Background()
	st := store.New(testdb.New(t), []byte("test-pepper-test-pepper-test-pep"))
	u, err := st.CreateUser(ctx, "root@example.org", "", store.RoleAdmin, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetUserDisabled(ctx, u.ID, true); err != nil {
		t.Fatal(err)
	}
	logs := &logBuffer{}
	srv := &Server{Store: st, Log: slog.New(slog.NewJSONHandler(logs, nil)), Started: firstRunStart,
		Cfg: Config{PublicURL: origin, SessionTTL: time.Hour}}
	if err := srv.StartFirstRun(ctx); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), `"event":"admin.no_admin_possible"`) {
		t.Fatalf("disabled admin counted: %s", logs)
	}
}

// TestFirstRunTimedOutHostGuard: the timed-out note is guarded like the form (it tells to restart the container).
func TestFirstRunTimedOutHostGuard(t *testing.T) {
	e, clk, _ := newFirstRunEnv(t, true)
	clk.add(FirstRunWindow)
	r := httptest.NewRequest("GET", "http://panel.example.com:8081/admin/api/first-run", nil)
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden || errCode(t, w) != "first_run_host_not_allowed" {
		t.Fatalf("timed out by name over http: %d %s", w.Code, w.Body)
	}
}

// TestFirstRunRefusalsStayQuiet: a client posting with a foreign Host is logged at DEBUG only and is rate limited like
// any other; once the first admin exists every post gets 409 at once and logs nothing.
func TestFirstRunRefusalsStayQuiet(t *testing.T) {
	e, _, _ := newFirstRunEnv(t, true)
	logs := &logBuffer{}
	e.srv.Log = slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	post := func(url, peer string) *httptest.ResponseRecorder {
		b, _ := json.Marshal(firstAdmin("evil@example.org", goodPassword, goodPassword))
		r := httptest.NewRequest("POST", url+"/admin/api/first-run", bytes.NewReader(b))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", url)
		r.RemoteAddr = peer
		w := httptest.NewRecorder()
		e.mux.ServeHTTP(w, r)
		return w
	}
	const evil, peer = "http://evil.example:8081", "203.0.113.5:1000"
	for i := range limitPerAccount {
		if w := post(evil, peer); w.Code != http.StatusForbidden || errCode(t, w) != "first_run_host_not_allowed" {
			t.Fatalf("attempt %d: %d %s", i, w.Code, w.Body)
		}
	}
	if w := post(evil, peer); w.Code != http.StatusTooManyRequests {
		t.Fatalf("foreign host over the limit: %d %s", w.Code, w.Body)
	}
	l := logs.String()
	if n := strings.Count(l, `"level":"DEBUG","msg":"first-run setup refused","event":"admin.first_run_refused","reason":"host_not_allowed"`); n != limitPerAccount {
		t.Fatalf("%d DEBUG host refusals: %s", n, l)
	}
	if strings.Contains(l, `"level":"WARN","msg":"first-run setup refused","event":"admin.first_run_refused","reason":"host_not_allowed"`) {
		t.Fatalf("host refusal at WARN: %s", l)
	}
	if w := post("http://10.0.0.5:8081", "10.0.0.9:1000"); w.Code != http.StatusCreated {
		t.Fatalf("setup by IP: %d %s", w.Code, w.Body)
	}
	before := logs.String()
	for i := range 3 * limitPerAccount {
		if w := post(evil, "198.51.100.200:1000"); w.Code != http.StatusConflict || errCode(t, w) != "already_set_up" {
			t.Fatalf("after setup, attempt %d: %d %s", i, w.Code, w.Body)
		}
	}
	if after := logs.String(); after != before {
		t.Fatalf("posts after setup were logged: %s", strings.TrimPrefix(after, before))
	}
}

// TestFirstRunRepeatedRefusalsNoWarn: the timed-out state can last for the life of the process and a client can keep
// posting, so 50 rate-limited or timed-out posts write no WARN line (timed-out ones log at DEBUG only).
func TestFirstRunRepeatedRefusalsNoWarn(t *testing.T) {
	for _, tc := range []struct {
		name    string
		late    bool
		code    int
		errCode string
	}{
		{"rate_limited", false, http.StatusTooManyRequests, "rate_limited"},
		{"timed_out", true, http.StatusGone, "setup_timed_out"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, clk, _ := newFirstRunEnv(t, true)
			logs := &logBuffer{}
			e.srv.Log = slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
			if tc.late {
				clk.add(FirstRunWindow)
			}
			for i := range 50 {
				// One client with a short password (so no post succeeds) gets cut off by the limiter; after the
				// window a new client per post keeps the limiter from answering first.
				body, peer := firstAdmin("late@example.org", "short", "short"), "203.0.113.7:1000"
				if tc.late {
					body, peer = firstAdmin("late@example.org", goodPassword, goodPassword), fmt.Sprintf("203.0.113.%d:1000", 10+i)
				}
				b, _ := json.Marshal(body)
				r := httptest.NewRequest("POST", origin+"/admin/api/first-run", bytes.NewReader(b))
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("Origin", origin)
				r.RemoteAddr = peer
				w := httptest.NewRecorder()
				e.mux.ServeHTTP(w, r)
				if tc.late || i >= limitPerAccount {
					if w.Code != tc.code || errCode(t, w) != tc.errCode {
						t.Fatalf("post %d: %d %s", i, w.Code, w.Body)
					}
				}
			}
			l := logs.String()
			if strings.Contains(l, `"level":"WARN"`) {
				t.Fatalf("WARN line after 50 refusals: %s", l)
			}
			if tc.late {
				if n := strings.Count(l, `"level":"DEBUG","msg":"first-run setup refused","event":"admin.first_run_refused","reason":"timed_out"`); n != 50 {
					t.Fatalf("%d DEBUG timed-out refusals: %s", n, l)
				}
			} else if strings.Contains(l, `"reason":"rate_limited"`) {
				t.Fatalf("rate-limited refusal logged: %s", l)
			}
		})
	}
}

// TestFirstRunCreationLogLine: through the service's own logger, the creation line carries the user id and nothing
// about the person (no email, address or user agent).
func TestFirstRunCreationLogLine(t *testing.T) {
	e, _, _ := newFirstRunEnv(t, true)
	var buf logBuffer
	e.srv.Log = obs.NewLogger(&buf, slog.LevelDebug)
	b, _ := json.Marshal(firstAdmin("owner@example.org", goodPassword, goodPassword))
	r := httptest.NewRequest("POST", origin+"/admin/api/first-run", bytes.NewReader(b))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", origin)
	r.Header.Set("User-Agent", "TestBrowser/1.0")
	r.RemoteAddr = "198.51.100.7:4567"
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, r)
	if w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	var created struct{ User userView }
	decodeBody(t, w, &created)
	var line map[string]any
	for _, l := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("not a JSON line: %q", l)
		}
		if m["event"] == "admin.first_run" {
			line = m
		}
	}
	if line == nil {
		t.Fatalf("no creation line: %s", buf.String())
	}
	if line["user_id"] != created.User.ID || line["level"] != "warn" {
		t.Fatalf("creation line: %v", line)
	}
	standard := map[string]bool{"ts": true, "level": true, "msg": true, "event": true, "user_id": true,
		"service_version": true, "trace_id": true, "span_id": true}
	for k := range line {
		if !standard[k] {
			t.Errorf("creation line carries %q: %v", k, line)
		}
	}
	if l := buf.String(); strings.Contains(l, "owner@example.org") || strings.Contains(l, "198.51.100.7") || strings.Contains(l, "TestBrowser") {
		t.Fatalf("personal data in the log: %s", l)
	}
}

// TestFirstRunHostGuard: against DNS rebinding, the setup answers only over https or to an IP-literal / localhost
// Host; a forwarded proto counts only from a trusted proxy.
func TestFirstRunHostGuard(t *testing.T) {
	e, _, _ := newFirstRunEnv(t, true)
	e.srv.Cfg.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("192.0.2.1/32")}
	// fwdHost sets X-Forwarded-Host; emptyHost sends no Host at all (and then no Origin, which could not match it).
	reqx := func(method, url, peer, proto, fwdHost string, emptyHost bool, body any) *httptest.ResponseRecorder {
		var rd io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		}
		r := httptest.NewRequest(method, url, rd)
		if body != nil {
			r.Header.Set("Content-Type", "application/json")
			if !emptyHost {
				r.Header.Set("Origin", strings.TrimSuffix(url, "/admin/api/first-run"))
			}
		}
		if emptyHost {
			r.Host = ""
		}
		if peer != "" {
			r.RemoteAddr = peer
		}
		if proto != "" {
			r.Header.Set("X-Forwarded-Proto", proto)
		}
		if fwdHost != "" {
			r.Header.Set("X-Forwarded-Host", fwdHost)
		}
		w := httptest.NewRecorder()
		e.mux.ServeHTTP(w, r)
		return w
	}
	req := func(method, url, peer, proto string, body any) *httptest.ResponseRecorder {
		return reqx(method, url, peer, proto, "", false, body)
	}
	const untrusted = "203.0.113.5:1000"
	for _, c := range []struct {
		name, url, peer, proto, fwdHost string
		emptyHost                       bool
		ok                              bool
	}{
		{name: "rebound name over http", url: "http://evil.example:8081", peer: untrusted},
		{name: "rebound name without a port", url: "http://evil.example", peer: untrusted},
		{name: "localhost. is a DNS name", url: "http://localhost.:8081", peer: untrusted},
		{name: "a name that starts with localhost", url: "http://localhost.evil.com:8081", peer: untrusted},
		{name: "a name that starts with localhost, no port", url: "http://localhost.evil.com", peer: untrusted},
		{name: "no Host", url: "http://10.0.0.5:8081", peer: untrusted, emptyHost: true},
		{name: "IPv4 loopback", url: "http://127.0.0.1:8081", peer: untrusted, ok: true},
		{name: "IPv6 loopback", url: "http://[::1]:8081", peer: untrusted, ok: true},
		{name: "localhost", url: "http://localhost:8081", peer: untrusted, ok: true},
		{name: "LAN address", url: "http://10.0.0.5:8081", peer: untrusted, ok: true},
		{name: "LAN address without a port", url: "http://10.0.0.5", peer: untrusted, ok: true},
		{name: "name over TLS", url: "https://panel.example.com", peer: untrusted, ok: true},
		{name: "name over https through a trusted proxy", url: "http://panel.example.com", peer: "192.0.2.1:1000", proto: "https", ok: true},
		{name: "forwarded proto from an untrusted peer", url: "http://panel.example.com", peer: untrusted, proto: "https"},
		{name: "forwarded host and proto from an untrusted peer", url: "http://evil.example:8081", peer: untrusted,
			proto: "https", fwdHost: "127.0.0.1"},
	} {
		w := reqx("GET", c.url+"/admin/api/first-run", c.peer, c.proto, c.fwdHost, c.emptyHost, nil)
		if c.ok && w.Code != 200 {
			t.Errorf("%s: GET %d %s", c.name, w.Code, w.Body)
		}
		if !c.ok && (w.Code != http.StatusForbidden || errCode(t, w) != "first_run_host_not_allowed") {
			t.Errorf("%s: GET %d %s", c.name, w.Code, w.Body)
		}
		if !c.ok {
			w := reqx("POST", c.url+"/admin/api/first-run", c.peer, c.proto, c.fwdHost, c.emptyHost,
				firstAdmin("evil@example.org", goodPassword, goodPassword))
			if w.Code != http.StatusForbidden || errCode(t, w) != "first_run_host_not_allowed" ||
				!strings.Contains(w.Body.String(), "open the panel by its IP address") {
				t.Errorf("%s: POST %d %s", c.name, w.Code, w.Body)
			}
		}
	}
	if n := e.userCount(); n != 0 {
		t.Fatalf("%d users after refused hosts", n)
	}
	if w := req("POST", "http://10.0.0.5:8081/admin/api/first-run", "10.0.0.9:1000", "", firstAdmin("owner@example.org", goodPassword, goodPassword)); w.Code != 201 {
		t.Fatalf("setup by IP: %d %s", w.Code, w.Body)
	}
	// Set up: any host learns only that, and goes to the sign-in.
	var st firstRunStatus
	decodeBody(t, req("GET", "http://evil.example:8081/admin/api/first-run", untrusted, "", nil), &st)
	if st.State != "done" {
		t.Fatalf("after setup, by name: %+v", st)
	}
}
