// Package admin is the admin UI's backend: a JSON API under /admin/api (cookie sessions, CSRF header on every
// change, roles admin and viewer), the OpenID Connect endpoints under /admin/auth/oidc, and the single-page
// application under /admin/. Every change is written to the audit log in the same transaction; viewing message
// content is admin only and audited too.
//
// The session, CSRF, sign-in rate limit and OIDC handling are adapted from OpenConsentry's panel (same owner,
// AGPL-3.0-only), without its workspace layer.
package admin

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/kodbrew/openoutbox/internal/admin/ui"
	"github.com/kodbrew/openoutbox/internal/auth"
	"github.com/kodbrew/openoutbox/internal/domains"
	"github.com/kodbrew/openoutbox/internal/env"
	"github.com/kodbrew/openoutbox/internal/obs"
	"github.com/kodbrew/openoutbox/internal/policy"
	"github.com/kodbrew/openoutbox/internal/retention"
	"github.com/kodbrew/openoutbox/internal/sendctl"
	"github.com/kodbrew/openoutbox/internal/store"
)

// Config is the admin UI's configuration (OPENOUTBOX_ADMIN_*, OPENOUTBOX_OIDC_*).
//
// The panel needs no configured origin: it serves whatever host and scheme the browser used (by IP, or a domain
// behind a reverse proxy), and binds each session to that origin.
type Config struct {
	Listen string // the panel's own listener (OPENOUTBOX_ADMIN_LISTEN, default :8081)
	// PublicURL is the origin the browser uses, e.g. https://outbox.example.com (OPENOUTBOX_ADMIN_PUBLIC_URL). Optional:
	// required only with single sign-on (the exact redirect URI); when set, password links are printed in full.
	PublicURL  string
	SessionTTL time.Duration // idle timeout (default 12h); a session ends 30 days after sign-in at the latest
	LocalAuth  bool          // password sign-in (default on)
	// TrustedProxies are the reverse proxies whose X-Forwarded-For / -Host / -Proto are believed
	// (OPENOUTBOX_ADMIN_TRUSTED_PROXIES).
	TrustedProxies []netip.Prefix

	OIDC             auth.OIDCConfig // enabled when Issuer is set
	OIDCAdminGroup   string          // members are admins, everyone else a viewer (authoritative when set)
	OIDCAutoCreate   bool            // create unknown users (as viewers) at their first sign-in
	OIDCLinkExisting bool            // let a verified email take over an account that already signed in with a password
	OIDCButtonLabel  string
}

// DefaultListen is the panel's listener when OPENOUTBOX_ADMIN_LISTEN is unset.
const DefaultListen = ":8081"

