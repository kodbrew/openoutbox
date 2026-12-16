package admin

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kodbrew/openoutbox/internal/auth"
	"github.com/kodbrew/openoutbox/internal/env"
	"github.com/kodbrew/openoutbox/internal/store"
)

// First-run setup: while the users table is empty, the panel shows a "Create the first admin" screen instead of the
// sign-in. It accepts the first admin only within FirstRunWindow of this process's start, and only when the table was
// already empty when the process started (StartFirstRun): a running instance whose users all went away never offers
// it again. After the window the screen tells the operator to restart the container, which opens it again. Nothing is
// printed or has to be copied; until the first admin exists, anyone who reaches the admin listener can create it, so
// the start-up log says so at WARN and the creation is logged at WARN as well as audited. Each replica counts from its
// own start.

// FirstRunWindow is how long after the process starts the first admin can be created.
const FirstRunWindow = 15 * time.Minute

// The first-run states GET /admin/api/first-run reports.
const (
	firstRunOpen     = "open"      // no user yet, the window is open: the setup screen
	firstRunTimedOut = "timed_out" // no user yet, the window is over (or never opened): restart the container
	firstRunDone     = "done"      // a user exists: the sign-in page
	firstRunSSO      = "sso"       // no user, password sign-in is off: the first admin comes from the identity provider
)

// maxUserAgent caps the user agent kept in the audit row.
const maxUserAgent = 512

func errAlreadySetUp() *apiError {
	return newErr(http.StatusConflict, "already_set_up", "the first admin exists already; sign in")
}

func errFirstRunHost() *apiError {
	return newErr(http.StatusForbidden, "first_run_host_not_allowed",
		"For the first setup, open the panel by its IP address (http://<ip>:8081/admin/) or over https.")
}

// firstRunHostAllowed guards the first-run setup against DNS rebinding: a page the operator visits could re-point its
// own name to the server's address and post to the setup with an Origin that matches its Host. The setup is therefore
// served only over https (directly or through a trusted proxy, decided as for the session cookie: a rebinding page
// cannot show a valid certificate for the panel's name) or to a Host that is an IP literal or "localhost", which no
// other site's page can be served under.
func (s *Server) firstRunHostAllowed(r *http.Request) bool {
	o := s.requestOrigin(r)
	if strings.HasPrefix(o, "https://") {
		return true
	}
	host := strings.TrimPrefix(o, "http://")
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	if host == "localhost" {
		return true
	}
	_, err := netip.ParseAddr(host)
	return err == nil
}

func errSetupTimedOut() *apiError {
	return newErr(http.StatusGone, "setup_timed_out", "Setup timed out. Restart the container to open it again.")
}

// StartFirstRun arms the first-run setup when the users table is empty now, at start; call it once before the admin
// listener serves. Without it, or with a user present, the setup screen never opens in this process. When it arms,
// it logs the deadline at WARN.
//
// With password sign-in off and no OIDC admin group, only an existing admin can make another one; when there is none,
// nobody can ever become admin, so it logs that at ERROR. The configuration alone does not refuse to start there: the
// same settings are valid on an instance that already has admins (they promote the SSO viewers in the panel).
func (s *Server) StartFirstRun(ctx context.Context) error {
	if s.Started.IsZero() {
		s.Started = s.now()
	}
	exists, err := s.Store.HasUsers(ctx)
	if err != nil {
		return err
	}
	if !s.Cfg.LocalAuth && s.Cfg.OIDCAdminGroup == "" {
		admins, err := s.Store.HasActiveAdmin(ctx)
		if err != nil {
			return err
		}
		if !admins {
			s.Log.ErrorContext(ctx, "no admin can sign in: password sign-in is off, "+env.Name("OIDC_ADMIN_GROUP")+
				" is unset and no enabled admin exists; set it and sign in as a member of that group",
				slog.String("event", "admin.no_admin_possible"))
		}
	}
	if exists {
		s.hasUsers.Store(true)
		return nil
	}
	if !s.Cfg.LocalAuth {
		return nil
	}
	s.firstRunArmed.Store(true)
	closes := s.firstRunCloses().UTC()
	s.Log.WarnContext(ctx, "first-run setup open until "+closes.Format(time.RFC3339)+
		"; anyone who can reach the admin listener can create the first admin",
		slog.String("event", "admin.first_run_open"), slog.Time("closes_at", closes))
	return nil
}

// firstRunCloses is when this process stops accepting the first admin.
func (s *Server) firstRunCloses() time.Time { return s.Started.Add(FirstRunWindow) }

// firstRunState is where the panel stands. Once a user exists the answer is cached for the life of the process.
func (s *Server) firstRunState(ctx context.Context) (string, error) {
	if s.hasUsers.Load() {
		return firstRunDone, nil
	}
	exists, err := s.Store.HasUsers(ctx)
	if err != nil {
		return "", err
	}
	switch {
	case exists:
		s.hasUsers.Store(true)
		return firstRunDone, nil
	case !s.Cfg.LocalAuth:
		return firstRunSSO, nil
	case !s.firstRunArmed.Load() || !s.now().Before(s.firstRunCloses()):
		return firstRunTimedOut, nil
	}
	return firstRunOpen, nil
}

