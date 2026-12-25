package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sesv2"
	"github.com/aws/aws-sdk-go-v2/service/sesv2/types"
	"github.com/jackc/pgx/v5"

	"github.com/kodbrew/openoutbox/internal/auth"
	"github.com/kodbrew/openoutbox/internal/cloudflare"
	"github.com/kodbrew/openoutbox/internal/domains"
	"github.com/kodbrew/openoutbox/internal/feedback"
	lim "github.com/kodbrew/openoutbox/internal/limiter"
	"github.com/kodbrew/openoutbox/internal/retention"
	"github.com/kodbrew/openoutbox/internal/sendctl"
	"github.com/kodbrew/openoutbox/internal/store"
	"github.com/kodbrew/openoutbox/internal/testdb"
)

const origin = "https://outbox.example"

type tenv struct {
	t   *testing.T
	st  *store.Store
	srv *Server
	mux *http.ServeMux
}

// session is a signed-in browser: its cookie and CSRF token.
type session struct{ cookie, csrf string }

func discard() *slog.Logger { return slog.New(slog.NewJSONHandler(io.Discard, nil)) }

// nxResolver: public DNS without any of the domain's records.
type nxResolver struct{}

func nx(name string) error                                                 { return &net.DNSError{Err: "no such host", Name: name, IsNotFound: true} }
func (nxResolver) LookupCNAME(_ context.Context, h string) (string, error) { return "", nx(h) }
func (nxResolver) LookupMX(_ context.Context, n string) ([]*net.MX, error) { return nil, nx(n) }
func (nxResolver) LookupTXT(_ context.Context, n string) ([]string, error) { return nil, nx(n) }

type fakeSES struct {
	created  int
	puts     int
	mailFrom string // "" = send.acme.example
	off      bool   // the custom MAIL FROM was turned off
	err      error  // returned by every read
	putErr   error  // returned by PutEmailIdentityMailFromAttributes
	onRead   func() // called at every read
}

func (f *fakeSES) GetEmailIdentity(context.Context, *sesv2.GetEmailIdentityInput, ...func(*sesv2.Options)) (*sesv2.GetEmailIdentityOutput, error) {
	if f.onRead != nil {
		f.onRead()
	}
	if f.err != nil {
		return nil, f.err
	}
	if f.created == 0 {
		return nil, &types.NotFoundException{Message: aws.String("none")}
	}
	mf := f.mailFrom
	if mf == "" && !f.off {
		mf = "send.acme.example"
	}
	return &sesv2.GetEmailIdentityOutput{DkimAttributes: &types.DkimAttributes{Status: types.DkimStatusPending, Tokens: []string{"k1", "k2", "k3"}},
		MailFromAttributes: &types.MailFromAttributes{MailFromDomain: aws.String(mf)}}, nil
}

func (f *fakeSES) CreateEmailIdentity(context.Context, *sesv2.CreateEmailIdentityInput, ...func(*sesv2.Options)) (*sesv2.CreateEmailIdentityOutput, error) {
	f.created++
	return &sesv2.CreateEmailIdentityOutput{}, nil
}

func (f *fakeSES) PutEmailIdentityMailFromAttributes(_ context.Context, in *sesv2.PutEmailIdentityMailFromAttributesInput, _ ...func(*sesv2.Options)) (*sesv2.PutEmailIdentityMailFromAttributesOutput, error) {
	if f.putErr != nil {
		return nil, f.putErr
	}
	f.puts++
	f.mailFrom, f.off = aws.ToString(in.MailFromDomain), in.MailFromDomain == nil
	return &sesv2.PutEmailIdentityMailFromAttributesOutput{}, nil
}

func newEnv(t *testing.T) *tenv {
	t.Helper()
	ctx := context.Background()
	st := store.New(testdb.New(t), []byte("test-pepper-test-pepper-test-pep"))
	for _, u := range []struct{ email, role string }{{"root@example.org", store.RoleAdmin}, {"view@example.org", store.RoleViewer}} {
		if _, err := st.CreateUser(ctx, u.email, "", u.role, auth.HashPassword("correct horse battery")); err != nil {
			t.Fatal(err)
		}
	}
	app, err := st.CreateApp(ctx, store.App{Slug: "acme", Name: "Acme"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AddSenderRule(ctx, app.ID, "*@acme.example"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetDomainStatus(ctx, "acme.example", store.DomainReady, ""); err != nil {
		t.Fatal(err)
	}
	ret, err := retention.FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	srv := &Server{Store: st, Log: discard(),
		Cfg: Config{PublicURL: origin, SessionTTL: time.Hour, LocalAuth: true},
		Control: &sendctl.Shared{Store: st, Log: discard(), Limits: lim.Config{WarmupStart: 1,
			WarmupStep: 30 * time.Second, CooldownBase: time.Minute, CooldownMax: 15 * time.Minute},
			Settings: sendctl.Settings{SES: true, AccountDaily: 50000, Relay: true, RelayRate: 2, RelayDaily: 5000}},
		Thresholds: feedback.Thresholds{}.Policy(), Resolver: nxResolver{}, Retention: ret}
	mux := http.NewServeMux()
	srv.Routes(mux)
	return &tenv{t: t, st: st, srv: srv, mux: mux}
}

// do sends a request as s (zero: no session) with the CSRF header and a same-origin Origin.
func (e *tenv) do(s session, method, path string, body any) *httptest.ResponseRecorder {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			e.t.Fatal(err)
		}
		rd = bytes.NewReader(b)
	}
	r := httptest.NewRequest(method, origin+path, rd) // https://outbox.example: TLS and Host set
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	r.Header.Set("Origin", origin)
	if s.cookie != "" {
		r.AddCookie(&http.Cookie{Name: "__Host-oob_admin", Value: s.cookie})
	}
	if s.csrf != "" {
		r.Header.Set("X-CSRF-Token", s.csrf)
	}
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, r)
	return w
}

func (e *tenv) login(email string) session {
	e.t.Helper()
	w := e.do(session{}, "POST", "/admin/api/session/login", map[string]string{"email": email, "password": "correct horse battery"})
	if w.Code != 200 {
		e.t.Fatalf("login %s: %d %s", email, w.Code, w.Body)
	}
	var s session
	for _, c := range w.Result().Cookies() {
		if c.Name == "__Host-oob_admin" {
			if !c.Secure || !c.HttpOnly || c.Path != "/" || c.SameSite != http.SameSiteStrictMode || c.Domain != "" {
				e.t.Fatalf("session cookie attributes: %+v", c)
			}
			s.cookie = c.Value
		}
	}
	var me struct {
		CSRF string `json:"csrf_token"`
	}
	decodeBody(e.t, e.do(s, "GET", "/admin/api/session", nil), &me)
	s.csrf = me.CSRF
	return s
}

func decodeBody(t *testing.T, w *httptest.ResponseRecorder, v any) {
	t.Helper()
	if err := json.Unmarshal(w.Body.Bytes(), v); err != nil {
		t.Fatalf("decode %q: %v", w.Body.String(), err)
	}
}

