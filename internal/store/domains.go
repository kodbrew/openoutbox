package store

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/kodbrew/openoutbox/internal/policy"
)

// Domain statuses.
const (
	DomainPending   = "pending"
	DomainVerifying = "verifying"
	DomainReady     = "ready"
	DomainBroken    = "broken"
	DomainExternal  = "external"
)

// DNS modes (domains.dns_mode): who publishes the domain's records. "" = not decided yet.
const (
	DNSAuto   = "auto"   // the leader writes them on Cloudflare
	DNSManual = "manual" // the operator publishes them; the leader checks them
)

var (
	ErrZoneNotAllowed = errors.New("store: domain outside the application's sender zones")
)

type Domain struct {
	Domain     string
	Status     string
	Detail     string
	DKIMTokens []string
	CheckedAt  *time.Time
	ReadySince *time.Time
	DNSMode    string // DNSAuto, DNSManual or "" (decided at the next check)
	// MailFrom is the SES identity's MAIL FROM domain as the last check read it: nil before the identity was read
	// (send.<domain> is expected), "" when the identity has no custom MAIL FROM.
	MailFrom *string
	// IdentityOrigin says who made the SES identity: IdentityCreated (OpenOutbox), IdentityExisting (it existed at the
	// domain's first check) or "" (not read yet). A manual domain's existing identity is never changed.
	IdentityOrigin string
	// MailFromLabel is the MAIL FROM setting: the custom MAIL FROM domain is <label>.<domain> (default send), none when
	// it is "". The provisioner applies it to identities it manages; MailFrom is what the identity really has.
	MailFromLabel string
	// MailFromStatus is the SES state of the identity's custom MAIL FROM as the last check read it (MailFrom*
	// constants; "" when it has none or it was not read). It is shown only: SES sends with its own MAIL FROM domain
	// until the custom one succeeds, so it never holds a domain back.
	MailFromStatus string
	// MailFromConflict lists the records at the MAIL FROM name OpenOutbox does not own ("MX mx.example.net; TXT
	// "v=spf1 ..."), as the last check found them; "" when there are none. OpenOutbox writes no MAIL FROM record
	// next to them.
	MailFromConflict string
	// Purpose is what the domain sends, as an admin said it (Purpose* constants; "" when not said). A hint only.
	Purpose string
	// CheckOnly: the leader only checks the domain; it never creates or changes its SES identity or writes a record
	// for it, and readiness follows SES. Domains that were ready before the release with the admin UI have it.
	CheckOnly bool
	// DKIMOrigin and DKIMZone are the identity's SigningAttributesOrigin and SigningHostedZone as the last check read
	// them: the DKIM CNAMEs point into DKIMZone; with DKIMOrigin "EXTERNAL" (BYODKIM) DKIMTokens holds the selector.
	DKIMOrigin string
	DKIMZone   string
}

// Domain purposes (domains.purpose).
const (
	PurposeTransactional = "transactional"
	PurposeMarketing     = "marketing"
	PurposeMixed         = "mixed"
)

// Purposes are the purposes an admin may give a domain ("" clears it).
var Purposes = []string{PurposeTransactional, PurposeMarketing, PurposeMixed}

// SES states of a custom MAIL FROM (domains.mail_from_status).
const (
	MailFromPending          = "pending"
	MailFromSuccess          = "success"
	MailFromFailed           = "failed" // SES stopped checking (72 hours); the setup has to be started again
	MailFromTemporaryFailure = "temporary_failure"
)

// SES identity origins (domains.identity_origin).
const (
	IdentityCreated  = "created"
	IdentityExisting = "existing"
	IdentityParent   = "parent" // no identity of its own: it sends under a verified parent domain's identity
)

type SenderView struct {
	Address string
	Domain
}

// AllowZone lets an application register senders in zone (and its subdomains).
func (s *Store) AllowZone(ctx context.Context, appSlug, zone string) error {
	zone = strings.ToLower(strings.TrimSpace(zone))
	if policy.DomainOf("x@"+zone) == "" {
		return policy.ErrInvalidAddress
	}
	tag, err := s.db.Exec(ctx, `UPDATE apps SET sender_zones = array_append(sender_zones, $2)
		WHERE slug = $1 AND NOT ($2 = ANY(sender_zones))`, appSlug, zone)
	if err == nil && tag.RowsAffected() == 0 {
		if _, err := s.AppBySlug(ctx, appSlug); err != nil {
			return err
		}
	}
	return err
}

func inZones(domain string, zones []string) bool {
	for _, z := range zones {
		if domain == z || strings.HasSuffix(domain, "."+z) {
			return true
		}
	}
	return false
}

