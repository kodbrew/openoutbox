package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Admin UI roles.
const (
	RoleAdmin  = "admin"
	RoleViewer = "viewer"
)

var (
	ErrUserExists     = errors.New("store: a user with this email exists")
	ErrInvalidLink    = errors.New("store: the link is invalid or has expired")
	ErrAccountChanged = errors.New("store: the account changed; sign in again")
	ErrInvalidEmail   = errors.New("store: not a valid email address")
	ErrAlreadySetUp   = errors.New("store: the first admin exists already")
)

// User is an admin UI user.
type User struct {
	ID           uuid.UUID
	Email        string
	Name         string
	Role         string
	PasswordHash string
	OIDCIssuer   string
	OIDCSubject  string
	DisabledAt   *time.Time
	LastLoginAt  *time.Time
	CreatedAt    time.Time
	AuthEpoch    int64
}

func (u User) HasPassword() bool { return u.PasswordHash != "" }
func (u User) SSO() bool         { return u.OIDCSubject != "" }

const userCols = `u.id, u.email, u.name, u.role, coalesce(u.password_hash, ''), coalesce(u.oidc_issuer, ''),
	coalesce(u.oidc_subject, ''), u.disabled_at, u.last_login_at, u.created_at, u.auth_epoch`

func scanUser(r pgx.Row) (User, error) {
	var u User
	err := r.Scan(&u.ID, &u.Email, &u.Name, &u.Role, &u.PasswordHash, &u.OIDCIssuer, &u.OIDCSubject, &u.DisabledAt,
		&u.LastLoginAt, &u.CreatedAt, &u.AuthEpoch)
	if errors.Is(err, pgx.ErrNoRows) {
		return u, ErrNotFound
	}
	return u, err
}

// NormalizeEmail lowercases and trims an address.
func NormalizeEmail(e string) string { return strings.ToLower(strings.TrimSpace(e)) }

func pgCode(err error) string {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		return pe.Code
	}
	return ""
}

// IsCheckViolation reports a value refused by a CHECK constraint (a bad slug, a priority out of range…).
func IsCheckViolation(err error) bool { return pgCode(err) == "23514" }

// IsDeadlock reports a transaction Postgres aborted to break a deadlock (two changes crossing; retry).
func IsDeadlock(err error) bool { return pgCode(err) == "40P01" }

// IsUniqueViolation reports a duplicate key.
func IsUniqueViolation(err error) bool { return pgCode(err) == "23505" }

// CreateUser inserts a user. passwordHash may be empty (an invite, or single sign-on).
func (s *Store) CreateUser(ctx context.Context, email, name, role, passwordHash string) (User, error) {
	if e := NormalizeEmail(email); !strings.Contains(e, "@") || len(e) > 254 || strings.ContainsAny(e, " <>\r\n\t") {
		return User{}, ErrInvalidEmail
	}
	if role != RoleAdmin && role != RoleViewer {
		return User{}, errors.New("store: role must be admin or viewer")
	}
	var ph any
	if passwordHash != "" {
		ph = passwordHash
	}
	u, err := scanUser(s.db.QueryRow(ctx, `INSERT INTO users AS u (email, name, role, password_hash) VALUES ($1, $2, $3, $4)
		RETURNING `+userCols, NormalizeEmail(email), strings.TrimSpace(name), role, ph))
	if IsUniqueViolation(err) {
		return User{}, ErrUserExists
	}
	return u, err
}

// HasUsers reports whether any user exists (none: the panel offers its first-run setup).
func (s *Store) HasUsers(ctx context.Context) (bool, error) {
	var exists bool
	err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users)`).Scan(&exists)
	return exists, err
}

// HasActiveAdmin reports whether an enabled admin exists.
func (s *Store) HasActiveAdmin(ctx context.Context) (bool, error) {
	var exists bool
	err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE role = 'admin' AND disabled_at IS NULL)`).Scan(&exists)
	return exists, err
}