// ConfigFromEnv reads the configuration. The panel is always on, on its own listener.
func ConfigFromEnv() (c Config, err error) {
	var errs []error
	if raw := strings.TrimRight(env.Get("ADMIN_PUBLIC_URL"), "/"); raw != "" {
		u, perr := url.Parse(raw)
		if perr != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Path != "" || u.RawQuery != "" {
			errs = append(errs, fmt.Errorf("%s must be an origin like https://outbox.example.com", env.Name("ADMIN_PUBLIC_URL")))
		} else {
			c.PublicURL = u.Scheme + "://" + strings.ToLower(u.Host)
		}
	}
	c.Listen = env.Get("ADMIN_LISTEN")
	if c.Listen == "" {
		c.Listen = DefaultListen
	}
	var e error
	c.SessionTTL = 12 * time.Hour
	if v := env.Get("ADMIN_SESSION_TTL"); v != "" {
		d, e := time.ParseDuration(v)
		if e != nil || d < 5*time.Minute || d > store.SessionMaxAge {
			errs = append(errs, fmt.Errorf("%s must be a duration from 5m to 720h", env.Name("ADMIN_SESSION_TTL")))
		}
		c.SessionTTL = d
	}
	if c.LocalAuth, e = env.Bool("ADMIN_AUTH_LOCAL", true); e != nil {
		errs = append(errs, e)
	}
	for _, p := range strings.FieldsFunc(env.Get("ADMIN_TRUSTED_PROXIES"), func(r rune) bool { return r == ',' || r == ' ' }) {
		pfx, e := netip.ParsePrefix(p)
		if e != nil {
			a, e2 := netip.ParseAddr(p)
			if e2 != nil {
				errs = append(errs, fmt.Errorf("%s: %q is not an address or CIDR", env.Name("ADMIN_TRUSTED_PROXIES"), p))
				continue
			}
			pfx = netip.PrefixFrom(a, a.BitLen())
		}
		c.TrustedProxies = append(c.TrustedProxies, pfx)
	}
	c.OIDC.Issuer = env.Get("OIDC_ISSUER")
	c.OIDC.ClientID = env.Get("OIDC_CLIENT_ID")
	if c.OIDC.ClientSecret, e = env.String("OIDC_CLIENT_SECRET", ""); e != nil {
		errs = append(errs, e)
	}
	c.OIDC.Scopes = strings.Fields(strings.ReplaceAll(env.Get("OIDC_SCOPES"), ",", " "))
	c.OIDC.GroupsClaim = env.Get("OIDC_GROUPS_CLAIM")
	if c.OIDC.GroupsClaim == "" {
		c.OIDC.GroupsClaim = "groups"
	}
	c.OIDC.RedirectURL = c.PublicURL + oidcPrefix + "/callback"
	c.OIDC.FlowPath = oidcPrefix
	c.OIDC.SecureCookie = strings.HasPrefix(c.PublicURL, "https://")
	c.OIDCAdminGroup = env.Get("OIDC_ADMIN_GROUP")
	if c.OIDCAutoCreate, e = env.Bool("OIDC_AUTO_CREATE", false); e != nil {
		errs = append(errs, e)
	}
	if c.OIDCLinkExisting, e = env.Bool("OIDC_LINK_EXISTING", false); e != nil {
		errs = append(errs, e)
	}
	c.OIDCButtonLabel = env.Get("OIDC_BUTTON_LABEL")
	if c.OIDCButtonLabel == "" {
		c.OIDCButtonLabel = "Single sign-on"
	}
	if c.OIDC.Issuer != "" && (c.OIDC.ClientID == "" || c.OIDC.ClientSecret == "") {
		errs = append(errs, fmt.Errorf("%s and %s (or _FILE) are required with %s", env.Name("OIDC_CLIENT_ID"),
			env.Name("OIDC_CLIENT_SECRET"), env.Name("OIDC_ISSUER")))
	}
	if c.OIDC.Issuer != "" && c.PublicURL == "" {
		errs = append(errs, fmt.Errorf("%s is required with %s: the identity provider needs the exact redirect URL "+
			"<%s>%s/callback", env.Name("ADMIN_PUBLIC_URL"), env.Name("OIDC_ISSUER"), env.Name("ADMIN_PUBLIC_URL"), oidcPrefix))
	}
	if !c.LocalAuth && c.OIDC.Issuer == "" {
		errs = append(errs, fmt.Errorf("enable %s or set %s", env.Name("ADMIN_AUTH_LOCAL"), env.Name("OIDC_ISSUER")))
	}
	return c, errors.Join(errs...)
}

const (
	apiPrefix  = "/admin/api"
	oidcPrefix = "/admin/auth/oidc"
	maxBody    = 64 << 10
)

// Server is the admin backend.
type Server struct {
	Store *store.Store
	Log   *slog.Logger
	Cfg   Config
	OIDC  *auth.OIDC // nil: single sign-on off

	Control    *sendctl.Shared        // sending state, quota and pause / resume
	Thresholds store.ReputationPolicy // the reputation gate's thresholds (feedback.Thresholds.Policy())
	Domains    *domains.Provisioner   // nil: the domain automation is off ("check now" is refused)
	Resolver   domains.Resolver       // public DNS for the record list (net.DefaultResolver when nil)
	Region     string                 // SES region (the MX record's value)
	Retention  retention.Config       // the environment's retention settings (the defaults the table overrides)
	TestSend   TestSender             // the send path of a test email (api.Server.SubmitWith); nil: test sends are off
	Now        func() time.Time       // tests
	// Started is when this process started: the first-run setup accepts the first admin for FirstRunWindow after it.
	// Zero: Routes sets it to now.
	Started       time.Time
	hasUsers      atomic.Bool // a user exists (cached once seen, for the life of the process)
	firstRunArmed atomic.Bool // the users table was empty at start (StartFirstRun): the first-run window applies
	limiter       *limiter
	searches      *rateLimit // searches by address, per user
}

func (s *Server) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// ---- routes ----

