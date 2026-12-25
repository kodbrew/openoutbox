// Package store is the service's Postgres data layer: applications, tokens, sender rules, the message queue, events,
// suppressions and the leader lease.
package store

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kodbrew/openoutbox/internal/policy"
	"github.com/kodbrew/openoutbox/internal/token"
)

var (
	ErrNotFound            = errors.New("store: not found")
	ErrUnauthenticated     = errors.New("store: unauthenticated")
	ErrIdempotencyConflict = errors.New("store: idempotency key reused with a different request")
	ErrHourlyLimit         = errors.New("store: hourly limit reached")
	ErrDailyLimit          = errors.New("store: daily limit reached")
)

type Store struct {
	pool   *pgxpool.Pool
	db     dbtx // the pool, or the transaction of a store returned to an InTx callback
	pepper []byte
	usage  *usageCache
}

// dbtx is what both *pgxpool.Pool and pgx.Tx offer. Inside a transaction, Begin opens a savepoint, so a store
// function that runs its own transaction works unchanged inside InTx.
type dbtx interface {
	Begin(ctx context.Context) (pgx.Tx, error)
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// New returns a store. pepper keys the token and address hashes (32 bytes or more, a Docker secret).
func New(pool *pgxpool.Pool, pepper []byte) *Store {
	return &Store{pool: pool, db: pool, pepper: pepper, usage: newUsageCache()}
}

func (s *Store) Pool() *pgxpool.Pool { return s.pool }

// InTx runs fn with a store bound to one transaction: every store function fn calls on it, and the admin audit row
// written with it, commit or roll back together. fn's error rolls back.
func (s *Store) InTx(ctx context.Context, fn func(tx *Store) error) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // a no-op after Commit
	if err := fn(&Store{pool: s.pool, db: tx, pepper: s.pepper, usage: s.usage}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ---- applications, rules, tokens (panel and bootstrap) ----

type App struct {
	ID              uuid.UUID
	Slug            string
	Name            string
	MaxPriority     int
	DefaultPriority int
	Weight          int
	HourlyLimit     int
	DailyLimit      int
	ActsFor         []string
	// DefaultFrom and DefaultFromName are used by a request without a From address, or without a display name
	// ("" = no default). DefaultFrom must still pass the sender rules when a message uses it.
	DefaultFrom     string
	DefaultFromName string
	// ReplyToMode is a policy.ReplyTo* mode (CreateApp: policy.ReplyToSenderDomains when empty); ReplyToDomains is
	// the list of the policy.ReplyToDomains mode.
	ReplyToMode    string
	ReplyToDomains []string
	// ReputationPaused is set by the reputation gate (read only; AppBySlug fills it).
	ReputationPaused bool
}

func (s *Store) CreateApp(ctx context.Context, a App) (App, error) {
	if a.MaxPriority == 0 {
		a.MaxPriority = 2
	}
	if a.DefaultPriority == 0 {
		a.DefaultPriority = max(2, a.MaxPriority)
	}
	if a.Weight == 0 {
		a.Weight = 1
	}
	if a.HourlyLimit == 0 {
		a.HourlyLimit = 1000
	}
	if a.DailyLimit == 0 {
		a.DailyLimit = 10000
	}
	if a.ActsFor == nil {
		a.ActsFor = []string{}
	}
	if a.ReplyToMode == "" {
		a.ReplyToMode = policy.ReplyToSenderDomains
	}
	if a.ReplyToDomains == nil {
		a.ReplyToDomains = []string{}
	}
	err := s.db.QueryRow(ctx, `INSERT INTO apps (slug, name, max_priority, default_priority, weight, hourly_limit, daily_limit, acts_for,
			default_from, default_from_name, reply_to_mode, reply_to_domains)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12) RETURNING id`,
		a.Slug, a.Name, a.MaxPriority, a.DefaultPriority, a.Weight, a.HourlyLimit, a.DailyLimit, a.ActsFor,
		a.DefaultFrom, a.DefaultFromName, a.ReplyToMode, a.ReplyToDomains).Scan(&a.ID)
	return a, err
}

func (s *Store) AppBySlug(ctx context.Context, slug string) (App, error) {
	var a App
	err := s.db.QueryRow(ctx, `SELECT id, slug, name, max_priority, default_priority, weight, hourly_limit, daily_limit, acts_for,
		default_from, default_from_name, reply_to_mode, reply_to_domains, reputation_paused FROM apps WHERE slug = $1`, slug).
		Scan(&a.ID, &a.Slug, &a.Name, &a.MaxPriority, &a.DefaultPriority, &a.Weight, &a.HourlyLimit, &a.DailyLimit, &a.ActsFor,
			&a.DefaultFrom, &a.DefaultFromName, &a.ReplyToMode, &a.ReplyToDomains, &a.ReputationPaused)
	if errors.Is(err, pgx.ErrNoRows) {
		return a, ErrNotFound
	}
	return a, err
}

// Weights returns every application's scheduling weight by slug.
func (s *Store) Weights(ctx context.Context) (map[string]int, error) {
	rows, err := s.db.Query(ctx, `SELECT slug, weight FROM apps`)
	if err != nil {
		return nil, err
	}
	out := map[string]int{}
	for rows.Next() {
		var slug string
		var w int
		if err := rows.Scan(&slug, &w); err != nil {
			return nil, err
		}
		out[slug] = w
	}
	return out, rows.Err()
}

func (s *Store) AddSenderRule(ctx context.Context, appID uuid.UUID, rule string) error {
	r, err := policy.ParseRule(rule)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(ctx, `INSERT INTO sender_rules (app_id, rule) VALUES ($1, $2) ON CONFLICT DO NOTHING`, appID, r.String())
	return err
}

// SetRulePriorities sets the priorities one of the application's sender rules allows (policy.NormalizePriorities).
func (s *Store) SetRulePriorities(ctx context.Context, appID uuid.UUID, rule string, priorities []int) error {
	ps, err := policy.NormalizePriorities(priorities)
	if err != nil {
		return err
	}
	tag, err := s.db.Exec(ctx, `UPDATE sender_rules SET priorities = $3 WHERE app_id = $1 AND rule = $2`, appID,
		strings.ToLower(strings.TrimSpace(rule)), ps)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// ReserveSender reserves address for appID, taking it from another application that holds it: the admin CLI's
// reserve command, which moves a reservation on purpose. The admin API uses ClaimSender, which refuses that.
func (s *Store) ReserveSender(ctx context.Context, appID uuid.UUID, address string) error {
	a, err := policy.NormalizeAddress(address)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(ctx, `INSERT INTO reserved_senders (address, app_id) VALUES ($1, $2)
		ON CONFLICT (address) DO UPDATE SET app_id = EXCLUDED.app_id`, a, appID)
	return err
}

// SetDomainStatus records a domain's verification state (package domains automates this; admin domain-set sets it by hand).
// A domain set ready by hand becomes check-only: the leader never creates or changes its SES identity or writes a
// record for it.
func (s *Store) SetDomainStatus(ctx context.Context, domain, status, detail string) error {
	_, err := s.db.Exec(ctx, `INSERT INTO domains (domain, status, detail, checked_at, check_only) VALUES ($1,$2,$3,now(),$2 = 'ready')
		ON CONFLICT (domain) DO UPDATE SET status = EXCLUDED.status, detail = EXCLUDED.detail, checked_at = now(),
		check_only = domains.check_only OR EXCLUDED.check_only`,
		strings.ToLower(domain), status, detail)
	return err
}

// CreateToken stores a new token and returns its id and secret. The secret is not stored and cannot be read again.
func (s *Store) CreateToken(ctx context.Context, appID uuid.UUID, mode token.Mode, scopes []string, label string, expires *time.Time) (id, secret string, err error) {
	id, secret, err = token.Generate(mode)
	if err != nil {
		return "", "", err
	}
	if len(scopes) == 0 {
		scopes = []string{"send", "read"}
	}
	_, err = s.db.Exec(ctx, `INSERT INTO tokens (id, app_id, mode, secret_hash, scopes, label, expires_at) VALUES ($1,$2,$3,$4,$5,$6,$7)`,
		id, appID, string(mode), token.Hash(s.pepper, secret), scopes, label, expires)
	if err != nil {
		return "", "", err
	}
	return id, secret, nil
}

func (s *Store) RevokeToken(ctx context.Context, id string) error {
	tag, err := s.db.Exec(ctx, `UPDATE tokens SET revoked_at = now() WHERE id = $1 AND revoked_at IS NULL`, id)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// ---- authentication ----

// Principal is the authenticated caller.
type Principal struct {
	TokenID         string
	AppID           uuid.UUID
	AppSlug         string
	Mode            token.Mode
	Scopes          []string
	MaxPriority     int
	DefaultPriority int
	ActsFor         []string
}

func (p Principal) Has(scope string) bool {
	for _, s := range p.Scopes {
		if s == scope {
			return true
		}
	}
	return false
}

// Authenticate looks a secret up. wantID, when not empty, must equal the token id (SMTP: user name + password).
func (s *Store) Authenticate(ctx context.Context, secret, wantID string) (Principal, error) {
	mode, err := token.ParseSecret(secret)
	if err != nil {
		return Principal{}, ErrUnauthenticated
	}
	var p Principal
	var m string
	var expires, revoked *time.Time
	err = s.db.QueryRow(ctx, `SELECT t.id, t.mode, t.scopes, t.expires_at, t.revoked_at,
			a.id, a.slug, a.max_priority, a.default_priority, a.acts_for
		FROM tokens t JOIN apps a ON a.id = t.app_id WHERE t.secret_hash = $1`, token.Hash(s.pepper, secret)).
		Scan(&p.TokenID, &m, &p.Scopes, &expires, &revoked, &p.AppID, &p.AppSlug, &p.MaxPriority, &p.DefaultPriority, &p.ActsFor)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Principal{}, ErrUnauthenticated
		}
		return Principal{}, err
	}
	p.Mode = token.Mode(m)
	now := time.Now()
	if p.Mode != mode || revoked != nil || (expires != nil && !now.Before(*expires)) {
		return Principal{}, ErrUnauthenticated
	}
	if wantID != "" && !hmac.Equal([]byte(wantID), []byte(p.TokenID)) {
		return Principal{}, ErrUnauthenticated
	}
	// last_used_at at most once a minute per token.
	_, _ = s.db.Exec(ctx, `UPDATE tokens SET last_used_at = now() WHERE id = $1 AND (last_used_at IS NULL OR last_used_at < now() - interval '1 minute')`, p.TokenID)
	return p, nil
}

// SenderPolicy returns the sending policy of an application (by slug): its rules, the reserved addresses, the ready
// domains, its default sender and its Reply-To policy. An unknown application gets no rules and no Reply-To.
func (s *Store) SenderPolicy(ctx context.Context, appSlug string) (policy.Sender, error) {
	pol := policy.Sender{App: appSlug, Reserved: map[string]string{}, ReplyToMode: policy.ReplyToNone}
	err := s.db.QueryRow(ctx, `SELECT default_from, default_from_name, reply_to_mode, reply_to_domains FROM apps WHERE slug = $1`,
		appSlug).Scan(&pol.DefaultFrom, &pol.DefaultFromName, &pol.ReplyToMode, &pol.ReplyToDomains)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return pol, err
	}
	rows, err := s.db.Query(ctx, `SELECT r.rule, r.priorities FROM sender_rules r JOIN apps a ON a.id = r.app_id WHERE a.slug = $1`, appSlug)
	if err != nil {
		return pol, err
	}
	for rows.Next() {
		var raw string
		var prios []int
		if err := rows.Scan(&raw, &prios); err != nil {
			return pol, err
		}
		r, err := policy.ParseRule(raw)
		if err != nil {
			return pol, fmt.Errorf("store: bad stored rule %q: %w", raw, err)
		}
		r.Priorities = prios
		pol.Rules = append(pol.Rules, r)
	}
	if err := rows.Err(); err != nil {
		return pol, err
	}
	rows, err = s.db.Query(ctx, `SELECT r.address, a.slug FROM reserved_senders r JOIN apps a ON a.id = r.app_id`)
	if err != nil {
		return pol, err
	}
	for rows.Next() {
		var addr, owner string
		if err := rows.Scan(&addr, &owner); err != nil {
			return pol, err
		}
		pol.Reserved[addr] = owner
	}
	if err := rows.Err(); err != nil {
		return pol, err
	}
	ready := map[string]bool{}
	rows, err = s.db.Query(ctx, `SELECT domain FROM domains WHERE status = 'ready'`)
	if err != nil {
		return pol, err
	}
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			return pol, err
		}
		ready[d] = true
	}
	pol.Ready = func(d string) bool { return ready[d] }
	return pol, rows.Err()
}