// CreateFirstAdmin creates the first user, an admin, only while there is no user at all. It takes a
// transaction-scoped advisory lock and then checks that the users table is still empty, so of two parallel calls one
// creates the admin and the other gets ErrAlreadySetUp. Call it inside InTx: the lock is held until that transaction
// ends, so whatever the caller writes with the user (its audit row, its session) commits before another call looks.
func (s *Store) CreateFirstAdmin(ctx context.Context, email, name, passwordHash string) (User, error) {
	var u User
	err := s.InTx(ctx, func(tx *Store) error {
		if _, err := tx.db.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('openoutbox:first_admin', 0))`); err != nil {
			return err
		}
		// READ COMMITTED: this statement starts after the lock is ours, so it sees the users the previous holder committed.
		exists, err := tx.HasUsers(ctx)
		if err != nil {
			return err
		}
		if exists {
			return ErrAlreadySetUp
		}
		u, err = tx.CreateUser(ctx, email, name, RoleAdmin, passwordHash)
		return err
	})
	return u, err
}

func (s *Store) UserByID(ctx context.Context, id uuid.UUID) (User, error) {
	return scanUser(s.db.QueryRow(ctx, `SELECT `+userCols+` FROM users u WHERE u.id = $1`, id))
}

func (s *Store) UserByEmail(ctx context.Context, email string) (User, error) {
	return scanUser(s.db.QueryRow(ctx, `SELECT `+userCols+` FROM users u WHERE u.email = $1`, NormalizeEmail(email)))
}

func (s *Store) UserByOIDC(ctx context.Context, issuer, subject string) (User, error) {
	return scanUser(s.db.QueryRow(ctx, `SELECT `+userCols+` FROM users u WHERE u.oidc_issuer = $1 AND u.oidc_subject = $2`, issuer, subject))
}

// LockUser reads a user and locks the row until the transaction ends (use it inside InTx).
func (s *Store) LockUser(ctx context.Context, id uuid.UUID) (User, error) {
	return scanUser(s.db.QueryRow(ctx, `SELECT `+userCols+` FROM users u WHERE u.id = $1 FOR UPDATE`, id))
}

// ListUsers returns every user, by email.
func (s *Store) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := s.db.Query(ctx, `SELECT `+userCols+` FROM users u ORDER BY u.email`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (User, error) { return scanUser(r) })
}

// CountActiveAdmins counts the enabled admins (the last one cannot be demoted or disabled). It locks their rows, so two
// admins demoting each other at once cannot both pass the check.
func (s *Store) CountActiveAdmins(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRow(ctx, `SELECT count(*) FROM (SELECT 1 FROM users WHERE role = 'admin' AND disabled_at IS NULL
		ORDER BY id FOR UPDATE) a`).Scan(&n)
	return n, err
}

// Every change to how an account signs in or what it may do bumps auth_epoch (ending its sessions) and clears its
// password link.
const bump = `auth_epoch = auth_epoch + 1, link_hash = NULL, link_purpose = NULL, link_expires_at = NULL`

// SetUserRole changes a user's role.
func (s *Store) SetUserRole(ctx context.Context, id uuid.UUID, role string) error {
	_, err := s.db.Exec(ctx, `UPDATE users SET role = $2, `+bump+` WHERE id = $1`, id, role)
	return err
}

// SetUserDisabled disables (or enables again) a user; disabling drops the sessions.
func (s *Store) SetUserDisabled(ctx context.Context, id uuid.UUID, disabled bool) error {
	if _, err := s.db.Exec(ctx, `UPDATE users SET disabled_at = CASE WHEN $2 THEN coalesce(disabled_at, now()) ELSE NULL END,
		`+bump+` WHERE id = $1`, id, disabled); err != nil {
		return err
	}
	return s.DeleteUserSessions(ctx, id)
}

// LinkOIDC binds an identity provider account to a user, refreshes the name and drops any password.
func (s *Store) LinkOIDC(ctx context.Context, id uuid.UUID, issuer, subject, name string) error {
	_, err := s.db.Exec(ctx, `UPDATE users SET oidc_issuer = $2, oidc_subject = $3, password_hash = NULL,
		name = CASE WHEN $4 = '' THEN name ELSE $4 END, `+bump+` WHERE id = $1`, id, issuer, subject, strings.TrimSpace(name))
	return err
}

// SetPasswordLink stores a new one-time password link (its SHA-256) for a user, replacing an earlier one.
func (s *Store) SetPasswordLink(ctx context.Context, id uuid.UUID, hash []byte, purpose string, ttl time.Duration) error {
	tag, err := s.db.Exec(ctx, `UPDATE users SET link_hash = $2, link_purpose = $3, link_expires_at = now() + $4::interval
		WHERE id = $1`, id, hash, purpose, ttl.String())
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// PeekPasswordLink returns the user a valid link belongs to and its purpose, without using it.
func (s *Store) PeekPasswordLink(ctx context.Context, hash []byte) (User, string, error) {
	var purpose string
	var u User
	err := s.db.QueryRow(ctx, `SELECT `+userCols+`, u.link_purpose FROM users u
		WHERE u.link_hash = $1 AND u.link_expires_at > now() AND u.disabled_at IS NULL`, hash).Scan(
		&u.ID, &u.Email, &u.Name, &u.Role, &u.PasswordHash, &u.OIDCIssuer, &u.OIDCSubject, &u.DisabledAt,
		&u.LastLoginAt, &u.CreatedAt, &u.AuthEpoch, &purpose)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, "", ErrInvalidLink
	}
	return u, purpose, err
}

// SetPasswordFromLink uses a valid link: the password is set, the link cleared and the epoch bumped (other sessions
// end). It returns the user as it is now.
func (s *Store) SetPasswordFromLink(ctx context.Context, hash []byte, passwordHash string) (User, error) {
	u, err := scanUser(s.db.QueryRow(ctx, `UPDATE users AS u SET password_hash = $2, `+bump+`
		WHERE u.link_hash = $1 AND u.link_expires_at > now() AND u.disabled_at IS NULL AND u.oidc_subject IS NULL
		RETURNING `+userCols, hash, passwordHash))
	if errors.Is(err, ErrNotFound) {
		return User{}, ErrInvalidLink
	}
	if err != nil {
		return User{}, err
	}
	return u, s.DeleteUserSessions(ctx, u.ID)
}

// ---- sessions ----

// How a session signed in.
const (
	SessionPassword  = "password"
	SessionSetupLink = "setup_link"
	SessionOIDC      = "oidc"
)

// SessionMaxAge caps a password session however active it is.
const SessionMaxAge = 30 * 24 * time.Hour

// SSOSessionMaxAge caps a single sign-on session: after it the identity provider is asked again, so an account the
// provider disabled loses the panel within this time.
const SSOSessionMaxAge = 12 * time.Hour

// SessionMaxAgeFor is the cap of a session signed in by method.
func SessionMaxAgeFor(method string) time.Duration {
	if method == SessionOIDC {
		return SSOSessionMaxAge
	}
	return SessionMaxAge
}

// Session is a signed-in browser.
type Session struct {
	CSRFToken    string
	Method       string
	ExpiresAt    time.Time
	MaxExpiresAt time.Time
}

// CreateSession stores a session (the SHA-256 of its cookie value) for u, but only while the account is enabled and
// still in the epoch its credentials were checked against: a sign-in racing a disable or a role change gets none.
// It ends after idle without use, and SessionMaxAgeFor(method) after sign-in at the latest.
func (s *Store) CreateSession(ctx context.Context, idHash []byte, u User, csrf string, idle time.Duration, method string) error {
	tag, err := s.db.Exec(ctx, `INSERT INTO sessions (id_hash, user_id, csrf_token, auth_epoch, method, max_expires_at, expires_at)
		SELECT $1, id, $3, auth_epoch, $6, now() + $7::interval, now() + LEAST($5::interval, $7::interval)
		FROM users WHERE id = $2 AND auth_epoch = $4 AND disabled_at IS NULL`,
		idHash, u.ID, csrf, u.AuthEpoch, idle.String(), method, SessionMaxAgeFor(method).String())
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrAccountChanged
	}
	_, err = s.db.Exec(ctx, `UPDATE users SET last_login_at = now() WHERE id = $1`, u.ID)
	return err
}

// liveSession selects a session that has not ended (idle or cap) of an enabled user in the session's epoch.
const liveSession = `sessions.id_hash = $1 AND sessions.expires_at > now() AND sessions.max_expires_at > now()
	AND u.id = sessions.user_id AND sessions.auth_epoch = u.auth_epoch AND u.disabled_at IS NULL`

const sessionCols = `sessions.csrf_token, sessions.method, sessions.expires_at, sessions.max_expires_at, `

// SessionByHash reads a live session with its user. With slide the read counts as activity: the idle expiry moves on,
// never past the session's cap. A session of another epoch or of a disabled user is not found.
func (s *Store) SessionByHash(ctx context.Context, idHash []byte, idle time.Duration, slide bool) (Session, User, error) {
	var ss Session
	var u User
	q, args := `SELECT `+sessionCols+userCols+` FROM sessions, users u WHERE `+liveSession, []any{idHash}
	if slide {
		q = `UPDATE sessions SET last_seen_at = now(), expires_at = LEAST(sessions.max_expires_at, now() + $2::interval)
			FROM users u WHERE ` + liveSession + ` RETURNING ` + sessionCols + userCols
		args = append(args, idle.String())
	}
	err := s.db.QueryRow(ctx, q, args...).Scan(&ss.CSRFToken, &ss.Method, &ss.ExpiresAt, &ss.MaxExpiresAt,
		&u.ID, &u.Email, &u.Name, &u.Role, &u.PasswordHash, &u.OIDCIssuer, &u.OIDCSubject,
		&u.DisabledAt, &u.LastLoginAt, &u.CreatedAt, &u.AuthEpoch)
	if errors.Is(err, pgx.ErrNoRows) {
		return ss, u, ErrNotFound
	}
	return ss, u, err
}

// LockActor share-locks the acting user's row inside a transaction and returns the role, or ErrAccountChanged when
// the account left the session's epoch or was disabled. A role change locks the row for update, so it waits for the
// caller's change or is seen by it.
func (s *Store) LockActor(ctx context.Context, id uuid.UUID, epoch int64) (string, error) {
	var role string
	err := s.db.QueryRow(ctx, `SELECT role FROM users WHERE id = $1 AND auth_epoch = $2 AND disabled_at IS NULL FOR SHARE`,
		id, epoch).Scan(&role)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrAccountChanged
	}
	return role, err
}

func (s *Store) DeleteSession(ctx context.Context, idHash []byte) error {
	_, err := s.db.Exec(ctx, `DELETE FROM sessions WHERE id_hash = $1`, idHash)
	return err
}

func (s *Store) DeleteUserSessions(ctx context.Context, id uuid.UUID) error {
	_, err := s.db.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1`, id)
	return err
}