// Roles a route needs. public: no session (sign-in, the OIDC flow, the auth configuration).
const (
	public = ""
	viewer = store.RoleViewer
	admin  = store.RoleAdmin
)

type handler func(w http.ResponseWriter, r *http.Request) error

type route struct {
	method, path string
	role         string
	h            handler
}

// routes is the API: every route with the role it needs. The tests walk this table.
func (s *Server) routes() []route {
	a := apiPrefix
	return []route{
		{"GET", a + "/auth/config", public, s.authConfig},
		{"POST", a + "/session/login", public, s.login},
		{"POST", a + "/session/logout", public, s.logout},
		{"POST", a + "/session/setup/peek", public, s.peekSetup},
		{"POST", a + "/session/setup", public, s.completeSetup},
		{"GET", a + "/first-run", public, s.firstRunStatus},
		{"POST", a + "/first-run", public, s.createFirstAdmin},
		{"GET", oidcPrefix + "/start", public, s.oidcStart},
		{"GET", oidcPrefix + "/callback", public, s.oidcCallback},
		{"GET", a + "/session", viewer, s.me},

		{"GET", a + "/apps", viewer, s.listApps},
		{"POST", a + "/apps", admin, s.createApp},
		{"GET", a + "/apps/{slug}", viewer, s.getApp},
		{"PATCH", a + "/apps/{slug}", admin, s.updateApp},
		{"POST", a + "/apps/{slug}/rules", admin, s.addRule},
		{"PATCH", a + "/apps/{slug}/rules/{rule}", admin, s.setRulePriorities},
		{"DELETE", a + "/apps/{slug}/rules/{rule}", admin, s.removeRule},
		{"POST", a + "/apps/{slug}/reserved", admin, s.reserve},
		{"DELETE", a + "/apps/{slug}/reserved/{address}", admin, s.unreserve},
		{"POST", a + "/apps/{slug}/reputation/reset", admin, s.resetReputation},
		{"POST", a + "/apps/{slug}/test-send", admin, s.testSend},

		{"GET", a + "/domains", viewer, s.listDomains},
		{"PUT", a + "/domains/{domain}/status", admin, s.setDomainStatus},
		{"GET", a + "/domains/{domain}/dns", viewer, s.domainDNS},
		{"POST", a + "/domains/{domain}/dns/check", admin, s.checkDomain},
		{"PUT", a + "/domains/{domain}/mail-from", admin, s.setMailFrom},
		{"POST", a + "/domains/{domain}/mail-from/retry", admin, s.retryMailFrom},
		{"PUT", a + "/domains/{domain}/purpose", admin, s.setDomainPurpose},
		{"GET", a + "/domains/{domain}/rates", viewer, s.domainRates},

		{"GET", a + "/tokens", viewer, s.listTokens},
		{"POST", a + "/tokens", admin, s.createToken},
		{"POST", a + "/tokens/{id}/revoke", admin, s.revokeToken},

		{"GET", a + "/feedback/summary", viewer, s.feedbackSummary},
		{"GET", a + "/feedback/events", viewer, s.feedbackEvents},
		{"POST", a + "/suppressions/search", viewer, s.searchSuppressions},
		{"POST", a + "/suppressions/remove", admin, s.unsuppress},
		{"GET", a + "/reputation", viewer, s.reputation},

		{"POST", a + "/messages/search", viewer, s.searchMessages},
		{"GET", a + "/messages/{id}", viewer, s.getMessage},
		{"POST", a + "/messages/{id}/content", admin, s.messageContent},

		{"GET", a + "/stats/volume", viewer, s.volume},
		{"GET", a + "/sending", viewer, s.sending},
		{"POST", a + "/sending/pause", admin, s.pause},
		{"POST", a + "/sending/resume", admin, s.resume},
		{"PUT", a + "/sending/limits/{limit}", admin, s.setLimit},

		{"GET", a + "/settings", viewer, s.getSettings},
		{"PATCH", a + "/settings", admin, s.updateSettings},

		{"GET", a + "/users", admin, s.listUsers},
		{"POST", a + "/users", admin, s.inviteUser},
		{"PATCH", a + "/users/{id}", admin, s.updateUser},
		{"POST", a + "/users/{id}/password-link", admin, s.passwordLink},
		{"GET", a + "/audit", admin, s.listAudit},
	}
}