// RegisterSender records that appSlug may send from address (an exact sender rule) and queues the domain for setup.
// The domain must be in the application's sender zones and the address not reserved for another application.
func (s *Store) RegisterSender(ctx context.Context, appSlug, address string) (SenderView, error) {
	a, err := policy.NormalizeAddress(address)
	if err != nil {
		return SenderView{}, err
	}
	domain := policy.DomainOf(a)
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return SenderView{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	// The same address lock as LockSenderAddress, so a concurrent admin reserve cannot slip in between the owner
	// check and the insert below.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('openoutbox:sender_address:' || $1, 0))`, a); err != nil {
		return SenderView{}, err
	}
	var appID string
	var zones []string
	if err := tx.QueryRow(ctx, `SELECT id, sender_zones FROM apps WHERE slug = $1`, appSlug).Scan(&appID, &zones); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return SenderView{}, ErrNotFound
		}
		return SenderView{}, err
	}
	if !inZones(domain, zones) {
		return SenderView{}, ErrZoneNotAllowed
	}
	var owner string
	err = tx.QueryRow(ctx, `SELECT a.slug FROM reserved_senders r JOIN apps a ON a.id = r.app_id WHERE r.address = $1`, a).Scan(&owner)
	if err == nil && owner != appSlug {
		return SenderView{}, policy.ErrSenderReserved
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return SenderView{}, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO sender_rules (app_id, rule) VALUES ($1, $2) ON CONFLICT DO NOTHING`, appID, a); err != nil {
		return SenderView{}, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO domains (domain, status, next_check_at) VALUES ($1, 'pending', now()) ON CONFLICT (domain) DO NOTHING`, domain); err != nil {
		return SenderView{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return SenderView{}, err
	}
	return s.GetSender(ctx, appSlug, a)
}

const domainCols = `d.domain, d.status, d.detail, d.dkim_tokens, d.checked_at, d.ready_since, coalesce(d.dns_mode, ''),
	d.mail_from, coalesce(d.identity_origin, ''), d.mail_from_label, d.mail_from_status,
	d.mail_from_conflict, d.purpose, d.check_only, d.dkim_origin, d.dkim_zone`

func domainDest(d *Domain) []any {
	return []any{&d.Domain, &d.Status, &d.Detail, &d.DKIMTokens, &d.CheckedAt, &d.ReadySince, &d.DNSMode, &d.MailFrom,
		&d.IdentityOrigin, &d.MailFromLabel, &d.MailFromStatus, &d.MailFromConflict, &d.Purpose,
		&d.CheckOnly, &d.DKIMOrigin, &d.DKIMZone}
}

func scanDomain(row pgx.Row, d *Domain) error {
	return row.Scan(domainDest(d)...)
}

// DomainByName returns one domain.
func (s *Store) DomainByName(ctx context.Context, domain string) (Domain, error) {
	var d Domain
	err := scanDomain(s.db.QueryRow(ctx, `SELECT `+domainCols+` FROM domains d WHERE d.domain = $1`, strings.ToLower(domain)), &d)
	if errors.Is(err, pgx.ErrNoRows) {
		return d, ErrNotFound
	}
	return d, err
}