// PurgeSessions deletes expired sessions.
func (s *Store) PurgeSessions(ctx context.Context) error {
	_, err := s.db.Exec(ctx, `DELETE FROM sessions WHERE expires_at < now()`)
	return err
}

// ---- audit log ----

// AuditEntry is one change made through the admin API (or the user CLI).
type AuditEntry struct {
	ID     int64      `json:"id"`
	UserID *uuid.UUID `json:"user_id"`
	Actor  string     `json:"actor"`
	Action string     `json:"action"`
	Target string     `json:"target"`
	Before any        `json:"before"`
	After  any        `json:"after"`
	At     time.Time  `json:"at"`
}

func jsonOrNil(v any) ([]byte, error) {
	if v == nil {
		return nil, nil
	}
	return json.Marshal(v)
}

// Audit writes one audit row. Before and After are marshalled as JSON (nil: SQL NULL).
func (s *Store) Audit(ctx context.Context, e AuditEntry) error {
	before, err := jsonOrNil(e.Before)
	if err != nil {
		return err
	}
	after, err := jsonOrNil(e.After)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(ctx, `INSERT INTO audit_log (user_id, actor, action, target, before, after) VALUES ($1,$2,$3,$4,$5,$6)`,
		e.UserID, e.Actor, e.Action, e.Target, before, after)
	return err
}