func errCode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var b struct {
		Error struct{ Code string } `json:"error"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &b)
	return b.Error.Code
}

func (e *tenv) auditCount() int {
	e.t.Helper()
	var n int
	if err := e.st.Pool().QueryRow(context.Background(), `SELECT count(*) FROM audit_log`).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

// auditActions lists the audit log's actions, oldest first.
func (e *tenv) auditActions() []string {
	e.t.Helper()
	rows, err := e.st.Pool().Query(context.Background(), `SELECT action FROM audit_log ORDER BY id`)
	if err != nil {
		e.t.Fatal(err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		e.t.Fatal(err)
	}
	return out
}

// samplePath fills a route's path parameters with values that parse.
func samplePath(p string) string {
	return strings.NewReplacer("{slug}", "acme", "{rule}", "*@acme.example", "{address}", "noreply@acme.example",
		"{domain}", "acme.example", "{id}", "00000000-0000-0000-0000-000000000001").Replace(p)
}

// TestRoutePermissions walks the route table: unauthenticated requests get 401, a viewer gets 403 on every admin
// route and passes the check on every viewer route, and no route a viewer may call changes anything.
func TestRoutePermissions(t *testing.T) {
	e := newEnv(t)
	viewerS := e.login("view@example.org")
	before := e.auditCount()
	for _, rt := range e.srv.routes() {
		path := samplePath(rt.path)
		var body any
		if rt.method != "GET" {
			body = map[string]any{}
		}
		if rt.role == public {
			continue
		}
		if rt.method != "GET" && rt.role == viewer && !readOnly[rt.path] {
			t.Errorf("%s %s: a viewer route that is not a GET must be read only", rt.method, rt.path)
		}
		if w := e.do(session{}, rt.method, path, body); w.Code != http.StatusUnauthorized {
			t.Errorf("%s %s unauthenticated: %d, want 401", rt.method, rt.path, w.Code)
		}
		w := e.do(viewerS, rt.method, path, body)
		switch rt.role {
		case admin:
			if w.Code != http.StatusForbidden {
				t.Errorf("%s %s as viewer: %d, want 403", rt.method, rt.path, w.Code)
			}
		case viewer:
			if w.Code == http.StatusUnauthorized || w.Code == http.StatusForbidden {
				t.Errorf("%s %s as viewer: %d %s", rt.method, rt.path, w.Code, w.Body)
			}
		}
	}
	if n := e.auditCount(); n != before {
		t.Fatalf("viewer requests wrote %d audit rows", n-before)
	}
	// A wrong or missing cookie is 401 too; an unknown API path is a JSON 404.
	if w := e.do(session{cookie: "forged"}, "GET", "/admin/api/apps", nil); w.Code != 401 {
		t.Fatalf("forged cookie: %d", w.Code)
	}
	if w := e.do(viewerS, "GET", "/admin/api/nope", nil); w.Code != 404 || errCode(t, w) != "not_found" {
		t.Fatalf("unknown route: %d %s", w.Code, w.Body)
	}
}

// publicRoutes is every route that answers without a session. A route added as public by mistake fails
// TestPublicRoutesAreKnown; one added here must also get a case in TestNoSessionWithoutLocalAuth.
var publicRoutes = map[string]bool{
	"GET /admin/api/auth/config":         true,
	"POST /admin/api/session/login":      true,
	"POST /admin/api/session/logout":     true,
	"POST /admin/api/session/setup/peek": true,
	"POST /admin/api/session/setup":      true,
	"GET /admin/api/first-run":           true,
	"POST /admin/api/first-run":          true,
	"GET /admin/auth/oidc/start":         true,
	"GET /admin/auth/oidc/callback":      true,
}

func TestPublicRoutesAreKnown(t *testing.T) {
	seen := map[string]bool{}
	for _, rt := range (&Server{}).routes() {
		k := rt.method + " " + rt.path
		if rt.role == public {
			seen[k] = true
			if !publicRoutes[k] {
				t.Errorf("%s is public but not in publicRoutes", k)
			}
		}
	}
	for k := range publicRoutes {
		if !seen[k] {
			t.Errorf("%s is in publicRoutes but not a public route", k)
		}
	}
}

// TestNoSessionWithoutLocalAuth: with password sign-in off (single sign-on only), the whole route table, without a
// session and with a forged cookie, gives no data: every viewer and admin route is 401, the password routes are 403,
// the sign-on routes redirect to the sign-in, and only the sign-in's own settings and screen state answer 200. Both
// before any user exists (first-run says "sso") and after (it says "done").
func TestNoSessionWithoutLocalAuth(t *testing.T) {
	seeded := newEnv(t)
	seeded.srv.Cfg.LocalAuth = false
	empty, _, _ := newFirstRunEnv(t, false)
	for _, c := range []struct {
		name      string
		e         *tenv
		users     int
		firstRun  string
		firstPost int
	}{
		{"no users", empty, 0, "sso", 403},
		{"seeded", seeded, 2, "done", 409},
	} {
		e := c.e
		want := map[string]int{
			"GET /admin/api/auth/config":         200,
			"POST /admin/api/session/login":      403,
			"POST /admin/api/session/logout":     200, // clears the cookie; there is nothing to return
			"POST /admin/api/session/setup/peek": 403,
			"POST /admin/api/session/setup":      403,
			"GET /admin/api/first-run":           200,
			"POST /admin/api/first-run":          c.firstPost,
			"GET /admin/auth/oidc/start":         302,
			"GET /admin/auth/oidc/callback":      302,
		}
		before := e.auditCount()
		for _, rt := range e.srv.routes() {
			k := rt.method + " " + rt.path
			path := samplePath(rt.path)
			var body any
			if rt.method != "GET" {
				body = map[string]any{"token": "x", "email": "root@example.org", "password": "correct horse battery"}
			}
			for _, s := range []session{{}, {cookie: "forged"}} {
				w := e.do(s, rt.method, path, body)
				code := http.StatusUnauthorized
				if rt.role == public {
					code = want[k]
				}
				if w.Code != code {
					t.Errorf("%s: %s (cookie %q): %d %s, want %d", c.name, k, s.cookie, w.Code, w.Body, code)
				}
				if b := w.Body.String(); strings.Contains(b, "acme") || strings.Contains(b, "@example.org") {
					t.Errorf("%s: %s (cookie %q) leaks data: %s", c.name, k, s.cookie, b)
				}
				if w.Code == 302 && !strings.HasPrefix(w.Header().Get("Location"), "/admin/login?error=") {
					t.Errorf("%s: %s redirects to %q", c.name, k, w.Header().Get("Location"))
				}
			}
		}
		if w := e.do(session{}, "GET", "/admin/api/first-run", nil); !strings.Contains(w.Body.String(), `"`+c.firstRun+`"`) {
			t.Errorf("%s: first-run: %s, want %q", c.name, w.Body, c.firstRun)
		}
		if n := e.auditCount(); n != before {
			t.Errorf("%s: requests without a session wrote %d audit rows", c.name, n-before)
		}
		if n := e.userCount(); n != c.users {
			t.Errorf("%s: users = %d, want %d", c.name, n, c.users)
		}
	}
}

// TestPeekSetup: a valid link tells whose it is, also after many page loads; wrong links are limited per link like
// the setup; with password sign-in off the peek is 403 even for a valid link.
func TestPeekSetup(t *testing.T) {
	e := newEnv(t)
	peek := func(tok string) *httptest.ResponseRecorder {
		return e.do(session{}, "POST", "/admin/api/session/setup/peek", map[string]string{"token": tok})
	}
	s := e.login("root@example.org")
	var inv struct {
		Path string `json:"setup_path"`
	}
	decodeBody(t, e.do(s, "POST", "/admin/api/users", map[string]any{"email": "peek@example.org", "role": "viewer"}), &inv)
	tok := strings.TrimPrefix(inv.Path, "/admin/setup#")
	for i := range limitPerAccount + 2 {
		if w := peek(tok); w.Code != 200 || !strings.Contains(w.Body.String(), "peek@example.org") {
			t.Fatalf("valid link, load %d: %d %s", i, w.Code, w.Body)
		}
	}
	for i := range limitPerAccount {
		if w := peek("not-a-link"); w.Code != 400 {
			t.Fatalf("wrong link %d: %d %s", i, w.Code, w.Body)
		}
	}
	if w := peek("not-a-link"); w.Code != 429 {
		t.Fatalf("over the link limit: %d %s", w.Code, w.Body)
	}
	e.srv.Cfg.LocalAuth = false
	if w := peek(tok); w.Code != 403 || strings.Contains(w.Body.String(), "peek@example.org") {
		t.Fatalf("password sign-in off: %d %s", w.Code, w.Body)
	}
}

func TestCSRFAndOrigin(t *testing.T) {
	e := newEnv(t)
	s := e.login("root@example.org")
	body := map[string]any{"slug": "beta", "name": "Beta"}
	for name, sess := range map[string]session{"no token": {cookie: s.cookie}, "wrong token": {cookie: s.cookie, csrf: "x" + s.csrf}} {
		if w := e.do(sess, "POST", "/admin/api/apps", body); w.Code != 403 || errCode(t, w) != "csrf" {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	b, _ := json.Marshal(body)
	r := httptest.NewRequest("POST", origin+"/admin/api/apps", bytes.NewReader(b))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", "https://evil.example")
	r.Header.Set("X-CSRF-Token", s.csrf)
	r.AddCookie(&http.Cookie{Name: "__Host-oob_admin", Value: s.cookie})
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Errorf("cross origin: %d", w.Code)
	}
	// A form post (not application/json) is refused even with the token.
	r = httptest.NewRequest("POST", origin+"/admin/api/apps", strings.NewReader("slug=beta"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("X-CSRF-Token", s.csrf)
	r.AddCookie(&http.Cookie{Name: "__Host-oob_admin", Value: s.cookie})
	w = httptest.NewRecorder()
	e.mux.ServeHTTP(w, r)
	if w.Code != http.StatusUnsupportedMediaType {
		t.Errorf("form post: %d", w.Code)
	}
	if w := e.do(s, "POST", "/admin/api/apps", body); w.Code != 201 {
		t.Fatalf("with token: %d %s", w.Code, w.Body)
	}
	// Sign-in from another origin is refused.
	r = httptest.NewRequest("POST", origin+"/admin/api/session/login", strings.NewReader(`{"email":"root@example.org","password":"correct horse battery"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", "https://evil.example")
	w = httptest.NewRecorder()
	e.mux.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Errorf("cross-origin login: %d", w.Code)
	}
}

func TestLoginAndSessionEnd(t *testing.T) {
	e := newEnv(t)
	if w := e.do(session{}, "POST", "/admin/api/session/login", map[string]string{"email": "root@example.org", "password": "wrong password!"}); w.Code != 401 {
		t.Fatalf("wrong password: %d", w.Code)
	}
	adminS := e.login("root@example.org")
	viewS := e.login("view@example.org")
	// Disabling the viewer ends its session at once.
	u, _ := e.st.UserByEmail(context.Background(), "view@example.org")
	if w := e.do(adminS, "PATCH", "/admin/api/users/"+u.ID.String(), map[string]any{"disabled": true}); w.Code != 200 {
		t.Fatalf("disable: %d %s", w.Code, w.Body)
	}
	if w := e.do(viewS, "GET", "/admin/api/apps", nil); w.Code != 401 {
		t.Fatalf("disabled user's session: %d", w.Code)
	}
	// The last admin cannot be demoted, and nobody changes their own account.
	me, _ := e.st.UserByEmail(context.Background(), "root@example.org")
	if w := e.do(adminS, "PATCH", "/admin/api/users/"+me.ID.String(), map[string]any{"role": "viewer"}); w.Code != 403 {
		t.Fatalf("self demotion: %d", w.Code)
	}
	other, err := e.st.CreateUser(context.Background(), "two@example.org", "", store.RoleAdmin, "")
	if err != nil {
		t.Fatal(err)
	}
	if w := e.do(adminS, "PATCH", "/admin/api/users/"+other.ID.String(), map[string]any{"disabled": true}); w.Code != 200 {
		t.Fatalf("disable second admin: %d %s", w.Code, w.Body)
	}
	if n, _ := e.st.CountActiveAdmins(context.Background()); n != 1 {
		t.Fatalf("admins = %d", n)
	}
	if w := e.do(adminS, "POST", "/admin/api/session/logout", map[string]any{}); w.Code != 200 {
		t.Fatalf("logout: %d", w.Code)
	}
	if w := e.do(adminS, "GET", "/admin/api/session", nil); w.Code != 401 {
		t.Fatalf("after logout: %d", w.Code)
	}
}

func TestInviteAndSetupLink(t *testing.T) {
	e := newEnv(t)
	s := e.login("root@example.org")
	w := e.do(s, "POST", "/admin/api/users", map[string]any{"email": "New@Example.org", "role": "viewer"})
	if w.Code != 201 {
		t.Fatalf("invite: %d %s", w.Code, w.Body)
	}
	var inv struct {
		Path string `json:"setup_path"`
		Link string `json:"setup_link"`
	}
	decodeBody(t, w, &inv)
	tok, found := strings.CutPrefix(inv.Path, "/admin/setup#")
	if !found || tok == "" || inv.Link != origin+inv.Path {
		t.Fatalf("path = %q, link = %q", inv.Path, inv.Link)
	}
	var audit string
	_ = e.st.Pool().QueryRow(context.Background(), `SELECT after::text FROM audit_log WHERE action = 'user.create'`).Scan(&audit)
	if strings.Contains(audit, tok) {
		t.Fatal("the setup link is in the audit log")
	}
	if w := e.do(session{}, "POST", "/admin/api/session/setup", map[string]string{"token": tok, "password": "short"}); w.Code != 400 {
		t.Fatalf("weak password: %d", w.Code)
	}
	w = e.do(session{}, "POST", "/admin/api/session/setup", map[string]string{"token": tok, "password": "a long enough password"})
	if w.Code != 200 {
		t.Fatalf("setup: %d %s", w.Code, w.Body)
	}
	if w := e.do(session{}, "POST", "/admin/api/session/setup", map[string]string{"token": tok, "password": "a long enough password"}); w.Code != 400 {
		t.Fatalf("link reused: %d", w.Code)
	}
	w = e.do(session{}, "POST", "/admin/api/session/login", map[string]string{"email": "new@example.org", "password": "a long enough password"})
	if w.Code != 200 {
		t.Fatalf("login after setup: %d", w.Code)
	}
}