// ---- suppressions ----

func (s *Store) addressHash(addr string) []byte {
	m := hmac.New(sha256.New, s.pepper)
	m.Write([]byte("address:" + strings.ToLower(strings.TrimSpace(addr))))
	return m.Sum(nil)
}

// Mask returns "v***@example.com".
func Mask(addr string) string {
	local, domain, ok := strings.Cut(strings.ToLower(addr), "@")
	if !ok || local == "" {
		return "***"
	}
	return local[:1] + "***@" + domain
}

// Suppress adds an address for one sender domain. expires nil = permanent.
func (s *Store) Suppress(ctx context.Context, addr, senderDomain, reason string, expires *time.Time) error {
	_, err := s.db.Exec(ctx, `INSERT INTO suppressions (address_hash, sender_domain, masked, reason, expires_at) VALUES ($1,$2,$3,$4,$5)
		ON CONFLICT (address_hash, sender_domain) DO UPDATE SET reason = EXCLUDED.reason, expires_at = EXCLUDED.expires_at,
			last_at = now()`,
		s.addressHash(addr), strings.ToLower(senderDomain), Mask(addr), reason, expires)
	return err
}

func (s *Store) suppressed(ctx context.Context, q querier, addrs []string, senderDomain string) (map[string]bool, error) {
	hashes := make([][]byte, len(addrs))
	byHash := map[string]string{}
	for i, a := range addrs {
		hashes[i] = s.addressHash(a)
		byHash[string(hashes[i])] = a
	}
	rows, err := q.Query(ctx, `SELECT address_hash FROM suppressions WHERE sender_domain = $1 AND address_hash = ANY($2)
		AND (expires_at IS NULL OR expires_at > now())`, senderDomain, hashes)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var h []byte
		if err := rows.Scan(&h); err != nil {
			return nil, err
		}
		out[byHash[string(h)]] = true
	}
	return out, rows.Err()
}