// RecentActions counts the user's audit rows of action within window, oldest first: how many and when the oldest was
// written. It first takes a transaction-scoped lock on (user, action), so in a transaction that then writes such a row
// two requests cannot both pass a limit the count enforces (call it inside InTx). The audit log is shared, so the
// count holds across every replica.
func (s *Store) RecentActions(ctx context.Context, userID uuid.UUID, action string, window time.Duration) (int, *time.Time, error) {
	if _, err := s.db.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('openoutbox:' || $1 || ':' || $2::text, 0))`,
		action, userID); err != nil {
		return 0, nil, err
	}
	var n int
	var oldest *time.Time
	err := s.db.QueryRow(ctx, `SELECT count(*), min(at) FROM audit_log WHERE action = $1 AND user_id = $2
		AND at > now() - $3::interval`, action, userID, window.String()).Scan(&n, &oldest)
	return n, oldest, err
}

// AuditFilter selects audit rows; zero fields match everything. BeforeID pages backwards (newest first).
type AuditFilter struct {
	Action   string // exact, or a prefix ending in "." ("app.")
	UserID   *uuid.UUID
	Target   string
	From, To time.Time
	BeforeID int64
	Limit    int
}

// ListAudit returns audit rows, newest first.
func (s *Store) ListAudit(ctx context.Context, f AuditFilter) ([]AuditEntry, error) {
	var from, to *time.Time
	if !f.From.IsZero() {
		from = &f.From
	}
	if !f.To.IsZero() {
		to = &f.To
	}
	rows, err := s.db.Query(ctx, `SELECT id, user_id, actor, action, target, before, after, at FROM audit_log
		WHERE ($1 = '' OR action = $1 OR (right($1, 1) = '.' AND starts_with(action, $1)))
			AND ($2::uuid IS NULL OR user_id = $2) AND ($3 = '' OR target = $3)
			AND ($4::timestamptz IS NULL OR at >= $4) AND ($5::timestamptz IS NULL OR at < $5)
			AND ($6 = 0 OR id < $6)
		ORDER BY id DESC LIMIT $7`, f.Action, f.UserID, f.Target, from, to, f.BeforeID, f.Limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AuditEntry{}
	for rows.Next() {
		var e AuditEntry
		var before, after []byte
		if err := rows.Scan(&e.ID, &e.UserID, &e.Actor, &e.Action, &e.Target, &before, &after, &e.At); err != nil {
			return nil, err
		}
		if before != nil {
			e.Before = json.RawMessage(before)
		}
		if after != nil {
			e.After = json.RawMessage(after)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// ---- settings ----

// Setting is a settings row: a runtime value that overrides the environment.
type Setting struct {
	Key       string
	Value     string
	UpdatedBy *uuid.UUID
	UpdatedAt time.Time
}

// Settings returns every stored setting by key.
func (s *Store) Settings(ctx context.Context) (map[string]Setting, error) {
	rows, err := s.db.Query(ctx, `SELECT key, value, updated_by, updated_at FROM settings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Setting{}
	for rows.Next() {
		var st Setting
		if err := rows.Scan(&st.Key, &st.Value, &st.UpdatedBy, &st.UpdatedAt); err != nil {
			return nil, err
		}
		out[st.Key] = st
	}
	return out, rows.Err()
}

// SetSetting stores a value (validated by the caller).
func (s *Store) SetSetting(ctx context.Context, key, value string, by *uuid.UUID) error {
	_, err := s.db.Exec(ctx, `INSERT INTO settings (key, value, updated_by) VALUES ($1, $2, $3)
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_by = EXCLUDED.updated_by, updated_at = now()`,
		key, value, by)
	return err
}

// DeleteSetting removes a stored value: the environment value applies again.
func (s *Store) DeleteSetting(ctx context.Context, key string) error {
	_, err := s.db.Exec(ctx, `DELETE FROM settings WHERE key = $1`, key)
	return err
}
