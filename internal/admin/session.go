package admin

import (
	"context"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/kodbrew/openoutbox/internal/auth"
	"github.com/kodbrew/openoutbox/internal/obs"
	"github.com/kodbrew/openoutbox/internal/store"
)

// LinkTTL is how long a password link (setup or reset) is valid.
const LinkTTL = 7 * 24 * time.Hour

// SetupPath is the panel page a password link opens. The token is in the fragment, so it never reaches a server log.
func SetupPath(token string) string { return "/admin/setup#" + token }

// SetupURL is the full link when the panel's public URL is known, else "".
func SetupURL(publicURL, token string) string {
	if publicURL == "" {
		return ""
	}
	return publicURL + SetupPath(token)
}

// userView is a user as the API shows it.
type userView struct {
	ID          string     `json:"id"`
	Email       string     `json:"email"`
	Name        string     `json:"name"`
	Role        string     `json:"role"`
	SSO         bool       `json:"sso"`
	HasPassword bool       `json:"has_password"`
	DisabledAt  *time.Time `json:"disabled_at"`
	LastLoginAt *time.Time `json:"last_login_at"`
	CreatedAt   time.Time  `json:"created_at"`
}

func viewUser(u store.User) userView {
	return userView{ID: u.ID.String(), Email: u.Email, Name: u.Name, Role: u.Role, SSO: u.SSO(), HasPassword: u.HasPassword(),
		DisabledAt: u.DisabledAt, LastLoginAt: u.LastLoginAt, CreatedAt: u.CreatedAt}
}

func (s *Server) authConfig(w http.ResponseWriter, _ *http.Request) error {
	return ok(w, map[string]any{"local": s.Cfg.LocalAuth, "oidc": s.OIDC != nil, "oidc_label": s.Cfg.OIDCButtonLabel})
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) error {
	a := actorOf(r)
	return ok(w, map[string]any{"user": viewUser(a.user), "csrf_token": a.csrf, "local_auth": s.Cfg.LocalAuth,
		"oidc": s.OIDC != nil, "session": map[string]any{"method": a.session.Method, "expires_at": a.session.ExpiresAt,
			"max_expires_at": a.session.MaxExpiresAt}})
}

// startSession signs u in; u must be the state the credentials were checked against (a change since refuses it).
// method (store.SessionPassword, SessionSetupLink, SessionOIDC) sets the session's cap: a single sign-on session ends
// 12 hours after sign-in and goes back through the identity provider.
func (s *Server) startSession(w http.ResponseWriter, r *http.Request, st *store.Store, u store.User, method string) error {
	tok := auth.RandomToken(32)
	if err := st.CreateSession(r.Context(), s.sessionHash(r, tok), u, auth.RandomToken(24), s.Cfg.SessionTTL, method); err != nil {
		return err
	}
	_ = st.PurgeSessions(r.Context())
	http.SetCookie(w, s.sessionCookie(r, tok, int(store.SessionMaxAgeFor(method).Seconds())))
	s.Log.InfoContext(r.Context(), "admin user signed in", slog.String("event", "admin.login"),
		slog.String("user_id", u.ID.String()), slog.String("method", method))
	return nil
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) error {
	if !s.Cfg.LocalAuth {
		return errForbidden("password sign-in is disabled")
	}
	if err := s.sameOrigin(r); err != nil {
		return err
	}
	var b struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := decode(r, &b); err != nil {
		return err
	}
	ip := clientIP(r, s.Cfg.TrustedProxies)
	u, err := s.Store.UserByEmail(r.Context(), b.Email)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	// Count the attempt before checking the password, so parallel guesses cannot pass the limit. Known and unknown
	// emails get the same per-account limit, so a 429 reveals nothing.
	acct := "email:" + store.NormalizeEmail(b.Email)
	if err == nil {
		acct = "user:" + u.ID.String()
	}
	v := s.limiter.take(ip, acct, err == nil)
	if v == refused {
		return errRateLimited()
	}
	// VerifyPassword compares against a dummy hash when there is none, so an unknown email takes as long.
	// Accounts linked to single sign-on sign in there.
	if !auth.VerifyPassword(u.PasswordHash, b.Password) || u.DisabledAt != nil || (u.SSO() && s.OIDC != nil) {
		s.Log.WarnContext(r.Context(), "admin sign-in failed", slog.String("event", "admin.login_failed"))
		if v == accountFull {
			// The account's counter is full: a wrong password gets the 429 a full counter always gave, for known
			// and unknown emails alike. The right one still signs in, so guesses from other addresses cannot lock
			// the owner out; each address stays limited.
			return errRateLimited()
		}
		return newErr(http.StatusUnauthorized, "bad_credentials", "email or password is incorrect")
	}
	s.limiter.succeeded(ip, acct, true)
	if err := s.startSession(w, r, s.Store, u, store.SessionPassword); err != nil {
		return err
	}
	return ok(w, map[string]any{"ok": true})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) error {
	if err := s.sameOrigin(r); err != nil {
		return err
	}
	if c, err := r.Cookie(s.cookieName(r)); err == nil && c.Value != "" {
		_ = s.Store.DeleteSession(r.Context(), s.sessionHash(r, c.Value))
	}
	http.SetCookie(w, s.sessionCookie(r, "", -1))
	return ok(w, map[string]any{"ok": true})
}