// firstRunStatus tells the panel which screen to show: the setup form (with when it closes), the timed-out note, or
// the sign-in.
func (s *Server) firstRunStatus(w http.ResponseWriter, r *http.Request) error {
	state, err := s.firstRunState(r.Context())
	if err != nil {
		return err
	}
	// Only the setup screen and its timed-out note are guarded: "done" and "sso" both lead to the sign-in, which must
	// render on any host (an SSO-only instance opened by name over http would otherwise never show its SSO button).
	if (state == firstRunOpen || state == firstRunTimedOut) && !s.firstRunHostAllowed(r) {
		return errFirstRunHost()
	}
	resp := map[string]any{"state": state}
	if state == firstRunOpen {
		resp["closes_at"] = s.firstRunCloses().UTC()
	}
	return ok(w, resp)
}

// createFirstAdmin creates the first admin and signs it in. It is a public route, so it gets the checks the sign-in
// gets: a same-origin Origin, a JSON body (a cross-site form cannot send one without a preflight this API never
// answers) and the per-client rate limit; and against DNS rebinding, https or an IP-literal / localhost Host
// (firstRunHostAllowed, 403 first_run_host_not_allowed). It refuses once any user exists (409 already_set_up) and outside the window
// (410 setup_timed_out).
//
// The order keeps a flood cheap and quiet: once a user is known to exist the answer is 409 at once (no database, no
// log); the rate limit comes before the host guard, so a client that keeps posting with a foreign Host is cut off like
// any other. WARN lines must stay rare, and the timed-out and SSO-only states can last for the life of the process, so
// no refusal that a client can repeat logs at WARN: rate-limited ones are not logged at all (as on the sign-in),
// host and timed-out refusals at DEBUG only (a rebinding attempt or a late post is not news to the operator), and an
// SSO-only refusal not at all.
func (s *Server) createFirstAdmin(w http.ResponseWriter, r *http.Request) error {
	if err := s.sameOrigin(r); err != nil {
		return err
	}
	if s.hasUsers.Load() {
		return errAlreadySetUp()
	}
	ctx := r.Context()
	ip := clientIP(r, s.Cfg.TrustedProxies)
	key := "first_run:" + ip
	if s.limiter.take(ip, key, false) != allowed {
		return errRateLimited() // not logged, like the sign-in's: a client that keeps posting would fill the log
	}
	if !s.firstRunHostAllowed(r) {
		s.firstRunRefused(r, slog.LevelDebug, "host_not_allowed")
		return errFirstRunHost()
	}
	state, err := s.firstRunState(ctx)
	if err != nil {
		return err
	}
	switch state {
	case firstRunDone:
		return errAlreadySetUp()
	case firstRunSSO:
		return errForbidden("password sign-in is disabled")
	case firstRunTimedOut:
		s.firstRunRefused(r, slog.LevelDebug, "timed_out")
		return errSetupTimedOut()
	}
	var b struct {
		Email           string `json:"email"`
		Name            string `json:"name"`
		Password        string `json:"password"`
		PasswordConfirm string `json:"password_confirm"`
	}
	if err := decode(r, &b); err != nil {
		return err
	}
	email, name := store.NormalizeEmail(b.Email), strings.TrimSpace(b.Name)
	if !strings.Contains(email, "@") || len(email) > 254 {
		return errInvalid("email is not valid")
	}
	if utf8.RuneCountInString(name) > 200 {
		return errInvalid("name is longer than 200 characters")
	}
	if err := auth.CheckPasswordPolicy(b.Password); err != nil {
		return errInvalid("%s", err.Error())
	}
	if b.PasswordConfirm != b.Password {
		return newErr(http.StatusBadRequest, "password_mismatch", "the two passwords differ")
	}
	hash := auth.HashPassword(b.Password) // outside the transaction: hashing may queue
	ua := r.UserAgent()
	if len(ua) > maxUserAgent {
		ua = strings.ToValidUTF8(ua[:maxUserAgent], "")
	}
	var u store.User
	err = s.Store.InTx(ctx, func(tx *store.Store) error {
		var err error
		if u, err = tx.CreateFirstAdmin(ctx, email, name, hash); err != nil {
			return err
		}
		if err := tx.Audit(ctx, store.AuditEntry{UserID: &u.ID, Actor: u.Email, Action: "user.create", Target: u.Email,
			After: map[string]any{"email": u.Email, "name": u.Name, "role": u.Role, "via": "first_run", "ip": ip,
				"user_agent": ua}}); err != nil {
			return err
		}
		return s.startSession(w, r, tx, u, store.SessionPassword)
	})
	if errors.Is(err, store.ErrAlreadySetUp) {
		s.hasUsers.Store(true)
		s.firstRunRefused(r, slog.LevelWarn, "already_set_up")
		return errAlreadySetUp()
	}
	if err != nil {
		return err
	}
	s.hasUsers.Store(true)
	s.limiter.succeeded(ip, key, false)
	// WARN, not INFO: whoever reached the listener first now owns the instance, so an operator must be able to see a
	// takeover in the log. Only the user id: the email, address and user agent are personal data and stay in the audit
	// row.
	s.Log.WarnContext(ctx, "first admin created on the first-run screen", slog.String("event", "admin.first_run"),
		slog.String("user_id", u.ID.String()))
	writeJSON(w, http.StatusCreated, map[string]any{"user": viewUser(u)})
	return nil
}

// firstRunRefused logs a refused setup attempt at level.
func (s *Server) firstRunRefused(r *http.Request, level slog.Level, reason string) {
	s.Log.Log(r.Context(), level, "first-run setup refused", slog.String("event", "admin.first_run_refused"),
		slog.String("reason", reason))
}