// readOnly are the POST routes that change nothing (searches take their filters in the body, so an address searched
// for stays out of URLs and access logs). An admin's message search writes one audit row, nothing else.
var readOnly = map[string]bool{apiPrefix + "/messages/search": true, apiPrefix + "/suppressions/search": true}

// Routes registers the admin UI on mux (the panel's own listener): the API, the OIDC endpoints and the single-page
// application.
func (s *Server) Routes(mux *http.ServeMux) {
	if s.Started.IsZero() {
		s.Started = s.now()
	}
	s.limiter = newLimiter(10 * time.Minute)
	s.searches = newRateLimit(10*time.Minute, limitSearches)
	for _, rt := range s.routes() {
		mux.Handle(rt.method+" "+rt.path, s.wrap(rt))
	}
	mux.Handle(apiPrefix+"/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.fail(w, r, errNotFound("route"))
	}))
	spa := http.StripPrefix("/admin", ui.Handler())
	mux.Handle("/admin/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		securityHeaders(w)
		spa.ServeHTTP(w, r)
	}))
	mux.Handle("/admin", http.RedirectHandler("/admin/", http.StatusMovedPermanently))
}

// securityHeaders: the panel is never framed, never sniffed, and loads nothing from elsewhere.
func securityHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "same-origin")
	h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
}

// ---- errors and JSON ----

type apiError struct {
	status  int
	code    string
	message string
}

func (e *apiError) Error() string { return e.code + ": " + e.message }

func newErr(status int, code, format string, a ...any) *apiError {
	return &apiError{status: status, code: code, message: fmt.Sprintf(format, a...)}
}

func errInvalid(format string, a ...any) *apiError {
	return newErr(http.StatusBadRequest, "invalid", format, a...)
}
func errNotFound(what string) *apiError {
	return newErr(http.StatusNotFound, "not_found", "%s not found", what)
}
func errForbidden(format string, a ...any) *apiError {
	return newErr(http.StatusForbidden, "forbidden", format, a...)
}
func errRateLimited() *apiError {
	return newErr(http.StatusTooManyRequests, "rate_limited", "too many attempts; try again in a few minutes")
}

func errTooManySearches() *apiError {
	return newErr(http.StatusTooManyRequests, "rate_limited", "too many searches by address; try again in a few minutes")
}

func errUnauthorized() *apiError {
	return newErr(http.StatusUnauthorized, "unauthenticated", "sign in required")
}