// peekSetup tells the setup page whose link it is. The token travels in the body (and in the page's URL fragment),
// never in a URL path or query, so it stays out of access logs and traces.
//
// It gets the same gate and limits as completeSetup: with password sign-in off a link is useless, so it answers 403
// and says nothing about the link; otherwise a wrong link counts against the client and the link like a wrong setup.
func (s *Server) peekSetup(w http.ResponseWriter, r *http.Request) error {
	if !s.Cfg.LocalAuth {
		return errForbidden("password sign-in is disabled")
	}
	var b struct {
		Token string `json:"token"`
	}
	if err := decode(r, &b); err != nil {
		return err
	}
	ip, linkHash := clientIP(r, s.Cfg.TrustedProxies), auth.HashToken(b.Token)
	key := "link:" + hex.EncodeToString(linkHash)
	if s.limiter.take(ip, key, false) != allowed {
		return errRateLimited()
	}
	u, purpose, err := s.Store.PeekPasswordLink(r.Context(), linkHash)
	if err != nil {
		return err
	}
	// A valid link is not a guess: reloading the setup page must not use up the link's attempts.
	s.limiter.succeeded(ip, key, false)
	return ok(w, map[string]any{"email": u.Email, "name": u.Name, "purpose": purpose})
}

// completeSetup sets the password through a link and signs the user in.
func (s *Server) completeSetup(w http.ResponseWriter, r *http.Request) error {
	if !s.Cfg.LocalAuth {
		return errForbidden("password sign-in is disabled")
	}
	if err := s.sameOrigin(r); err != nil {
		return err
	}
	var b struct {
		Token    string `json:"token"`
		Password string `json:"password"`
	}
	if err := decode(r, &b); err != nil {
		return err
	}
	// Limit per client and per link, then check the link before the costly part (the policy and the hash): a request
	// with a wrong link costs no hashing.
	ip, linkHash := clientIP(r, s.Cfg.TrustedProxies), auth.HashToken(b.Token)
	key := "link:" + hex.EncodeToString(linkHash)
	if s.limiter.take(ip, key, false) != allowed {
		return errRateLimited()
	}
	if _, _, err := s.Store.PeekPasswordLink(r.Context(), linkHash); err != nil {
		return err
	}
	if err := auth.CheckPasswordPolicy(b.Password); err != nil {
		return errInvalid("%s", err.Error())
	}
	hash := auth.HashPassword(b.Password) // outside the transaction: hashing may queue
	err := s.Store.InTx(r.Context(), func(tx *store.Store) error {
		u, err := tx.SetPasswordFromLink(r.Context(), linkHash, hash)
		if err != nil {
			return err
		}
		if err := tx.Audit(r.Context(), store.AuditEntry{UserID: &u.ID, Actor: u.Email, Action: "user.password_set",
			Target: u.Email}); err != nil {
			return err
		}
		return s.startSession(w, r, tx, u, store.SessionSetupLink)
	})
	if err != nil {
		return err
	}
	s.limiter.succeeded(ip, key, false)
	return ok(w, map[string]any{"ok": true})
}

// ---- OpenID Connect ----

// safeReturn keeps a post-sign-in redirect inside the panel.
func safeReturn(ret string) string {
	if !strings.HasPrefix(ret, "/admin/") || strings.HasPrefix(ret, "//") || strings.Contains(ret, "\\") {
		return "/admin/"
	}
	if u, err := url.Parse(ret); err != nil || u.Host != "" || u.Scheme != "" {
		return "/admin/"
	}
	return ret
}

func (s *Server) oidcStart(w http.ResponseWriter, r *http.Request) error {
	if s.OIDC == nil {
		http.Redirect(w, r, "/admin/login?error=sso_disabled", http.StatusFound)
		return nil
	}
	if err := s.OIDC.Start(w, r, safeReturn(r.URL.Query().Get("return"))); err != nil {
		s.Log.ErrorContext(r.Context(), "oidc start failed", slog.String("event", "admin.oidc_error"), obs.Err(err))
		http.Redirect(w, r, "/admin/login?error=sso_unavailable", http.StatusFound)
	}
	return nil
}