// TestEveryMutationIsAudited makes each kind of change once and checks it left exactly its audit row(s).
func TestEveryMutationIsAudited(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	s := e.login("root@example.org")
	if err := e.st.Suppress(ctx, "bounced@example.net", "acme.example", "bounce", nil); err != nil {
		t.Fatal(err)
	}
	view, _ := e.st.UserByEmail(ctx, "view@example.org")
	var secret, tokenID string
	steps := []struct {
		method, path string
		body         any
		action       string
		rows         int
	}{
		{"POST", "/admin/api/apps", map[string]any{"slug": "beta", "name": "Beta", "hourly_limit": 50}, "app.create", 1},
		{"PATCH", "/admin/api/apps/beta", map[string]any{"weight": 3, "acts_for": []string{"acme"}}, "app.update", 1},
		{"POST", "/admin/api/apps/beta/rules", map[string]any{"rule": "*@beta.example"}, "app.rule_add", 1},
		{"PATCH", "/admin/api/apps/beta/rules/*@beta.example", map[string]any{"priorities": []int{3}}, "app.rule_priorities", 1},
		{"DELETE", "/admin/api/apps/beta/rules/*@beta.example", nil, "app.rule_remove", 1},
		{"POST", "/admin/api/apps/beta/reserved", map[string]any{"address": "noreply@beta.example"}, "app.reserve", 1},
		{"DELETE", "/admin/api/apps/beta/reserved/noreply@beta.example", nil, "app.unreserve", 1},
		{"POST", "/admin/api/apps/beta/reputation/reset", map[string]any{}, "app.reputation_reset", 1},
		{"PUT", "/admin/api/domains/beta.example/status", map[string]any{"status": "pending"}, "domain.status", 1},
		{"POST", "/admin/api/tokens", map[string]any{"app": "beta", "mode": "test", "scopes": []string{"send"}}, "token.create", 1},
		{"POST", "/admin/api/tokens/{token}/revoke", map[string]any{}, "token.revoke", 1},
		{"POST", "/admin/api/suppressions/remove", map[string]any{"domain": "acme.example", "address": "bounced@example.net"}, "suppression.remove", 1},
		{"POST", "/admin/api/sending/pause", map[string]any{"reason": "maintenance"}, "sending.pause", 1},
		{"POST", "/admin/api/sending/resume", map[string]any{"reason": "done"}, "sending.resume", 1},
		{"PUT", "/admin/api/sending/limits/rate", map[string]any{"value": 5, "revision": 0}, "sending.limit", 1},
		{"PATCH", "/admin/api/settings", map[string]any{"retention.mode": "on", "retention.content_days": 10}, "settings.update", 2},
		{"POST", "/admin/api/users", map[string]any{"email": "third@example.org", "role": "admin"}, "user.create", 1},
		{"PATCH", "/admin/api/users/" + view.ID.String(), map[string]any{"role": "admin"}, "user.update", 1},
		{"POST", "/admin/api/users/" + view.ID.String() + "/password-link", map[string]any{}, "user.password_link", 1},
	}
	for _, st := range steps {
		before := e.auditCount()
		w := e.do(s, st.method, strings.ReplaceAll(st.path, "{token}", tokenID), st.body)
		if w.Code >= 300 {
			t.Fatalf("%s %s: %d %s", st.method, st.path, w.Code, w.Body)
		}
		if st.action == "token.create" {
			var tr struct {
				Token  struct{ ID string } `json:"token"`
				Secret string              `json:"secret"`
			}
			decodeBody(t, w, &tr)
			tokenID, secret = tr.Token.ID, tr.Secret
			if !strings.HasPrefix(secret, "oobs_test_") {
				t.Fatalf("secret = %q", secret)
			}
		}
		var n int
		if err := e.st.Pool().QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action = $1 AND actor = 'root@example.org'
			AND id > (SELECT coalesce(max(id), 0) FROM audit_log) - $2`, st.action, st.rows).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if got := e.auditCount() - before; got != st.rows || n != st.rows {
			t.Errorf("%s %s: %d audit rows (%d of %s), want %d", st.method, st.path, got, n, st.action, st.rows)
		}
	}
	// Neither the token secret nor the plain suppressed address is in the audit log.
	var all string
	_ = e.st.Pool().QueryRow(ctx, `SELECT string_agg(coalesce(before::text, '') || coalesce(after::text, ''), ' ') FROM audit_log`).Scan(&all)
	if strings.Contains(all, secret) || strings.Contains(all, "bounced@example.net") {
		t.Fatalf("a secret or an address reached the audit log: %s", all)
	}
	// The effective settings say where each value comes from.
	var gs struct {
		Settings []struct{ Key, Value, Source string } `json:"settings"`
	}
	decodeBody(t, e.do(s, "GET", "/admin/api/settings", nil), &gs)
	for _, x := range gs.Settings {
		want := retention.SourceEnv
		if x.Key == retention.KeyMode || x.Key == retention.KeyContentDays {
			want = retention.SourceDB
		}
		if x.Source != want {
			t.Errorf("%s: source %s, want %s", x.Key, x.Source, want)
		}
	}
	// The audit list filters by action prefix.
	var al struct {
		Entries []store.AuditEntry `json:"entries"`
	}
	decodeBody(t, e.do(s, "GET", "/admin/api/audit?action=app.", nil), &al)
	if len(al.Entries) != 8 {
		t.Fatalf("app.* audit entries = %d", len(al.Entries))
	}
}

func TestRetentionSettingBounds(t *testing.T) {
	e := newEnv(t)
	s := e.login("root@example.org")
	for _, body := range []map[string]any{
		{"retention.content_days": 31}, {"retention.content_days": 0}, {"retention.hash_days": 91},
		{"retention.rows_days": 731}, {"retention.suppression_days": 364}, {"retention.mode": "always"},
		{"retention.unknown": 1}, {"retention.content_days": 7.5},
	} {
		if w := e.do(s, "PATCH", "/admin/api/settings", body); w.Code != 400 {
			t.Errorf("%v: %d %s", body, w.Code, w.Body)
		}
	}
	if n := e.auditCount(); n != 0 {
		t.Fatalf("refused settings wrote %d audit rows", n)
	}
	w := e.do(s, "PATCH", "/admin/api/settings", map[string]any{"retention.hash_days": 90, "retention.rows_days": "730"})
	if w.Code != 200 {
		t.Fatalf("in bounds: %d %s", w.Code, w.Body)
	}
	stored, _ := e.st.Settings(context.Background())
	c, src := retention.Effective(stored, e.srv.Retention)
	if c.HashDays != 90 || c.RowsDays != 730 || src[retention.KeyHashDays] != retention.SourceDB {
		t.Fatalf("effective = %+v %v", c, src)
	}
	// null removes the stored value: the environment's applies again.
	if w := e.do(s, "PATCH", "/admin/api/settings", map[string]any{"retention.hash_days": nil}); w.Code != 200 {
		t.Fatalf("reset: %d", w.Code)
	}
	stored, _ = e.st.Settings(context.Background())
	if c, src = retention.Effective(stored, e.srv.Retention); c.HashDays != 30 || src[retention.KeyHashDays] != retention.SourceEnv {
		t.Fatalf("after reset = %+v %v", c, src)
	}
}

func TestStatsWindow(t *testing.T) {
	e := newEnv(t)
	s := e.login("view@example.org")
	to := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	q := func(from time.Time, extra string) string {
		return "/admin/api/stats/volume?from=" + from.Format(time.RFC3339) + "&to=" + to.Format(time.RFC3339) + extra
	}
	if w := e.do(s, "GET", q(to.Add(-90*24*time.Hour-time.Second), ""), nil); w.Code != 400 || errCode(t, w) != "window_too_large" {
		t.Fatalf("91 days: %d %s", w.Code, w.Body)
	}
	w := e.do(s, "GET", q(to.Add(-90*24*time.Hour), ""), nil)
	var res struct{ Bucket string }
	decodeBody(t, w, &res)
	if w.Code != 200 || res.Bucket != "day" {
		t.Fatalf("90 days: %d %s", w.Code, w.Body)
	}
	if w := e.do(s, "GET", q(to, ""), nil); w.Code != 400 {
		t.Fatalf("empty window: %d", w.Code)
	}
	if w := e.do(s, "GET", q(to.Add(-time.Hour), "&bucket=minute"), nil); w.Code != 400 {
		t.Fatalf("bad bucket: %d", w.Code)
	}
	if w := e.do(s, "GET", "/admin/api/stats/volume", nil); w.Code != 200 {
		t.Fatalf("default window: %d %s", w.Code, w.Body)
	}
}

func TestMessagesContentAdminOnlyAndAudited(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	app, _ := e.st.AppBySlug(ctx, "acme")
	enq, err := e.st.Enqueue(ctx, store.NewMessage{AppID: app.ID, ForAppID: app.ID, TokenID: "oobk_live_0000000000000000",
		Mode: "live", IdempotencyKey: "k1", RequestHash: store.HashRequest([]byte("k1")), Priority: 2,
		FromAddr: "no-reply@acme.example", Recipients: []string{"ayse@example.net"}, Subject: "Your receipt", Text: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	id := enq.ID.String()
	viewS, adminS := e.login("view@example.org"), e.login("root@example.org")

	w := e.do(viewS, "GET", "/admin/api/messages/"+id, nil)
	if w.Code != 200 || strings.Contains(w.Body.String(), "Your receipt") || strings.Contains(w.Body.String(), "ayse@") {
		t.Fatalf("viewer metadata: %d %s", w.Code, w.Body)
	}
	if w := e.do(viewS, "POST", "/admin/api/messages/"+id+"/content", map[string]any{}); w.Code != 403 {
		t.Fatalf("viewer content: %d", w.Code)
	}
	// The content view writes an audit row, so it is a POST under the CSRF rules: no GET, no request without the token.
	before := e.auditCount()
	if w := e.do(adminS, "GET", "/admin/api/messages/"+id+"/content", nil); w.Code == 200 {
		t.Fatalf("content by GET: %d", w.Code)
	}
	if w := e.do(session{cookie: adminS.cookie}, "POST", "/admin/api/messages/"+id+"/content", map[string]any{}); w.Code != 403 || errCode(t, w) != "csrf" {
		t.Fatalf("content without CSRF: %d %s", w.Code, w.Body)
	}
	if e.auditCount() != before {
		t.Fatal("a refused content request was audited")
	}
	// A failed event's detail can echo the address: GET /messages/{id} hides it for every role, the audited content
	// view has it.
	if _, err := e.st.Pool().Exec(ctx, `INSERT INTO events (message_id, app_id, type, detail, occurred_at)
		SELECT id, app_id, 'failed', '550 5.1.1 <ayse@example.net>: unknown user', now() FROM messages WHERE id = $1`, enq.ID); err != nil {
		t.Fatal(err)
	}
	for _, sess := range []session{viewS, adminS} {
		w := e.do(sess, "GET", "/admin/api/messages/"+id, nil)
		if w.Code != 200 || strings.Contains(w.Body.String(), "ayse@") || !strings.Contains(w.Body.String(), `"detail_hidden":true`) {
			t.Fatalf("message detail: %d %s", w.Code, w.Body)
		}
	}
	if e.auditCount() != before {
		t.Fatal("reading the message detail was audited")
	}
	w = e.do(adminS, "POST", "/admin/api/messages/"+id+"/content", map[string]any{})
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Your receipt") {
		t.Fatalf("admin content: %d %s", w.Code, w.Body)
	}
	var cv struct {
		Content struct {
			EventDetails []eventView `json:"event_details"`
		} `json:"content"`
	}
	decodeBody(t, w, &cv)
	if len(cv.Content.EventDetails) != 1 || cv.Content.EventDetails[0].Type != "failed" ||
		!strings.Contains(cv.Content.EventDetails[0].Detail, "ayse@example.net") {
		t.Fatalf("event details in the content view: %+v", cv.Content.EventDetails)
	}
	var target string
	if err := e.st.Pool().QueryRow(ctx, `SELECT target FROM audit_log WHERE action = 'message.content_view'`).Scan(&target); err != nil || target != id || e.auditCount() != before+1 {
		t.Fatalf("content view audit: %q %v", target, err)
	}

	// The list shows a viewer no subject and writes no audit row; an admin gets 40 characters and one row per query.
	before = e.auditCount()
	w = e.do(viewS, "POST", "/admin/api/messages/search", map[string]any{})
	if w.Code != 200 || strings.Contains(w.Body.String(), "receipt") || e.auditCount() != before {
		t.Fatalf("viewer list: %d %s", w.Code, w.Body)
	}
	var list struct{ Messages []messageView }
	decodeBody(t, e.do(adminS, "POST", "/admin/api/messages/search", map[string]any{"recipient": "ayse@example.net"}), &list)
	if len(list.Messages) != 1 || list.Messages[0].SubjectPreview != "Your receipt" || e.auditCount() != before+1 {
		t.Fatalf("admin list: %+v", list.Messages)
	}
	var after string
	if err := e.st.Pool().QueryRow(ctx, `SELECT after::text FROM audit_log WHERE action = 'message.list_subjects'`).Scan(&after); err != nil ||
		!strings.Contains(after, `"count": 1`) || !strings.Contains(after, `"recipient": true`) || strings.Contains(after, "ayse") {
		t.Fatalf("list audit: %s %v", after, err)
	}

	// Search by exact recipient: plain before the address window, the HMAC after it.
	search := func() int {
		var res struct{ Messages []messageView }
		decodeBody(t, e.do(viewS, "POST", "/admin/api/messages/search", map[string]any{"recipient": "Ayse@Example.net"}), &res)
		return len(res.Messages)
	}
	if n := search(); n != 1 {
		t.Fatalf("plain recipient search: %d", n)
	}
	if _, err := e.st.Pool().Exec(ctx, `UPDATE messages SET status = 'delivered'`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.RetentionWith(ctx, time.Now().Add(40*24*time.Hour), store.DefaultRetentionWindows, false); err != nil {
		t.Fatal(err)
	}
	if n := search(); n != 1 {
		t.Fatalf("hashed recipient search: %d", n)
	}
	// Past both windows the content view is gone (and not audited).
	before = e.auditCount()
	if w := e.do(adminS, "POST", "/admin/api/messages/"+id+"/content", map[string]any{}); w.Code != 410 || e.auditCount() != before {
		t.Fatalf("purged content: %d", w.Code)
	}
}

func TestDomainDNSAndCheck(t *testing.T) {
	e := newEnv(t)
	viewS, adminS := e.login("view@example.org"), e.login("root@example.org")
	var res struct {
		Records []domains.RecordStatus `json:"records"`
	}
	w := e.do(viewS, "GET", "/admin/api/domains/acme.example/dns", nil)
	decodeBody(t, w, &res)
	if w.Code != 200 || len(res.Records) != 3 || res.Records[0].Status != domains.RecordMissing {
		t.Fatalf("viewer dns: %d %s", w.Code, w.Body)
	}
	if w := e.do(viewS, "POST", "/admin/api/domains/acme.example/dns/check", map[string]any{}); w.Code != 403 {
		t.Fatalf("viewer check: %d", w.Code)
	}
	if w := e.do(adminS, "POST", "/admin/api/domains/acme.example/dns/check", map[string]any{}); w.Code != 409 {
		t.Fatalf("check with the automation off: %d", w.Code)
	}
	ses := &fakeSES{}
	e.srv.Domains = &domains.Provisioner{SES: ses, Store: e.st, Log: discard(), Resolver: nxResolver{}}
	w = e.do(adminS, "POST", "/admin/api/domains/acme.example/dns/check", map[string]any{})
	var cr struct{ Domain domainView }
	decodeBody(t, w, &cr)
	// The domain was set ready by hand, so it is check-only: no SES identity is created for it, and as it has none the
	// check marks it broken.
	if w.Code != 200 || ses.created != 0 || cr.Domain.DNSMode != store.DNSManual || cr.Domain.Status != store.DomainBroken ||
		cr.Domain.Detail != "identity_missing" || !cr.Domain.CheckOnly {
		t.Fatalf("admin check: %d %s", w.Code, w.Body)
	}
	if got := e.auditActions(); strings.Join(got, ",") != "domain.check_started,domain.check" {
		t.Fatalf("check audit rows = %v", got)
	}
	decodeBody(t, e.do(viewS, "GET", "/admin/api/domains/acme.example/dns", nil), &res)
	if len(res.Records) != 3 { // MX, SPF, DMARC: a check-only domain gets no identity, so there are no DKIM tokens
		t.Fatalf("records of a check-only domain without an identity: %+v", res.Records)
	}
}

// TestDomainCheckAuditedBeforeSES: "check now" can change SES, so its domain.check_started row is committed before
// SES is called; a failed check leaves domain.check_failed.
func TestDomainCheckAuditedBeforeSES(t *testing.T) {
	e := newEnv(t)
	adminS := e.login("root@example.org")
	var atCall []string
	ses := &fakeSES{err: errors.New("ses unavailable"), onRead: func() { atCall = e.auditActions() }}
	e.srv.Domains = &domains.Provisioner{SES: ses, Store: e.st, Log: discard(), Resolver: nxResolver{}}
	if w := e.do(adminS, "POST", "/admin/api/domains/acme.example/dns/check", map[string]any{}); w.Code != 502 {
		t.Fatalf("failed check: %d %s", w.Code, w.Body)
	}
	if strings.Join(atCall, ",") != "domain.check_started" {
		t.Fatalf("audit rows when SES was called: %v", atCall)
	}
	if got := e.auditActions(); strings.Join(got, ",") != "domain.check_started,domain.check_failed" {
		t.Fatalf("audit rows after a failed check: %v", got)
	}
}

// An identity that existed before the first check keeps its own MAIL FROM: the record list (the UI's DNS card) asks
// for the MX and SPF records of that domain, and the domain says the identity is an existing one.
func TestDomainDNSExistingIdentity(t *testing.T) {
	e := newEnv(t)
	adminS := e.login("root@example.org")
	ses := &fakeSES{created: 1, mailFrom: "mail.acme.example"} // exists already
	e.srv.Domains = &domains.Provisioner{SES: ses, Store: e.st, Log: discard(), Resolver: nxResolver{}}
	if w := e.do(adminS, "POST", "/admin/api/domains/acme.example/dns/check", map[string]any{}); w.Code != 200 {
		t.Fatalf("check: %d %s", w.Code, w.Body)
	}
	if ses.created != 1 || ses.puts != 0 {
		t.Fatalf("existing identity changed: created %d puts %d", ses.created, ses.puts)
	}
	var res struct {
		Domain  domainView             `json:"domain"`
		Records []domains.RecordStatus `json:"records"`
	}
	decodeBody(t, e.do(adminS, "GET", "/admin/api/domains/acme.example/dns", nil), &res)
	if !res.Domain.IdentityExisting || res.Domain.MailFrom != "mail.acme.example" {
		t.Fatalf("domain view: %+v", res.Domain)
	}
	if len(res.Records) < 2 || res.Records[0].Name != "mail.acme.example" || res.Records[1].Name != "mail.acme.example" {
		t.Fatalf("records: %+v", res.Records)
	}
}

func TestSPAFallback(t *testing.T) {
	e := newEnv(t)
	for _, p := range []string{"/admin/", "/admin/apps/acme"} {
		w := e.do(session{}, "GET", p, nil)
		if w.Code != 200 || !strings.Contains(w.Body.String(), "OpenOutbox admin") || w.Header().Get("X-Frame-Options") != "DENY" {
			t.Errorf("%s: %d", p, w.Code)
		}
	}
	if w := e.do(session{}, "POST", "/admin/", map[string]any{}); w.Code != 405 {
		t.Errorf("POST /admin/: %d", w.Code)
	}
}

// raw sends a request with full control over the URL (scheme and Host), the peer address and the headers.
func (e *tenv) raw(method, url, remote string, hdr map[string]string, cookie *http.Cookie, body string) *httptest.ResponseRecorder {
	e.t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	r := httptest.NewRequest(method, url, rd)
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if remote != "" {
		r.RemoteAddr = remote
	}
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	if cookie != nil {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, r)
	return w
}

func sessionCookieOf(w *httptest.ResponseRecorder) *http.Cookie {
	for _, c := range w.Result().Cookies() {
		if strings.HasSuffix(c.Name, "oob_admin") && c.Value != "" {
			return c
		}
	}
	return nil
}

const loginBody = `{"email":"root@example.org","password":"correct horse battery"}`

// TestPanelByIPOverHTTP: with no configured origin the panel serves the host it is reached on; on plain http the
// session cookie is host-only without the __Host- prefix and not Secure, and it is bound to that origin.
func TestPanelByIPOverHTTP(t *testing.T) {
	e := newEnv(t)
	e.srv.Cfg.PublicURL = ""
	const ip = "http://203.0.113.7:8081"
	w := e.raw("POST", ip+"/admin/api/session/login", "", map[string]string{"Origin": ip}, nil, loginBody)
	if w.Code != 200 {
		t.Fatalf("login by IP: %d %s", w.Code, w.Body)
	}
	c := sessionCookieOf(w)
	if c == nil || c.Name != "oob_admin" || c.Secure || !c.HttpOnly || c.Path != "/" || c.Domain != "" ||
		c.SameSite != http.SameSiteStrictMode {
		t.Fatalf("http cookie: %+v", c)
	}
	if w := e.raw("GET", ip+"/admin/api/session", "", nil, c, ""); w.Code != 200 {
		t.Fatalf("session by IP: %d", w.Code)
	}
	// DNS rebinding: a page on another name that resolves to the panel sends the cookie with its own Origin and
	// Host. Both agree, so the Origin check passes, but the session was issued for another origin.
	const evil = "http://rebind.example:8081"
	if w := e.raw("GET", evil+"/admin/api/session", "", map[string]string{"Origin": evil}, c, ""); w.Code != 401 {
		t.Fatalf("rebound host: %d", w.Code)
	}
	// An Origin that does not match the Host is refused.
	if w := e.raw("POST", ip+"/admin/api/session/login", "", map[string]string{"Origin": evil}, nil, loginBody); w.Code != 403 {
		t.Fatalf("mismatched origin: %d", w.Code)
	}
	// Without a public URL a password link is a path only.
	var me struct {
		CSRF string `json:"csrf_token"`
	}
	decodeBody(t, e.raw("GET", ip+"/admin/api/session", "", nil, c, ""), &me)
	w = e.raw("POST", ip+"/admin/api/users", "", map[string]string{"Origin": ip, "X-CSRF-Token": me.CSRF}, c,
		`{"email":"ip@example.org","role":"viewer"}`)
	var inv map[string]any
	decodeBody(t, w, &inv)
	if p, _ := inv["setup_path"].(string); w.Code != 201 || !strings.HasPrefix(p, "/admin/setup#") || inv["setup_link"] != nil {
		t.Fatalf("invite without public URL: %d %v", w.Code, inv)
	}
}

// TestForwardedHeaders: X-Forwarded-Host and -Proto count only from a trusted proxy.
func TestForwardedHeaders(t *testing.T) {
	e := newEnv(t)
	e.srv.Cfg.PublicURL = ""
	const public = "https://mail-admin.example"
	hdr := map[string]string{"Origin": public, "X-Forwarded-Host": "mail-admin.example", "X-Forwarded-Proto": "https"}
	// From an untrusted peer the forwarded headers are ignored: the origin is the request's own http://10.0.0.5:8081.
	if w := e.raw("POST", "http://10.0.0.5:8081/admin/api/session/login", "198.51.100.9:4000", hdr, nil, loginBody); w.Code != 403 {
		t.Fatalf("untrusted forwarded host: %d %s", w.Code, w.Body)
	}
	e.srv.Cfg.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("198.51.100.0/24")}
	w := e.raw("POST", "http://10.0.0.5:8081/admin/api/session/login", "198.51.100.9:4000", hdr, nil, loginBody)
	if w.Code != 200 {
		t.Fatalf("trusted proxy: %d %s", w.Code, w.Body)
	}
	c := sessionCookieOf(w)
	if c == nil || c.Name != "__Host-oob_admin" || !c.Secure || c.Domain != "" || c.SameSite != http.SameSiteStrictMode {
		t.Fatalf("https cookie behind proxy: %+v", c)
	}
	if w := e.raw("GET", "http://10.0.0.5:8081/admin/api/session", "198.51.100.9:4000", hdr, c, ""); w.Code != 200 {
		t.Fatalf("session behind proxy: %d", w.Code)
	}
	// Only the right-most value counts: the one the proxy set. A client can put its own values before it.
	for v, want := range map[string]int{"evil.example, mail-admin.example": 200, "mail-admin.example, evil.example": 403} {
		h := map[string]string{"Origin": public, "X-Forwarded-Host": v, "X-Forwarded-Proto": "http, https"}
		if w := e.raw("POST", "http://10.0.0.5:8081/admin/api/session/login", "198.51.100.9:4000", h, nil, loginBody); w.Code != want {
			t.Errorf("X-Forwarded-Host %q: %d, want %d", v, w.Code, want)
		}
	}
	// The same cookie sent straight to the listener (not through the proxy) is for another origin.
	if w := e.raw("GET", "http://10.0.0.5:8081/admin/api/session", "", nil, c, ""); w.Code != 401 {
		t.Fatalf("cookie off the proxy: %d", w.Code)
	}
}

func TestConfigPublicURL(t *testing.T) {
	t.Setenv("OPENOUTBOX_ADMIN_PUBLIC_URL", "")
	t.Setenv("OPENOUTBOX_ADMIN_LISTEN", "")
	t.Setenv("OPENOUTBOX_OIDC_ISSUER", "")
	c, err := ConfigFromEnv()
	if err != nil || c.Listen != ":8081" || c.PublicURL != "" {
		t.Fatalf("defaults: %+v %v", c, err)
	}
	t.Setenv("OPENOUTBOX_OIDC_ISSUER", "https://idp.example")
	t.Setenv("OPENOUTBOX_OIDC_CLIENT_ID", "outbox")
	t.Setenv("OPENOUTBOX_OIDC_CLIENT_SECRET", "test-only")
	if _, err := ConfigFromEnv(); err == nil || !strings.Contains(err.Error(), "OPENOUTBOX_ADMIN_PUBLIC_URL is required") {
		t.Fatalf("oidc without a public URL: %v", err)
	}
	t.Setenv("OPENOUTBOX_ADMIN_PUBLIC_URL", "https://Outbox.Example/")
	c, err = ConfigFromEnv()
	if err != nil || c.PublicURL != "https://outbox.example" || c.OIDC.RedirectURL != "https://outbox.example/admin/auth/oidc/callback" ||
		!c.OIDC.SecureCookie {
		t.Fatalf("oidc with a public URL: %+v %v", c.OIDC, err)
	}
}

// TestLoginAccountCounterFull: wrong passwords from anywhere fill an account's counter, but do not lock its owner out.
// A wrong password then gets 429, for known and unknown emails alike; the right one signs in. The IP limit still
// refuses everything.
func TestLoginAccountCounterFull(t *testing.T) {
	e := newEnv(t)
	try := func(email, pw string) int {
		return e.do(session{}, "POST", "/admin/api/session/login", map[string]string{"email": email, "password": pw}).Code
	}
	for _, email := range []string{"root@example.org", "nobody@example.org"} {
		for i := range limitPerAccount {
			if c := try(email, "wrong password!"); c != 401 {
				t.Fatalf("%s attempt %d: %d", email, i, c)
			}
		}
		if c := try(email, "wrong password!"); c != 429 {
			t.Fatalf("%s over the account limit: %d", email, c)
		}
	}
	if c := try("root@example.org", "correct horse battery"); c != 200 {
		t.Fatalf("the owner with a full counter: %d", c)
	}
	if c := try("root@example.org", "wrong password!"); c != 401 {
		t.Fatalf("after a sign-in the counter starts again: %d", c)
	}
	for i := 0; ; i++ {
		if c := try(fmt.Sprintf("x%d@example.org", i), "wrong password!"); c == 429 {
			break
		} else if i > limitPerIP {
			t.Fatal("the IP limit never applied")
		}
	}
	if c := try("view@example.org", "correct horse battery"); c != 429 {
		t.Fatalf("right password from a refused IP: %d", c)
	}
}

// TestSetupLinkCheckedFirst: a wrong link is refused before the password policy and the hash, and each link and
// client is rate limited.
func TestSetupLinkCheckedFirst(t *testing.T) {
	e := newEnv(t)
	setup := func(tok, pw string) *httptest.ResponseRecorder {
		return e.do(session{}, "POST", "/admin/api/session/setup", map[string]string{"token": tok, "password": pw})
	}
	if w := setup("not-a-link", "short"); w.Code != 400 || errCode(t, w) != "invalid_link" {
		t.Fatalf("wrong link with a weak password: %d %s", w.Code, w.Body)
	}
	s := e.login("root@example.org")
	var inv struct {
		Path string `json:"setup_path"`
	}
	decodeBody(t, e.do(s, "POST", "/admin/api/users", map[string]any{"email": "link@example.org", "role": "viewer"}), &inv)
	tok := strings.TrimPrefix(inv.Path, "/admin/setup#")
	for i := range limitPerAccount {
		if w := setup(tok, "short"); w.Code != 400 || errCode(t, w) != "invalid" {
			t.Fatalf("weak password %d: %d %s", i, w.Code, w.Body)
		}
	}
	if w := setup(tok, "a long enough password"); w.Code != 429 {
		t.Fatalf("over the link limit: %d %s", w.Code, w.Body)
	}
}

// TestOIDCLinkAudited: an existing account taken over by a provider identity (a password account with
// OIDC_LINK_EXISTING, or an invited one) leaves a user.link_oidc row in the same transaction; a new account only its
// user.create row.
func TestOIDCLinkAudited(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.srv.Cfg.OIDCLinkExisting, e.srv.Cfg.OIDCAutoCreate = true, true
	if _, err := e.st.CreateUser(ctx, "invited@example.org", "", store.RoleViewer, ""); err != nil {
		t.Fatal(err)
	}
	id := func(email string) auth.Identity {
		return auth.Identity{Issuer: "https://idp.example", Subject: "sub-" + email, Email: email, EmailVerified: true}
	}
	for _, c := range []struct {
		email       string
		hasPassword bool
	}{{"root@example.org", true}, {"invited@example.org", false}} {
		u, err := e.srv.resolveOIDCUser(ctx, id(c.email))
		if err != nil || u.HasPassword() || !u.SSO() {
			t.Fatalf("%s: %+v %v", c.email, u, err)
		}
		var actor, before, after string
		if err := e.st.Pool().QueryRow(ctx, `SELECT actor, before::text, after::text FROM audit_log
			WHERE action = 'user.link_oidc' AND target = $1`, c.email).Scan(&actor, &before, &after); err != nil {
			t.Fatalf("%s: no link audit row: %v", c.email, err)
		}
		if actor != "oidc" || !strings.Contains(before, fmt.Sprintf(`"has_password": %v`, c.hasPassword)) ||
			!strings.Contains(before, `"last_login"`) || !strings.Contains(after, `"issuer": "https://idp.example"`) ||
			!strings.Contains(after, `"via": "email_match"`) {
			t.Fatalf("%s link audit: %s %s %s", c.email, actor, before, after)
		}
	}
	// The next sign-in finds the account by its subject: no new row. A new account has its user.create row only.
	n := e.auditCount()
	if _, err := e.srv.resolveOIDCUser(ctx, id("root@example.org")); err != nil || e.auditCount() != n {
		t.Fatalf("second sign-in: %v, %d rows", err, e.auditCount()-n)
	}
	if _, err := e.srv.resolveOIDCUser(ctx, id("fresh@example.org")); err != nil {
		t.Fatal(err)
	}
	if got := e.auditActions(); got[len(got)-1] != "user.create" || e.auditCount() != n+1 {
		t.Fatalf("new account audit: %v", got)
	}
}

// sessionTimes reads a session's idle expiry and cap, and its length from sign-in to the cap.
func (e *tenv) sessionTimes(s session) (expires, maxExpires time.Time, length time.Duration) {
	e.t.Helper()
	h := e.srv.sessionHash(httptest.NewRequest("GET", origin+"/", nil), s.cookie)
	var secs float64
	if err := e.st.Pool().QueryRow(context.Background(), `SELECT expires_at, max_expires_at,
		extract(epoch FROM max_expires_at - created_at) FROM sessions WHERE id_hash = $1`, h).Scan(&expires, &maxExpires, &secs); err != nil {
		e.t.Fatal(err)
	}
	return expires, maxExpires, time.Duration(secs) * time.Second
}

// TestBackgroundRequestsDoNotSlide: a request marked X-OO-Background (the panel's polls) is served but does not move
// the idle expiry; any other request does.
func TestBackgroundRequestsDoNotSlide(t *testing.T) {
	e := newEnv(t)
	s := e.login("view@example.org")
	h := e.srv.sessionHash(httptest.NewRequest("GET", origin+"/", nil), s.cookie)
	if _, err := e.st.Pool().Exec(context.Background(), `UPDATE sessions SET expires_at = now() + interval '5 minutes' WHERE id_hash = $1`, h); err != nil {
		t.Fatal(err)
	}
	before, _, _ := e.sessionTimes(s)
	c := &http.Cookie{Name: "__Host-oob_admin", Value: s.cookie}
	if w := e.raw("GET", origin+"/admin/api/sending", "", map[string]string{"X-OO-Background": "1"}, c, ""); w.Code != 200 {
		t.Fatalf("background poll: %d %s", w.Code, w.Body)
	}
	if after, _, _ := e.sessionTimes(s); !after.Equal(before) {
		t.Fatalf("a background poll moved the expiry: %v -> %v", before, after)
	}
	if w := e.raw("GET", origin+"/admin/api/sending", "", nil, c, ""); w.Code != 200 {
		t.Fatalf("user request: %d", w.Code)
	}
	if after, _, _ := e.sessionTimes(s); after.Sub(before) < 50*time.Minute { // idle timeout 1 h in the test env
		t.Fatalf("a user request did not slide the expiry: %v -> %v", before, after)
	}
}

// TestSSOSessionCap: a single sign-on session ends 12 hours after sign-in however active it is; a password session
// keeps the 30-day cap. Sliding never passes the cap.
func TestSSOSessionCap(t *testing.T) {
	e := newEnv(t)
	e.srv.Cfg.SessionTTL = 24 * time.Hour
	ctx := context.Background()
	u, err := e.st.UserByEmail(ctx, "view@example.org")
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	if err := e.srv.startSession(w, httptest.NewRequest("GET", origin+"/admin/auth/oidc/callback", nil), e.st, u, store.SessionOIDC); err != nil {
		t.Fatal(err)
	}
	c := sessionCookieOf(w)
	if c == nil || c.MaxAge != int((12*time.Hour).Seconds()) {
		t.Fatalf("sso cookie: %+v", c)
	}
	sso := session{cookie: c.Value}
	exp, maxExp, length := e.sessionTimes(sso)
	if length != 12*time.Hour || exp.After(maxExp) {
		t.Fatalf("sso session: expires %v, cap %v, length %v", exp, maxExp, length)
	}
	var me struct {
		Session struct{ Method string } `json:"session"`
	}
	decodeBody(t, e.do(sso, "GET", "/admin/api/session", nil), &me)
	if me.Session.Method != store.SessionOIDC {
		t.Fatalf("session method: %q", me.Session.Method)
	}
	if exp, maxExp, _ := e.sessionTimes(sso); exp.After(maxExp) {
		t.Fatalf("sliding passed the cap: %v > %v", exp, maxExp)
	}
	if _, _, length := e.sessionTimes(e.login("root@example.org")); length != 30*24*time.Hour {
		t.Fatalf("password session length: %v", length)
	}
	// Twelve hours later the session is over, even though it was used a minute ago.
	h := e.srv.sessionHash(httptest.NewRequest("GET", origin+"/", nil), sso.cookie)
	if _, err := e.st.Pool().Exec(ctx, `UPDATE sessions SET created_at = created_at - interval '12 hours 1 minute',
		max_expires_at = max_expires_at - interval '12 hours 1 minute', expires_at = now() + interval '23 hours' WHERE id_hash = $1`, h); err != nil {
		t.Fatal(err)
	}
	if w := e.do(sso, "GET", "/admin/api/session", nil); w.Code != 401 {
		t.Fatalf("sso session after 12 h: %d", w.Code)
	}
}

// TestAddressSearchesAuditedAndLimited: a search by recipient or suppressed address is audited for every role, with
// the fact and never the address, and limited per user.
func TestAddressSearchesAuditedAndLimited(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	viewS, adminS := e.login("view@example.org"), e.login("root@example.org")
	actions := func() string {
		n := e.auditActions()
		return strings.Join(n, ",")
	}
	if w := e.do(viewS, "POST", "/admin/api/messages/search", map[string]any{}); w.Code != 200 || actions() != "" {
		t.Fatalf("viewer list without an address: %d %v", w.Code, actions())
	}
	if w := e.do(viewS, "POST", "/admin/api/messages/search", map[string]any{"recipient": "ayse@example.net"}); w.Code != 200 {
		t.Fatalf("viewer recipient search: %d %s", w.Code, w.Body)
	}
	if w := e.do(viewS, "POST", "/admin/api/suppressions/search", map[string]any{"address": "ayse@example.net"}); w.Code != 200 {
		t.Fatalf("viewer suppression search: %d %s", w.Code, w.Body)
	}
	if w := e.do(adminS, "POST", "/admin/api/messages/search", map[string]any{"recipient": "ayse@example.net"}); w.Code != 200 {
		t.Fatalf("admin recipient search: %d %s", w.Code, w.Body)
	}
	if got := actions(); got != "message.search_recipient,suppression.search_address,message.list_subjects" {
		t.Fatalf("audit rows: %s", got)
	}
	var all string
	if err := e.st.Pool().QueryRow(ctx, `SELECT string_agg(actor || ' ' || target || ' ' || coalesce(after::text, ''), ' | ' ORDER BY id) FROM audit_log`).Scan(&all); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(all, "ayse") || strings.Count(all, `"recipient": true`) != 2 || !strings.Contains(all, `"address": true`) ||
		!strings.HasPrefix(all, "view@example.org") {
		t.Fatalf("audit content: %s", all)
	}
	// Both kinds count against one limit per user; another user has its own.
	for i := 2; i < limitSearches; i++ { // the viewer has made two
		if w := e.do(viewS, "POST", "/admin/api/suppressions/search", map[string]any{"address": fmt.Sprintf("a%d@example.net", i)}); w.Code != 200 {
			t.Fatalf("search %d: %d", i, w.Code)
		}
	}
	if w := e.do(viewS, "POST", "/admin/api/messages/search", map[string]any{"recipient": "b@example.net"}); w.Code != 429 || errCode(t, w) != "rate_limited" {
		t.Fatalf("over the limit: %d %s", w.Code, w.Body)
	}
	if w := e.do(viewS, "POST", "/admin/api/messages/search", map[string]any{}); w.Code != 200 {
		t.Fatalf("a list without an address over the limit: %d", w.Code)
	}
	if w := e.do(adminS, "POST", "/admin/api/suppressions/search", map[string]any{"address": "b@example.net"}); w.Code != 200 {
		t.Fatalf("another user: %d", w.Code)
	}
}

// The MAIL FROM setting: validated, applied to the SES identity at once (even a manual domain's existing one, as an
// explicit change), audited, and the DNS card follows it; a failed SES call changes nothing.
func TestDomainMailFromSetting(t *testing.T) {
	e := newEnv(t)
	adminS := e.login("root@example.org")
	put := func(body any) *httptest.ResponseRecorder {
		return e.do(adminS, "PUT", "/admin/api/domains/acme.example/mail-from", body)
	}
	if w := put(map[string]any{"enabled": true, "label": "bounce"}); w.Code != 409 || errCode(t, w) != "automation_off" {
		t.Fatalf("automation off: %d %s", w.Code, w.Body)
	}
	ses := &fakeSES{created: 1, mailFrom: "send.acme.example"} // an identity that existed before
	e.srv.Domains = &domains.Provisioner{SES: ses, Store: e.st, Log: discard(), Resolver: nxResolver{}}
	if w := e.do(adminS, "POST", "/admin/api/domains/acme.example/dns/check", map[string]any{}); w.Code != 200 || ses.puts != 0 {
		t.Fatalf("check: %d puts %d", w.Code, ses.puts)
	}
	for _, bad := range []map[string]any{{"enabled": true, "label": ""}, {"enabled": true, "label": "a.b"}, {"enabled": true, "label": "-x"},
		{"enabled": true, "label": "_dmarc"}, {"enabled": true, "label": strings.Repeat("a", 64)}} {
		if w := put(bad); w.Code != 400 || errCode(t, w) != "invalid_mail_from_label" {
			t.Errorf("%v: %d %s", bad, w.Code, w.Body)
		}
	}
	if w := put(map[string]any{"label": "x"}); w.Code != 400 {
		t.Errorf("without enabled: %d", w.Code)
	}
	if w := e.do(adminS, "PUT", "/admin/api/domains/nope.example/mail-from", map[string]any{"enabled": false}); w.Code != 404 {
		t.Errorf("unknown domain: %d", w.Code)
	}
	if ses.puts != 0 {
		t.Fatalf("a refused request reached SES: %d", ses.puts)
	}

	audits := len(e.auditActions())
	var res struct {
		Domain domainView `json:"domain"`
	}
	w := put(map[string]any{"enabled": true, "label": " Bounce "})
	decodeBody(t, w, &res)
	if w.Code != 200 || ses.puts != 1 || ses.mailFrom != "bounce.acme.example" || res.Domain.MailFromLabel != "bounce" ||
		res.Domain.MailFrom != "bounce.acme.example" {
		t.Fatalf("set: %d %s; puts %d, ses %q", w.Code, w.Body, ses.puts, ses.mailFrom)
	}
	if got := e.auditActions(); len(got) != audits+1 || got[len(got)-1] != "domain.mail_from" {
		t.Fatalf("audit rows = %v", got)
	}
	var dns struct {
		Records []domains.RecordStatus `json:"records"`
	}
	decodeBody(t, e.do(adminS, "GET", "/admin/api/domains/acme.example/dns", nil), &dns)
	if dns.Records[0].Name != "bounce.acme.example" || dns.Records[1].Name != "bounce.acme.example" {
		t.Fatalf("dns card records: %+v", dns.Records)
	}

	// Off: no MX / SPF on the card.
	decodeBody(t, put(map[string]any{"enabled": false, "label": "ignored"}), &res)
	if !ses.off || res.Domain.MailFromLabel != "" || res.Domain.MailFrom != "" {
		t.Fatalf("off: %+v; ses off %v", res.Domain, ses.off)
	}
	decodeBody(t, e.do(adminS, "GET", "/admin/api/domains/acme.example/dns", nil), &dns)
	for _, r := range dns.Records {
		if r.Type == "MX" || (r.Type == "TXT" && !strings.HasPrefix(r.Name, "_dmarc.")) {
			t.Fatalf("off: the card still asks for %+v", r)
		}
	}

	// SES refuses: the setting stays, the failure is audited.
	ses.putErr = errors.New("BadRequestException")
	if w := put(map[string]any{"enabled": true, "label": "rp"}); w.Code != 502 || errCode(t, w) != "mail_from_failed" {
		t.Fatalf("ses failure: %d %s", w.Code, w.Body)
	}
	if d, _ := e.st.DomainByName(context.Background(), "acme.example"); d.MailFromLabel != "" {
		t.Fatalf("label changed although SES refused: %q", d.MailFromLabel)
	}
	if got := e.auditActions(); got[len(got)-1] != "domain.mail_from_failed" {
		t.Fatalf("audit rows = %v", got)
	}
}

// mapResolver is public DNS with a few MX and TXT records (everything else does not exist).
type mapResolver struct{ mx, txt map[string][]string }

func (mapResolver) LookupCNAME(_ context.Context, h string) (string, error) { return "", nx(h) }
func (m mapResolver) LookupMX(_ context.Context, n string) ([]*net.MX, error) {
	var out []*net.MX
	for _, h := range m.mx[n] {
		out = append(out, &net.MX{Host: h + ".", Pref: 10})
	}
	if len(out) == 0 {
		return nil, nx(n)
	}
	return out, nil
}
func (m mapResolver) LookupTXT(_ context.Context, n string) ([]string, error) {
	if v, ok := m.txt[n]; ok {
		return v, nil
	}
	return nil, nx(n)
}

// zoneDNS is a Cloudflare zone acme.example with a few records.
type zoneDNS struct{ records []cloudflare.Record }

func (zoneDNS) ZoneID(_ context.Context, name string) (string, string, error) {
	if name == "acme.example" || strings.HasSuffix(name, ".acme.example") {
		return "z1", "acme.example", nil
	}
	return "", "", fmt.Errorf("cloudflare: no zone for %s in this account", name)
}
func (z *zoneDNS) Find(_ context.Context, _, typ, name string) ([]cloudflare.Record, error) {
	var out []cloudflare.Record
	for _, r := range z.records {
		if r.Type == typ && r.Name == name {
			out = append(out, r)
		}
	}
	return out, nil
}
func (z *zoneDNS) Create(_ context.Context, _, _ string, r cloudflare.Record) (string, error) {
	z.records = append(z.records, r)
	return "id", nil
}

// A MAIL FROM name that already has another MX (it receives mail) or another SPF record is refused before SES is
// touched, with mail_from_name_in_use naming the record: on Cloudflare (the zone is read) and in manual mode (public
// DNS).
func TestMailFromNameInUse(t *testing.T) {
	e := newEnv(t)
	adminS := e.login("root@example.org")
	put := func(label string) *httptest.ResponseRecorder {
		return e.do(adminS, "PUT", "/admin/api/domains/acme.example/mail-from", map[string]any{"enabled": true, "label": label})
	}
	ses := &fakeSES{created: 1}
	mx := 10
	zone := &zoneDNS{records: []cloudflare.Record{
		{Type: "MX", Name: "mail.acme.example", Content: "aspmx.l.google.com", Priority: &mx},
		{Type: "TXT", Name: "rp.acme.example", Content: "v=spf1 include:_spf.google.com ~all"},
	}}
	public := mapResolver{mx: map[string][]string{"mail.acme.example": {"inbound.example.net"}},
		txt: map[string][]string{"rp.acme.example": {"v=spf1 -all"}}}
	for _, c := range []struct {
		mode   string
		dns    domains.DNS
		mx, sp string
	}{
		{"cloudflare", zone, "MX aspmx.l.google.com", `TXT "v=spf1 include:_spf.google.com ~all"`},
		{"manual", nil, "MX inbound.example.net", `TXT "v=spf1 -all"`},
	} {
		e.srv.Domains = &domains.Provisioner{SES: ses, DNS: c.dns, Store: e.st, Log: discard(), Resolver: public}
		for label, want := range map[string]string{"mail": c.mx, "rp": c.sp} {
			w := put(label)
			var body struct {
				Error struct{ Code, Message string } `json:"error"`
			}
			_ = json.Unmarshal(w.Body.Bytes(), &body)
			if w.Code != 409 || body.Error.Code != "mail_from_name_in_use" || !strings.Contains(body.Error.Message, want) {
				t.Errorf("%s, %s: %d %s", c.mode, label, w.Code, w.Body)
			}
		}
		if ses.puts != 0 {
			t.Fatalf("%s: a refused change reached SES", c.mode)
		}
	}
	if w := put("bounce"); w.Code != 200 || ses.puts != 1 {
		t.Fatalf("a free name: %d %s", w.Code, w.Body)
	}
	// Turning it off needs no lookup.
	if w := e.do(adminS, "PUT", "/admin/api/domains/acme.example/mail-from", map[string]any{"enabled": false}); w.Code != 200 {
		t.Fatalf("off: %d %s", w.Code, w.Body)
	}
}

// A failed MAIL FROM setup (SES gave up after 72 hours) can be started again by an admin: the identity's MAIL FROM is
// set once more, audited; nothing to retry otherwise.
func TestMailFromRetry(t *testing.T) {
	e := newEnv(t)
	adminS := e.login("root@example.org")
	retry := func() *httptest.ResponseRecorder {
		return e.do(adminS, "POST", "/admin/api/domains/acme.example/mail-from/retry", map[string]any{})
	}
	if w := retry(); w.Code != 409 || errCode(t, w) != "automation_off" {
		t.Fatalf("automation off: %d %s", w.Code, w.Body)
	}
	ses := &fakeSES{created: 1}
	e.srv.Domains = &domains.Provisioner{SES: ses, Store: e.st, Log: discard(), Resolver: nxResolver{}}
	if w := retry(); w.Code != 409 || errCode(t, w) != "mail_from_not_failed" || ses.puts != 0 {
		t.Fatalf("not failed: %d %s, puts %d", w.Code, w.Body, ses.puts)
	}
	if w := e.do(e.login("view@example.org"), "POST", "/admin/api/domains/acme.example/mail-from/retry", map[string]any{}); w.Code != 403 {
		t.Fatalf("viewer: %d", w.Code)
	}
	setFailed := func() {
		if _, err := e.st.Pool().Exec(context.Background(), `UPDATE domains SET mail_from_status = 'failed' WHERE domain = 'acme.example'`); err != nil {
			t.Fatal(err)
		}
	}
	setFailed()
	audits := len(e.auditActions())
	if w := retry(); w.Code != 200 || ses.puts != 1 || ses.mailFrom != "send.acme.example" {
		t.Fatalf("retry: %d %s, puts %d, mail from %q", w.Code, w.Body, ses.puts, ses.mailFrom)
	}
	if got := e.auditActions(); len(got) != audits+1 || got[len(got)-1] != "domain.mail_from_retry" {
		t.Fatalf("audit rows = %v", got)
	}
	setFailed()
	ses.putErr = errors.New("BadRequestException")
	if w := retry(); w.Code != 502 || errCode(t, w) != "mail_from_failed" {
		t.Fatalf("ses failure: %d %s", w.Code, w.Body)
	}
	if got := e.auditActions(); got[len(got)-1] != "domain.mail_from_retry_failed" {
		t.Fatalf("audit rows = %v", got)
	}
	if d, _ := e.st.DomainByName(context.Background(), "acme.example"); d.MailFromStatus != store.MailFromFailed {
		t.Fatalf("state after a refused retry: %q", d.MailFromStatus)
	}
}

// Sender rules in the panel: prefix rules, the rule forms refused, and the conflicts with reserved addresses of other
// applications (an exact rule or a reservation is refused, a domain or prefix rule is listed as an overlap).
func TestSenderRulesAndReservedConflicts(t *testing.T) {
	e := newEnv(t)
	adminS := e.login("root@example.org")
	if w := e.do(adminS, "POST", "/admin/api/apps", map[string]any{"slug": "beta", "name": "Beta"}); w.Code != 201 {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	if w := e.do(adminS, "POST", "/admin/api/apps/acme/reserved", map[string]any{"address": "noreply-login@acme.example"}); w.Code != 200 {
		t.Fatalf("reserve: %d %s", w.Code, w.Body)
	}
	var res struct {
		App appView `json:"app"`
	}
	w := e.do(adminS, "POST", "/admin/api/apps/beta/rules", map[string]any{"rule": " NoReply-*@Acme.example "})
	decodeBody(t, w, &res)
	if w.Code != 200 || len(res.App.SenderRules) != 1 || res.App.SenderRules[0] != "noreply-*@acme.example" {
		t.Fatalf("prefix rule: %d %s", w.Code, w.Body)
	}
	if len(res.App.Overlaps) != 1 || res.App.Overlaps[0].Address != "noreply-login@acme.example" || res.App.Overlaps[0].Owner != "acme" {
		t.Fatalf("overlaps = %+v", res.App.Overlaps)
	}
	for _, bad := range []string{"no*reply@acme.example", "*x@acme.example", "-*@acme.example", "x*@acme", "acme.example"} {
		if w := e.do(adminS, "POST", "/admin/api/apps/beta/rules", map[string]any{"rule": bad}); w.Code != 400 || errCode(t, w) != "invalid_rule" {
			t.Errorf("rule %q: %d %s", bad, w.Code, w.Body)
		}
	}
	if w := e.do(adminS, "POST", "/admin/api/apps/beta/rules", map[string]any{"rule": "noreply-login@acme.example"}); w.Code != 409 ||
		errCode(t, w) != "sender_reserved" {
		t.Fatalf("exact rule on another application's reserved address: %d %s", w.Code, w.Body)
	}
	if w := e.do(adminS, "POST", "/admin/api/apps/beta/reserved", map[string]any{"address": "noreply-login@acme.example"}); w.Code != 409 ||
		errCode(t, w) != "reserved_by_other" {
		t.Fatalf("reserving another application's address: %d %s", w.Code, w.Body)
	}
	// Reserving it again for its owner is fine; the owner's view lists the other application's overlapping rule.
	w = e.do(adminS, "POST", "/admin/api/apps/acme/reserved", map[string]any{"address": "noreply-login@acme.example"})
	decodeBody(t, w, &res)
	if w.Code != 200 || len(res.App.Overlaps) != 1 || res.App.Overlaps[0].App != "beta" {
		t.Fatalf("owner view: %d %s", w.Code, w.Body)
	}
	// The prefix rule can be removed by its own text.
	if w := e.do(adminS, "DELETE", "/admin/api/apps/beta/rules/noreply-*@acme.example", nil); w.Code != 200 {
		t.Fatalf("remove: %d %s", w.Code, w.Body)
	}
}

// The default From in the panel: it must be an address the application's rules allow, the name one short line; a
// change is audited with the rest of the application.
func TestDefaultFromSetting(t *testing.T) {
	e := newEnv(t)
	adminS := e.login("root@example.org")
	patch := func(body map[string]any) *httptest.ResponseRecorder {
		return e.do(adminS, "PATCH", "/admin/api/apps/acme", body)
	}
	cases := []struct {
		body map[string]any
		code string
	}{
		{map[string]any{"default_from": "Acme <hello@acme.example>"}, "invalid_default_from"},
		{map[string]any{"default_from": "hello@globex.example"}, "default_from_not_allowed"},
		{map[string]any{"default_from_name": "two\nlines"}, "invalid_default_from_name"},
		{map[string]any{"default_from_name": strings.Repeat("ş", 101)}, "invalid_default_from_name"},
	}
	for _, c := range cases {
		if w := patch(c.body); w.Code != 400 || errCode(t, w) != c.code {
			t.Errorf("%v: %d %s", c.body, w.Code, w.Body)
		}
	}
	// Reserved for another application.
	if w := e.do(adminS, "POST", "/admin/api/apps", map[string]any{"slug": "beta", "name": "Beta"}); w.Code != 201 {
		t.Fatal(w.Body)
	}
	if w := e.do(adminS, "POST", "/admin/api/apps/beta/reserved", map[string]any{"address": "noreply@acme.example"}); w.Code != 200 {
		t.Fatal(w.Body)
	}
	if w := patch(map[string]any{"default_from": "noreply@acme.example"}); w.Code != 400 || errCode(t, w) != "default_from_not_allowed" ||
		!strings.Contains(w.Body.String(), "reserved") {
		t.Fatalf("reserved default: %d %s", w.Code, w.Body)
	}
	// A new application has no rules yet, so it cannot start with a default From.
	if w := e.do(adminS, "POST", "/admin/api/apps", map[string]any{"slug": "gamma", "default_from": "a@acme.example"}); w.Code != 400 {
		t.Fatalf("create with a default From: %d %s", w.Code, w.Body)
	}
	before := len(e.auditActions())
	var res struct {
		App appView `json:"app"`
	}
	w := patch(map[string]any{"default_from": " Hello@Acme.example ", "default_from_name": " Acme Destek "})
	decodeBody(t, w, &res)
	if w.Code != 200 || res.App.DefaultFrom != "hello@acme.example" || res.App.DefaultFromName != "Acme Destek" {
		t.Fatalf("set: %d %s", w.Code, w.Body)
	}
	if got := e.auditActions(); len(got) != before+1 || got[len(got)-1] != "app.update" {
		t.Fatalf("audit = %v", got)
	}
	// Removing the rule later does not block other edits; clearing the default works.
	if w := e.do(adminS, "DELETE", "/admin/api/apps/acme/rules/*@acme.example", nil); w.Code != 200 {
		t.Fatal(w.Body)
	}
	if res.App.DefaultFromIssue != "" {
		t.Fatalf("flagged while allowed: %q", res.App.DefaultFromIssue)
	}
	w = patch(map[string]any{"weight": 2})
	decodeBody(t, w, &res)
	if w.Code != 200 {
		t.Fatalf("edit after the rule went: %d %s", w.Code, w.Body)
	}
	// The panel is told the default is no longer allowed.
	if res.App.DefaultFromIssue != "sender_not_allowed" {
		t.Fatalf("not flagged after the rule went: %+v", res.App)
	}
	decodeBody(t, patch(map[string]any{"default_from": "", "default_from_name": ""}), &res)
	if res.App.DefaultFrom != "" || res.App.DefaultFromName != "" || res.App.DefaultFromIssue != "" {
		t.Fatalf("cleared = %+v", res.App)
	}
}

// The Reply-To policy in the panel: new applications start on sender_domains, the modes and the domain list are
// validated, and a change is audited.
func TestReplyToSetting(t *testing.T) {
	e := newEnv(t)
	adminS := e.login("root@example.org")
	var res struct {
		App appView `json:"app"`
	}
	w := e.do(adminS, "POST", "/admin/api/apps", map[string]any{"slug": "beta", "name": "Beta"})
	decodeBody(t, w, &res)
	if w.Code != 201 || res.App.ReplyToMode != "sender_domains" || len(res.App.ReplyToDomains) != 0 {
		t.Fatalf("new application: %d %s", w.Code, w.Body)
	}
	w = e.do(adminS, "POST", "/admin/api/apps", map[string]any{"slug": "gamma", "reply_to_mode": "none"})
	decodeBody(t, w, &res)
	if w.Code != 201 || res.App.ReplyToMode != "none" {
		t.Fatalf("created with a mode: %d %s", w.Code, w.Body)
	}
	patch := func(body map[string]any) *httptest.ResponseRecorder {
		return e.do(adminS, "PATCH", "/admin/api/apps/beta", body)
	}
	for _, c := range []struct {
		body map[string]any
		code string
	}{
		{map[string]any{"reply_to_mode": "everything"}, "invalid_reply_to_mode"},
		{map[string]any{"reply_to_mode": "domains"}, "invalid_reply_to_domains"},
		{map[string]any{"reply_to_mode": "domains", "reply_to_domains": []string{"not a domain"}}, "invalid_reply_to_domains"},
		{map[string]any{"reply_to_mode": "domains", "reply_to_domains": []string{"localhost"}}, "invalid_reply_to_domains"},
	} {
		if w := patch(c.body); w.Code != 400 || errCode(t, w) != c.code {
			t.Errorf("%v: %d %s", c.body, w.Code, w.Body)
		}
	}
	before := len(e.auditActions())
	w = patch(map[string]any{"reply_to_mode": "domains", "reply_to_domains": []string{" Help.Example ", "help.example", "desk.example"}})
	decodeBody(t, w, &res)
	if w.Code != 200 || res.App.ReplyToMode != "domains" || strings.Join(res.App.ReplyToDomains, ",") != "help.example,desk.example" {
		t.Fatalf("domains: %d %s", w.Code, w.Body)
	}
	if got := e.auditActions(); len(got) != before+1 || got[len(got)-1] != "app.update" {
		t.Fatalf("audit = %v", got)
	}
	// Another edit keeps the policy; another mode empties the list.
	decodeBody(t, patch(map[string]any{"weight": 4}), &res)
	if res.App.ReplyToMode != "domains" || len(res.App.ReplyToDomains) != 2 {
		t.Fatalf("kept = %+v", res.App)
	}
	decodeBody(t, patch(map[string]any{"reply_to_mode": "any"}), &res)
	if res.App.ReplyToMode != "any" || len(res.App.ReplyToDomains) != 0 {
		t.Fatalf("any = %+v", res.App)
	}
}

// An admin limits the priorities of a sender rule: the application view lists them per rule, a change is audited
// with the rule's priorities before and after, and an empty or unknown priority is refused.
func TestRulePrioritiesSetting(t *testing.T) {
	e := newEnv(t)
	s := e.login("root@example.org")
	var got struct {
		App struct {
			RulePriorities map[string][]int `json:"rule_priorities"`
		} `json:"app"`
	}
	decodeBody(t, e.do(s, "GET", "/admin/api/apps/acme", nil), &got)
	if p := got.App.RulePriorities["*@acme.example"]; fmt.Sprint(p) != "[1 2 3]" {
		t.Fatalf("a new rule allows %v, want every priority", p)
	}
	w := e.do(s, "PATCH", "/admin/api/apps/acme/rules/*@acme.example", map[string]any{"priorities": []int{3, 2, 3}})
	if w.Code != 200 {
		t.Fatalf("set: %d %s", w.Code, w.Body)
	}
	decodeBody(t, w, &got)
	if p := got.App.RulePriorities["*@acme.example"]; fmt.Sprint(p) != "[2 3]" {
		t.Fatalf("priorities = %v, want [2 3]", p)
	}
	var before, after string
	if err := e.st.Pool().QueryRow(context.Background(), `SELECT before::text, after::text FROM audit_log
		WHERE action = 'app.rule_priorities' AND target = 'acme'`).Scan(&before, &after); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(before, "[1, 2, 3]") || !strings.Contains(after, "[2, 3]") || !strings.Contains(after, "*@acme.example") {
		t.Fatalf("audit before %s after %s", before, after)
	}
	for _, body := range []any{map[string]any{"priorities": []int{}}, map[string]any{"priorities": []int{4}}, map[string]any{}} {
		if w := e.do(s, "PATCH", "/admin/api/apps/acme/rules/*@acme.example", body); w.Code != 400 || errCode(t, w) != "invalid_priorities" {
			t.Errorf("%v: %d %s", body, w.Code, w.Body)
		}
	}
	if w := e.do(s, "PATCH", "/admin/api/apps/acme/rules/*@else.example", map[string]any{"priorities": []int{1}}); w.Code != 404 {
		t.Errorf("unknown rule: %d %s", w.Code, w.Body)
	}
	pol, err := e.st.SenderPolicy(context.Background(), "acme")
	if err != nil {
		t.Fatal(err)
	}
	if err := pol.CheckPriority("x@acme.example", 1); err == nil {
		t.Fatal("the store's sender policy does not carry the rule's priorities")
	}
}

// A stopped application carries the rates the gate saw at the stop, in the application view and the reputation list.
func TestReputationSnapshotShown(t *testing.T) {
	e := newEnv(t)
	s := e.login("view@example.org")
	if _, err := e.st.Pool().Exec(context.Background(), `UPDATE apps SET reputation_paused = true, reputation_reason = 'bounce_rate',
		reputation_paused_at = now(), reputation_snapshot = '{"sent": 820, "bounced": 50, "complained": 0, "bounce_rate": 0.061,
		"complaint_rate": 0, "window_hours": 24, "min_sent": 100, "bounce_stop": 0.04, "complaint_stop": 0.0008}' WHERE slug = 'acme'`); err != nil {
		t.Fatal(err)
	}
	var app struct {
		App struct {
			Snapshot *store.ReputationSnapshot `json:"reputation_snapshot"`
		} `json:"app"`
	}
	decodeBody(t, e.do(s, "GET", "/admin/api/apps/acme", nil), &app)
	if app.App.Snapshot == nil || app.App.Snapshot.Sent != 820 || app.App.Snapshot.BounceRate != 0.061 {
		t.Fatalf("app snapshot = %+v", app.App.Snapshot)
	}
	var rep struct {
		Apps []struct {
			App      string                    `json:"app"`
			Sent     int                       `json:"sent"`
			Snapshot *store.ReputationSnapshot `json:"snapshot"`
		} `json:"apps"`
	}
	decodeBody(t, e.do(s, "GET", "/admin/api/reputation", nil), &rep)
	if len(rep.Apps) != 1 || rep.Apps[0].Snapshot == nil || rep.Apps[0].Snapshot.Bounced != 50 || rep.Apps[0].Sent != 0 {
		t.Fatalf("reputation = %+v", rep.Apps)
	}
}