// SetDomainPurpose records what the domain sends (one of Purposes, or "" for not said).
func (s *Store) SetDomainPurpose(ctx context.Context, domain, purpose string) error {
	tag, err := s.db.Exec(ctx, `UPDATE domains SET purpose = $2 WHERE domain = $1`, strings.ToLower(domain), purpose)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// ListDomains returns every domain, by name.
func (s *Store) ListDomains(ctx context.Context) ([]Domain, error) {
	rows, err := s.db.Query(ctx, `SELECT `+domainCols+` FROM domains d ORDER BY d.domain`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Domain{}
	for rows.Next() {
		var d Domain
		if err := scanDomain(rows, &d); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// GetSender returns one of the application's registered senders with its domain state.
func (s *Store) GetSender(ctx context.Context, appSlug, address string) (SenderView, error) {
	a, err := policy.NormalizeAddress(address)
	if err != nil {
		return SenderView{}, err
	}
	v := SenderView{Address: a}
	err = scanDomain(s.db.QueryRow(ctx, `SELECT `+domainCols+`
		FROM sender_rules r JOIN apps a ON a.id = r.app_id JOIN domains d ON d.domain = split_part(r.rule, '@', 2)
		WHERE a.slug = $1 AND r.rule = $2`, appSlug, a), &v.Domain)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrNotFound
	}
	return v, err
}

// ListSenders returns the application's exact-address senders (not its domain or prefix rules).
func (s *Store) ListSenders(ctx context.Context, appSlug string) ([]SenderView, error) {
	rows, err := s.db.Query(ctx, `SELECT r.rule, `+domainCols+`
		FROM sender_rules r JOIN apps a ON a.id = r.app_id JOIN domains d ON d.domain = split_part(r.rule, '@', 2)
		WHERE a.slug = $1 AND strpos(r.rule, '*') = 0 ORDER BY r.rule`, appSlug)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SenderView
	for rows.Next() {
		var v SenderView
		if err := rows.Scan(append([]any{&v.Address}, domainDest(&v.Domain)...)...); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// RuleView is one of an application's sender rules with the state of its domain.
type RuleView struct {
	Rule   string // as stored: an address, "*@domain" or "prefix*@domain"
	Domain string
	Status string // a Domain* status; "" when the domain is not registered (no domains row)
	Detail string
}

// SenderRuleViews returns every sender rule of the application (exact, domain and prefix), in byte order of the rule,
// each with its domain's status and detail. Other applications' rules are never read.
func (s *Store) SenderRuleViews(ctx context.Context, appSlug string) ([]RuleView, error) {
	rows, err := s.db.Query(ctx, `SELECT r.rule, split_part(r.rule, '@', 2), coalesce(d.status, ''), coalesce(d.detail, '')
		FROM sender_rules r JOIN apps a ON a.id = r.app_id LEFT JOIN domains d ON d.domain = split_part(r.rule, '@', 2)
		WHERE a.slug = $1 ORDER BY r.rule COLLATE "C"`, appSlug)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RuleView{}
	for rows.Next() {
		var v RuleView
		if err := rows.Scan(&v.Rule, &v.Domain, &v.Status, &v.Detail); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// DueDomains returns the domains whose next check is due.
func (s *Store) DueDomains(ctx context.Context, limit int) ([]Domain, error) {
	rows, err := s.db.Query(ctx, `SELECT `+domainCols+` FROM domains d
		WHERE d.next_check_at <= now() ORDER BY d.next_check_at LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Domain
	for rows.Next() {
		var d Domain
		if err := scanDomain(rows, &d); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// SaveDomainCheck records a check's result (status, detail, DKIM tokens, DNS mode, the identity's MAIL FROM and
// origin) and when to look again.
func (s *Store) SaveDomainCheck(ctx context.Context, d Domain, next time.Duration) error {
	_, err := s.db.Exec(ctx, `UPDATE domains SET status = $2, detail = $3, dkim_tokens = $4, checked_at = now(),
		ready_since = CASE WHEN $2 = 'ready' THEN coalesce(ready_since, now()) ELSE NULL END,
		next_check_at = now() + $5::interval, dns_mode = coalesce(NULLIF($6, ''), dns_mode),
		mail_from = coalesce($7, mail_from), identity_origin = coalesce(NULLIF($8, ''), identity_origin),
		mail_from_status = $9, mail_from_conflict = $10, dkim_origin = $11, dkim_zone = $12 WHERE domain = $1`,
		d.Domain, d.Status, d.Detail, d.DKIMTokens, next.String(), d.DNSMode, d.MailFrom, d.IdentityOrigin, d.MailFromStatus,
		d.MailFromConflict, d.DKIMOrigin, d.DKIMZone)
	return err
}

// SetMailFromStatus records the SES state of the domain's custom MAIL FROM (a retry started: pending) and makes the
// next check due at once.
func (s *Store) SetMailFromStatus(ctx context.Context, domain, status string) error {
	tag, err := s.db.Exec(ctx, `UPDATE domains SET mail_from_status = $2, next_check_at = now() WHERE domain = $1`,
		strings.ToLower(domain), status)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// SetMailFromLabel changes the domain's MAIL FROM setting ("" turns the custom MAIL FROM off). mailFrom, when not nil,
// is what the SES identity has now (the caller applied the setting: SES checks a custom one again, so its state is
// pending); the next check is due at once either way.
func (s *Store) SetMailFromLabel(ctx context.Context, domain, label string, mailFrom *string) error {
	tag, err := s.db.Exec(ctx, `UPDATE domains SET mail_from_label = $2, mail_from = coalesce($3, mail_from),
		mail_from_status = CASE WHEN $3::text IS NULL THEN mail_from_status WHEN $3 = '' THEN '' ELSE 'pending' END,
		next_check_at = now() WHERE domain = $1`, strings.ToLower(domain), label, mailFrom)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}