func (s *Server) oidcCallback(w http.ResponseWriter, r *http.Request) error {
	fail := func(code string, err error) error {
		if err != nil {
			s.Log.WarnContext(r.Context(), "oidc sign-in failed", slog.String("event", "admin.oidc_failed"),
				slog.String("reason", code), obs.Err(err))
		}
		http.Redirect(w, r, "/admin/login?error="+code, http.StatusFound)
		return nil
	}
	if s.OIDC == nil {
		return fail("sso_disabled", nil)
	}
	id, err := s.OIDC.Finish(w, r)
	if errors.Is(err, auth.ErrFlow) {
		return fail("sso_expired", err)
	}
	if err != nil {
		return fail("sso_failed", err)
	}
	u, err := s.resolveOIDCUser(r.Context(), id)
	if err != nil {
		var ae *apiError
		if errors.As(err, &ae) {
			return fail(ae.code, nil)
		}
		return fail("sso_failed", err)
	}
	if err := s.startSession(w, r, s.Store, u, store.SessionOIDC); err != nil {
		return fail("sso_failed", err)
	}
	http.Redirect(w, r, safeReturn(id.Return), http.StatusFound)
	return nil
}

// resolveOIDCUser maps an identity to a user: by issuer and subject, then by verified email (only an account nobody
// has used yet, unless OIDC_LINK_EXISTING), then by creating one (OIDC_AUTO_CREATE, or a member of the admin group).
// With OIDC_ADMIN_GROUP set, the group decides the role at every sign-in.
func (s *Server) resolveOIDCUser(ctx context.Context, id auth.Identity) (store.User, error) {
	inAdminGroup := false
	for _, g := range id.Groups {
		if s.Cfg.OIDCAdminGroup != "" && g == s.Cfg.OIDCAdminGroup {
			inAdminGroup = true
		}
	}
	var u store.User
	err := s.Store.InTx(ctx, func(tx *store.Store) error {
		var err error
		u, err = tx.UserByOIDC(ctx, id.Issuer, id.Subject)
		if errors.Is(err, store.ErrNotFound) {
			if id.Email == "" || !id.EmailVerified {
				return newErr(http.StatusForbidden, "sso_email_unverified", "the identity provider sent no verified email")
			}
			u, err = tx.UserByEmail(ctx, id.Email)
			created := false
			if errors.Is(err, store.ErrNotFound) {
				if !s.Cfg.OIDCAutoCreate && !inAdminGroup {
					return newErr(http.StatusForbidden, "sso_not_invited", "ask an administrator to invite you")
				}
				role := store.RoleViewer
				if inAdminGroup {
					role = store.RoleAdmin
				}
				if u, err = tx.CreateUser(ctx, id.Email, id.Name, role, ""); err != nil {
					return err
				}
				created = true
				if err := tx.Audit(ctx, store.AuditEntry{Actor: "oidc", Action: "user.create", Target: u.Email,
					After: map[string]any{"email": u.Email, "role": role, "via": "oidc"}}); err != nil {
					return err
				}
			} else if err != nil {
				return err
			}
			if u, err = tx.LockUser(ctx, u.ID); err != nil {
				return err
			}
			if u.SSO() {
				return newErr(http.StatusForbidden, "sso_conflict", "this email is linked to another sign-in")
			}
			if (u.HasPassword() || u.LastLoginAt != nil) && !s.Cfg.OIDCLinkExisting {
				return newErr(http.StatusForbidden, "sso_link_refused", "this account signs in with a password")
			}
			if err := tx.LinkOIDC(ctx, u.ID, id.Issuer, id.Subject, id.Name); err != nil {
				return err
			}
			if err := tx.DeleteUserSessions(ctx, u.ID); err != nil {
				return err
			}
			// An existing account (one with a password, or an invited one) now signs in with the provider: its
			// password is gone and its sessions ended. A new account has its user.create row.
			if !created {
				if err := tx.Audit(ctx, store.AuditEntry{Actor: "oidc", Action: "user.link_oidc", Target: u.Email,
					Before: map[string]any{"has_password": u.HasPassword(), "last_login": u.LastLoginAt},
					After:  map[string]any{"issuer": id.Issuer, "via": "email_match"}}); err != nil {
					return err
				}
			}
		} else if err != nil {
			return err
		}
		if u, err = tx.LockUser(ctx, u.ID); err != nil {
			return err
		}
		if want := map[bool]string{true: store.RoleAdmin, false: store.RoleViewer}[inAdminGroup]; s.Cfg.OIDCAdminGroup != "" && u.Role != want {
			if err := tx.SetUserRole(ctx, u.ID, want); err != nil {
				return err
			}
			if err := tx.Audit(ctx, store.AuditEntry{Actor: "oidc", Action: "user.role", Target: u.Email,
				Before: map[string]string{"role": u.Role}, After: map[string]string{"role": want, "via": "oidc_group"}}); err != nil {
				return err
			}
		}
		u, err = tx.UserByID(ctx, u.ID)
		return err
	})
	if err != nil {
		return u, err
	}
	if u.DisabledAt != nil {
		return u, newErr(http.StatusForbidden, "account_disabled", "this account is disabled")
	}
	return u, nil
}