// toAPI maps store and policy errors to API errors; anything else is a 500.
func toAPI(err error) *apiError {
	var ae *apiError
	switch {
	case errors.As(err, &ae):
		return ae
	case errors.Is(err, store.ErrNotFound):
		return errNotFound("object")
	case errors.Is(err, policy.ErrInvalidAddress):
		return errInvalid("not a valid address or domain")
	case errors.Is(err, store.ErrInvalidEmail):
		return errInvalid("email is not valid")
	case errors.Is(err, sendctl.ErrLimitValue):
		return newErr(http.StatusBadRequest, "invalid_limit", "%s", err)
	case errors.Is(err, sendctl.ErrLimitsChanged):
		return newErr(http.StatusConflict, "concurrent_change", "%s; check the values and try again", err)
	case errors.Is(err, store.ErrUserExists):
		return newErr(http.StatusConflict, "email_taken", "a user with this email exists")
	case errors.Is(err, store.ErrInvalidLink):
		return newErr(http.StatusBadRequest, "invalid_link", "this link is invalid or has expired")
	case errors.Is(err, store.ErrAccountChanged):
		return newErr(http.StatusUnauthorized, "account_changed", "the account changed; sign in again")
	case store.IsCheckViolation(err):
		return errInvalid("a value is out of its allowed range")
	case store.IsUniqueViolation(err):
		return newErr(http.StatusConflict, "conflict", "it exists already")
	case store.IsDeadlock(err):
		return newErr(http.StatusConflict, "concurrent_change", "another change ran at the same time; try again")
	}
	return nil
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	ae := toAPI(err)
	if ae == nil {
		s.Log.ErrorContext(r.Context(), "admin request failed", obs.Err(err), slog.String("event", "admin.error"))
		ae = newErr(http.StatusInternalServerError, "internal", "internal error")
	}
	obs.SetErrorType(r.Context(), ae.code)
	writeJSON(w, ae.status, map[string]any{"error": map[string]string{"code": ae.code, "message": ae.message}})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func ok(w http.ResponseWriter, v any) error {
	writeJSON(w, http.StatusOK, v)
	return nil
}

// decode reads a JSON body. It must be sent as application/json: a cross-site form cannot do that without a CORS
// preflight, which this API never answers.
func decode(r *http.Request, v any) error {
	mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mt != "application/json" {
		return newErr(http.StatusUnsupportedMediaType, "unsupported_media_type", "send the body as application/json")
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return errInvalid("request body: %v", err)
	}
	return nil
}

// ---- sessions, CSRF, roles ----

type ctxKey int

const actorKey ctxKey = iota

// actor is the signed-in user of a request and what the route needs.
type actor struct {
	user    store.User
	session store.Session
	csrf    string
	need    string
}

func actorOf(r *http.Request) actor {
	a, _ := r.Context().Value(actorKey).(actor)
	return a
}

// fromTrustedProxy reports whether the request's peer is one of the trusted reverse proxies.
func (s *Server) fromTrustedProxy(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	a, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	for _, p := range s.Cfg.TrustedProxies {
		if p.Contains(a.Unmap()) {
			return true
		}
	}
	return false
}

// lastValue is the right-most value of a header that may repeat or list values: the one the trusted proxy in front
// set or appended. A client can put values before it, never after it.
func lastValue(vs []string) string {
	all := strings.Join(vs, ",")
	return strings.TrimSpace(all[strings.LastIndex(all, ",")+1:])
}

// requestOrigin is the origin the browser used: the request's own scheme (TLS or not) and Host, or, from a trusted
// proxy, the right-most value of its X-Forwarded-Proto and X-Forwarded-Host. A forwarded header from any other peer
// is ignored.
func (s *Server) requestOrigin(r *http.Request) string {
	scheme, host := "http", r.Host
	if r.TLS != nil {
		scheme = "https"
	}
	if s.fromTrustedProxy(r) {
		if p := strings.ToLower(lastValue(r.Header.Values("X-Forwarded-Proto"))); p == "http" || p == "https" {
			scheme = p
		}
		if h := lastValue(r.Header.Values("X-Forwarded-Host")); h != "" {
			host = h
		}
	}
	return scheme + "://" + strings.ToLower(host)
}

// secure: the browser reached the panel over https (directly or through a trusted proxy).
func (s *Server) secure(r *http.Request) bool {
	return strings.HasPrefix(s.requestOrigin(r), "https://")
}

// cookieName: on https the __Host- prefix (Secure, host-only, Path=/, enforced by the browser); on plain http (by IP)
// a host-only cookie without the prefix. Never a Domain attribute.
func (s *Server) cookieName(r *http.Request) string {
	if s.secure(r) {
		return "__Host-oob_admin"
	}
	return "oob_admin"
}

// sessionHash is what the sessions table keeps for a session cookie: its hash bound to the origin it was issued for.
// The same cookie sent to another origin (a DNS-rebinding page whose Origin and Host are both the attacker's name)
// finds no session.
func (s *Server) sessionHash(r *http.Request, token string) []byte {
	return auth.HashToken(s.requestOrigin(r) + "\n" + token)
}

// sessionCookie is the session cookie (an empty value and MaxAge -1 clear it). HttpOnly, host-only, SameSite=Strict:
// only the panel's own fetch calls need it, never a navigation from another site (the OIDC callback is a cross-site
// navigation, but it sets the cookie rather than reading it, and the SPA's next request is same-site).
func (s *Server) sessionCookie(r *http.Request, value string, maxAge int) *http.Cookie {
	return &http.Cookie{Name: s.cookieName(r), Value: value, Path: "/", HttpOnly: true, Secure: s.secure(r),
		SameSite: http.SameSiteStrictMode, MaxAge: maxAge}
}

// backgroundHeader marks a request the panel made by itself, not on a user's action.
const backgroundHeader = "X-OO-Background"

func (s *Server) loadSession(r *http.Request) (store.User, store.Session, error) {
	c, err := r.Cookie(s.cookieName(r))
	if err != nil || c.Value == "" {
		return store.User{}, store.Session{}, errUnauthorized()
	}
	// A request the panel makes by itself (a poll, marked X-OO-Background) is not activity: it does not slide the idle
	// expiry, so an open but unattended tab still signs out.
	slide := r.Header.Get(backgroundHeader) == ""
	sess, u, err := s.Store.SessionByHash(r.Context(), s.sessionHash(r, c.Value), s.Cfg.SessionTTL, slide)
	if errors.Is(err, store.ErrNotFound) {
		return u, sess, errUnauthorized()
	}
	return u, sess, err
}

// sameOrigin: a browser sends Origin on every cross-origin request and on same-origin unsafe ones; when present it
// must be the origin the request came to.
func (s *Server) sameOrigin(r *http.Request) error {
	if o := r.Header.Get("Origin"); o != "" && !strings.EqualFold(o, s.requestOrigin(r)) {
		return errForbidden("cross-origin request rejected")
	}
	return nil
}

// checkCSRF: every request but GET / HEAD needs the session's CSRF token in X-CSRF-Token and a same-origin Origin.
func (s *Server) checkCSRF(r *http.Request, csrf string) error {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return nil
	}
	if err := s.sameOrigin(r); err != nil {
		return err
	}
	if t := r.Header.Get("X-CSRF-Token"); t == "" || subtle.ConstantTimeCompare([]byte(t), []byte(csrf)) != 1 {
		return newErr(http.StatusForbidden, "csrf", "missing or invalid CSRF token")
	}
	return nil
}