type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// ---- ACME state (sealed by the caller) ----

// AccountKey returns the sealed ACME account key, or ErrNotFound.
func (s *Store) AccountKey(ctx context.Context) ([]byte, error) {
	var k []byte
	err := s.db.QueryRow(ctx, `SELECT key_sealed FROM acme_account WHERE id = 1`).Scan(&k)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return k, err
}

// SaveAccountKey stores the sealed account key unless one exists (two replicas racing keep the first).
func (s *Store) SaveAccountKey(ctx context.Context, sealed []byte) error {
	_, err := s.db.Exec(ctx, `INSERT INTO acme_account (id, key_sealed) VALUES (1, $1) ON CONFLICT (id) DO NOTHING`, sealed)
	return err
}

// Cert returns the stored certificate of domain (chain PEM, sealed key, expiry), or ErrNotFound.
func (s *Store) Cert(ctx context.Context, domain string) ([]byte, []byte, time.Time, error) {
	var certPEM, key []byte
	var notAfter time.Time
	err := s.db.QueryRow(ctx, `SELECT cert_pem, key_sealed, not_after FROM acme_certs WHERE domain = $1`, domain).
		Scan(&certPEM, &key, &notAfter)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, time.Time{}, ErrNotFound
	}
	return certPEM, key, notAfter, err
}