// A domain's purpose is set by an admin (audited) and cleared with ""; its rates are the gate's sample of its mail.
func TestDomainPurposeAndRates(t *testing.T) {
	e := newEnv(t)
	s := e.login("root@example.org")
	w := e.do(s, "PUT", "/admin/api/domains/acme.example/purpose", map[string]any{"purpose": "marketing"})
	if w.Code != 200 {
		t.Fatalf("set purpose: %d %s", w.Code, w.Body)
	}
	var got struct {
		Domain struct{ Purpose string } `json:"domain"`
	}
	decodeBody(t, w, &got)
	if got.Domain.Purpose != "marketing" {
		t.Fatalf("purpose = %q", got.Domain.Purpose)
	}
	for _, body := range []any{map[string]any{"purpose": "newsletters"}, map[string]any{}} {
		if w := e.do(s, "PUT", "/admin/api/domains/acme.example/purpose", body); w.Code != 400 || errCode(t, w) != "invalid_purpose" {
			t.Errorf("%v: %d %s", body, w.Code, w.Body)
		}
	}
	if w := e.do(s, "PUT", "/admin/api/domains/none.example/purpose", map[string]any{"purpose": "mixed"}); w.Code != 404 {
		t.Errorf("unknown domain: %d", w.Code)
	}
	if w := e.do(s, "PUT", "/admin/api/domains/acme.example/purpose", map[string]any{"purpose": ""}); w.Code != 200 {
		t.Fatalf("clear purpose: %d %s", w.Code, w.Body)
	}
	if n := strings.Count(strings.Join(e.auditActions(), " "), "domain.purpose"); n != 2 {
		t.Fatalf("domain.purpose audit rows = %d", n)
	}
	var rates struct {
		WindowHours int     `json:"window_hours"`
		Sent        int     `json:"sent"`
		BounceRate  float64 `json:"bounce_rate"`
		Thresholds  struct {
			BounceStop float64 `json:"bounce_stop"`
		} `json:"thresholds"`
	}
	w = e.do(e.login("view@example.org"), "GET", "/admin/api/domains/acme.example/rates", nil)
	if w.Code != 200 {
		t.Fatalf("rates: %d %s", w.Code, w.Body)
	}
	decodeBody(t, w, &rates)
	if rates.WindowHours != 24 || rates.Sent != 0 || rates.Thresholds.BounceStop == 0 {
		t.Fatalf("rates = %+v", rates)
	}
}