func (s *Server) wrap(rt route) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		err := func() error {
			// Read the whole body before checking rights, so a request cannot pass the check and then hold the
			// connection open while the rights change.
			if r.Body != nil && r.Method != http.MethodGet && r.Method != http.MethodHead {
				body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
				if err != nil {
					return newErr(http.StatusRequestEntityTooLarge, "body_too_large", "request body is too large or incomplete")
				}
				r.Body = io.NopCloser(bytes.NewReader(body))
			}
			if rt.role == public {
				return rt.h(w, r)
			}
			u, sess, err := s.loadSession(r)
			if err != nil {
				return err
			}
			if err := s.checkCSRF(r, sess.CSRFToken); err != nil {
				return err
			}
			if rt.role == admin && u.Role != store.RoleAdmin {
				return errForbidden("this needs the admin role")
			}
			ctx := context.WithValue(r.Context(), actorKey, actor{user: u, session: sess, csrf: sess.CSRFToken, need: rt.role})
			return rt.h(w, r.WithContext(ctx))
		}()
		if err != nil {
			s.fail(w, r, err)
		}
	})
}

// change is one audited change: fn runs in a transaction that first re-checks, under a share lock on the actor's
// row, that the account is still in its session's epoch and still has the route's role (a demotion or disable
// committed since the request was authenticated does not let it through). fn returns the audit entry; it is written
// in the same transaction, so a change is never without its audit row.
func (s *Server) change(r *http.Request, fn func(tx *store.Store) (audit, error)) error {
	return s.Store.InTx(r.Context(), func(tx *store.Store) error { return s.changeIn(r, tx, fn) })
}

// changeIn is change inside a transaction the caller runs (several audited changes in one transaction).
func (s *Server) changeIn(r *http.Request, tx *store.Store, fn func(tx *store.Store) (audit, error)) error {
	a := actorOf(r)
	role, err := tx.LockActor(r.Context(), a.user.ID, a.user.AuthEpoch)
	if err != nil {
		return err
	}
	if a.need == admin && role != store.RoleAdmin {
		return errForbidden("this needs the admin role")
	}
	au, err := fn(tx)
	if err != nil {
		return err
	}
	id := a.user.ID
	return tx.Audit(r.Context(), store.AuditEntry{UserID: &id, Actor: a.user.Email, Action: au.action, Target: au.target,
		Before: au.before, After: au.after})
}

type audit struct {
	action, target string
	before, after  any
}

// ---- small helpers ----

func queryInt(r *http.Request, name string, def, lo, hi int) (int, error) {
	v := r.URL.Query().Get(name)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < lo || n > hi {
		return 0, errInvalid("%s must be a number from %d to %d", name, lo, hi)
	}
	return n, nil
}

func queryTime(r *http.Request, name string) (time.Time, error) {
	v := r.URL.Query().Get(name)
	if v == "" {
		return time.Time{}, nil
	}
	t, err := time.Parse(time.RFC3339, v)
	if err != nil {
		return time.Time{}, errInvalid("%s must be an RFC 3339 time", name)
	}
	return t, nil
}

func clampLimit(n, def, hi int) int {
	switch {
	case n <= 0:
		return def
	case n > hi:
		return hi
	}
	return n
}