func (s *Store) SaveCert(ctx context.Context, domain string, certPEM, sealedKey []byte, notAfter time.Time) error {
	_, err := s.db.Exec(ctx, `INSERT INTO acme_certs (domain, cert_pem, key_sealed, not_after) VALUES ($1,$2,$3,$4)
		ON CONFLICT (domain) DO UPDATE SET cert_pem = EXCLUDED.cert_pem, key_sealed = EXCLUDED.key_sealed,
		not_after = EXCLUDED.not_after, updated_at = now()`, domain, certPEM, sealedKey, notAfter)
	return err
}

// Unsuppress removes addr from the suppression list for appSlug's sender domains that no other application sends
// from (a shared domain's suppression is not one application's to lift), and only for bounce entries: a complaint
// (the recipient marked the mail as spam) is lifted only by an operator (admin unsuppress). It returns how many entries
// were removed.
func (s *Store) Unsuppress(ctx context.Context, appSlug, addr string) (int, error) {
	tag, err := s.db.Exec(ctx, `DELETE FROM suppressions WHERE address_hash = $1 AND reason IN ('bounce', 'transient')
		AND sender_domain IN (`+ownSenderDomains+`)`,
		s.addressHash(addr), appSlug)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

// ownSenderDomains selects the sender domains of the application whose slug is $2 that no other application has a
// sender rule for. Unsuppress and Suppressions share it, so an application reads exactly the entries it may lift
// (complaints aside) and nothing of a shared domain or of another application.
const ownSenderDomains = `
	SELECT split_part(r.rule, '@', 2) FROM sender_rules r JOIN apps a ON a.id = r.app_id WHERE a.slug = $2
	EXCEPT
	SELECT split_part(r.rule, '@', 2) FROM sender_rules r JOIN apps a ON a.id = r.app_id WHERE a.slug <> $2`

// Suppressions returns addr's suppression entries for appSlug's own sender domains (ownSenderDomains), sorted by
// domain, with SenderDomain, Reason, CreatedAt and ExpiresAt set. An expired temporary entry is left out, as sending
// ignores it. Not suppressed is an empty list.
func (s *Store) Suppressions(ctx context.Context, appSlug, addr string) ([]Suppression, error) {
	rows, err := s.db.Query(ctx, `SELECT sender_domain, reason, created_at, expires_at FROM suppressions
		WHERE address_hash = $1 AND (expires_at IS NULL OR expires_at > now())
		AND sender_domain IN (`+ownSenderDomains+`)
		ORDER BY sender_domain`,
		s.addressHash(addr), appSlug)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Suppression{}
	for rows.Next() {
		var e Suppression
		if err := rows.Scan(&e.SenderDomain, &e.Reason, &e.CreatedAt, &e.ExpiresAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// UnsuppressAny is the operator's path (openoutbox admin unsuppress): every entry of addr for senderDomain, complaints
// included.
func (s *Store) UnsuppressAny(ctx context.Context, addr, senderDomain string) (int, error) {
	tag, err := s.db.Exec(ctx, `DELETE FROM suppressions WHERE address_hash = $1 AND sender_domain = $2`,
		s.addressHash(addr), strings.ToLower(senderDomain))
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

// PermanentlySuppressed reports whether addr has a permanent suppression (hard bounce, complaint, manual without an
// end) for senderDomain. The relay refuses such a recipient at RCPT TO; transient entries do not stop human mail.
func (s *Store) PermanentlySuppressed(ctx context.Context, addr, senderDomain string) (bool, error) {
	var ok bool
	err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM suppressions WHERE sender_domain = $1 AND address_hash = $2
		AND expires_at IS NULL)`, senderDomain, s.addressHash(addr)).Scan(&ok)
	return ok, err
}

// TakeTokens takes n tokens from the shared bucket name, which refills at rate per second up to rate (one second's
// worth). Like the sender's limiter, a take of more than the burst only needs a full bucket and leaves a debt, so a
// large message is not starved and the next ones wait. It never blocks: false means "not now". A clock that was set back
// counts as time passed, so that nobody waits until it has caught up.
func (s *Store) TakeTokens(ctx context.Context, name string, n int, rate float64) (bool, error) {
	tag, err := s.db.Exec(ctx, `WITH b AS (
			SELECT least($3::float8, tokens + abs(extract(epoch FROM clock_timestamp() - updated_at)) * $3::float8) AS avail
			FROM rate_buckets WHERE name = $1 FOR UPDATE)
		UPDATE rate_buckets SET tokens = b.avail - $2::float8, updated_at = clock_timestamp()
		FROM b WHERE name = $1 AND b.avail >= least($2::float8, $3::float8)`, name, n, rate)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}
