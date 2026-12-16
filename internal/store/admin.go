package store

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kodbrew/openoutbox/internal/policy"
)

// Reads and changes for the admin API. The changes the admin CLI also makes (CreateApp, AddSenderRule, CreateToken …)
// are the same functions in store.go; only what the CLI has no command for is here.

// AppInfo is an application with its sending rules, reserved addresses and reputation state.
type AppInfo struct {
	App
	SenderZones          []string
	Rules                []string
	Reserved             []string
	ReputationReason     string
	ReputationPausedAt   *time.Time
	ReputationAutoResume *time.Time
	// ReputationSnapshot is what the gate saw when it stopped the application; nil when it is not stopped, or was
	// stopped before snapshots were kept.
	ReputationSnapshot *ReputationSnapshot
	CreatedAt          time.Time
	// Overlaps are the rules of this application that match an address reserved for another one, and the rules of
	// other applications that match an address reserved for this one: in both, the reservation wins.
	Overlaps []policy.Overlap
	// DefaultFromIssue says why the sender rules no longer allow the default From ("sender_not_allowed" or
	// "sender_reserved"); "" when they do, or there is none. A request relying on it is refused then.
	DefaultFromIssue string
	// RulePriorities are the priorities each sender rule allows (rule → sorted priorities).
	RulePriorities map[string][]int
}

const appInfoCols = `a.id, a.slug, a.name, a.max_priority, a.default_priority, a.weight, a.hourly_limit, a.daily_limit,
	a.acts_for, a.default_from, a.default_from_name, a.reply_to_mode, a.reply_to_domains, a.reputation_paused, a.sender_zones, a.reputation_reason, a.reputation_paused_at,
	a.reputation_auto_resumed_at, a.reputation_snapshot, a.created_at,
	coalesce((SELECT array_agg(r.rule ORDER BY r.rule) FROM sender_rules r WHERE r.app_id = a.id), '{}'),
	coalesce((SELECT array_agg(v.address ORDER BY v.address) FROM reserved_senders v WHERE v.app_id = a.id), '{}'),
	coalesce((SELECT jsonb_object_agg(r.rule, (SELECT jsonb_agg(p ORDER BY p) FROM unnest(r.priorities) p))
		FROM sender_rules r WHERE r.app_id = a.id), '{}')`

func scanAppInfo(r pgx.Row) (AppInfo, error) {
	var a AppInfo
	err := r.Scan(&a.ID, &a.Slug, &a.Name, &a.MaxPriority, &a.DefaultPriority, &a.Weight, &a.HourlyLimit, &a.DailyLimit,
		&a.ActsFor, &a.DefaultFrom, &a.DefaultFromName, &a.ReplyToMode, &a.ReplyToDomains, &a.ReputationPaused, &a.SenderZones, &a.ReputationReason, &a.ReputationPausedAt,
		&a.ReputationAutoResume, &a.ReputationSnapshot, &a.CreatedAt, &a.Rules, &a.Reserved, &a.RulePriorities)
	if errors.Is(err, pgx.ErrNoRows) {
		return a, ErrNotFound
	}
	return a, err
}

// ListApps returns every application, by slug.
func (s *Store) ListApps(ctx context.Context) ([]AppInfo, error) {
	rows, err := s.db.Query(ctx, `SELECT `+appInfoCols+` FROM apps a ORDER BY a.slug`)
	if err != nil {
		return nil, err
	}
	apps, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (AppInfo, error) { return scanAppInfo(r) })
	if err != nil {
		return nil, err
	}
	rules, reserved, err := s.senderMaps(ctx)
	if err != nil {
		return nil, err
	}
	ov := policy.Overlaps(rules, reserved)
	for i := range apps {
		apps[i].Overlaps = overlapsOf(ov, apps[i].Slug)
		apps[i].DefaultFromIssue = defaultFromIssue(apps[i], rules, reserved)
	}
	return apps, nil
}

// AppInfoBySlug returns one application.
func (s *Store) AppInfoBySlug(ctx context.Context, slug string) (AppInfo, error) {
	a, err := scanAppInfo(s.db.QueryRow(ctx, `SELECT `+appInfoCols+` FROM apps a WHERE a.slug = $1`, slug))
	if err != nil {
		return a, err
	}
	rules, reserved, err := s.senderMaps(ctx)
	if err != nil {
		return a, err
	}
	a.Overlaps = overlapsOf(policy.Overlaps(rules, reserved), slug)
	a.DefaultFromIssue = defaultFromIssue(a, rules, reserved)
	return a, nil
}

// defaultFromIssue is why a's sender rules no longer allow its default From, "" when they do (or it has none).
func defaultFromIssue(a AppInfo, rules map[string][]policy.Rule, reserved map[string]string) string {
	if a.DefaultFrom == "" {
		return ""
	}
	switch err := (policy.Sender{App: a.Slug, Rules: rules[a.Slug], Reserved: reserved}).Allows(a.DefaultFrom); {
	case err == nil:
		return ""
	case errors.Is(err, policy.ErrSenderReserved):
		return "sender_reserved"
	default:
		return "sender_not_allowed"
	}
}

func overlapsOf(all []policy.Overlap, slug string) []policy.Overlap {
	out := []policy.Overlap{}
	for _, o := range all {
		if o.App == slug || o.Owner == slug {
			out = append(out, o)
		}
	}
	return out
}

// SenderOverlaps lists every sender rule (exact, domain or prefix) that matches an address reserved for another
// application. Such a rule does not allow that address; the panel shows these so nobody is surprised.
func (s *Store) SenderOverlaps(ctx context.Context) ([]policy.Overlap, error) {
	rules, reserved, err := s.senderMaps(ctx)
	if err != nil {
		return nil, err
	}
	return policy.Overlaps(rules, reserved), nil
}

// senderMaps reads every application's sender rules (by slug) and every reserved address (address → owner slug).
func (s *Store) senderMaps(ctx context.Context) (map[string][]policy.Rule, map[string]string, error) {
	rules := map[string][]policy.Rule{}
	rows, err := s.db.Query(ctx, `SELECT a.slug, r.rule FROM sender_rules r JOIN apps a ON a.id = r.app_id`)
	if err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var slug, raw string
		if err := rows.Scan(&slug, &raw); err != nil {
			rows.Close()
			return nil, nil, err
		}
		if r, err := policy.ParseRule(raw); err == nil {
			rules[slug] = append(rules[slug], r)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	reserved := map[string]string{}
	rows, err = s.db.Query(ctx, `SELECT v.address, a.slug FROM reserved_senders v JOIN apps a ON a.id = v.app_id`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var addr, slug string
		if err := rows.Scan(&addr, &slug); err != nil {
			return nil, nil, err
		}
		reserved[addr] = slug
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	return rules, reserved, nil
}

// ReservedOwner returns the slug of the application address is reserved for, or "" when it is not reserved.
func (s *Store) ReservedOwner(ctx context.Context, address string) (string, error) {
	a, err := policy.NormalizeAddress(address)
	if err != nil {
		return "", err
	}
	var owner string
	err = s.db.QueryRow(ctx, `SELECT a.slug FROM reserved_senders v JOIN apps a ON a.id = v.app_id WHERE v.address = $1`, a).Scan(&owner)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return owner, err
}

// LockSenderAddress takes a transaction-scoped lock on a sender address (call it inside InTx, before reading the
// address's reservation). The admin API's reserve and exact-rule paths both take it, so a rule check never passes on a
// reservation another transaction is about to commit.
func (s *Store) LockSenderAddress(ctx context.Context, address string) error {
	a, err := policy.NormalizeAddress(address)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('openoutbox:sender_address:' || $1, 0))`, a)
	return err
}

// ClaimSender reserves address for appID unless another application holds it, and returns that application's slug
// then ("" when the address is now, or already was, appID's). Unlike ReserveSender it never moves a reservation: two
// concurrent claims cannot both win, as the insert does nothing on a conflict and the owner is read after it. Call it
// inside InTx; it takes LockSenderAddress.
func (s *Store) ClaimSender(ctx context.Context, appID uuid.UUID, address string) (string, error) {
	a, err := policy.NormalizeAddress(address)
	if err != nil {
		return "", err
	}
	if err := s.LockSenderAddress(ctx, a); err != nil {
		return "", err
	}
	tag, err := s.db.Exec(ctx, `INSERT INTO reserved_senders (address, app_id) VALUES ($1, $2) ON CONFLICT (address) DO NOTHING`,
		a, appID)
	if err != nil || tag.RowsAffected() == 1 {
		return "", err
	}
	var owner string
	var mine bool
	err = s.db.QueryRow(ctx, `SELECT a.slug, v.app_id = $2 FROM reserved_senders v JOIN apps a ON a.id = v.app_id
		WHERE v.address = $1`, a, appID).Scan(&owner, &mine)
	if err != nil || mine {
		return "", err
	}
	return owner, nil
}

// UpdateApp changes an application's name, priorities, weight, limits, acts-for list, default sender and Reply-To
// policy (by slug). An empty ReplyToMode keeps the current one.
func (s *Store) UpdateApp(ctx context.Context, a App) error {
	if a.ActsFor == nil {
		a.ActsFor = []string{}
	}
	if a.ReplyToDomains == nil {
		a.ReplyToDomains = []string{}
	}
	tag, err := s.db.Exec(ctx, `UPDATE apps SET name = $2, max_priority = $3, default_priority = $4, weight = $5,
		hourly_limit = $6, daily_limit = $7, acts_for = $8, default_from = $9, default_from_name = $10,
		reply_to_mode = coalesce(NULLIF($11, ''), reply_to_mode),
		reply_to_domains = CASE WHEN $11 = '' THEN reply_to_domains ELSE $12 END WHERE slug = $1`,
		a.Slug, a.Name, a.MaxPriority, a.DefaultPriority, a.Weight, a.HourlyLimit, a.DailyLimit, a.ActsFor,
		a.DefaultFrom, a.DefaultFromName, a.ReplyToMode, a.ReplyToDomains)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// RemoveSenderRule deletes one of the application's sender rules.
func (s *Store) RemoveSenderRule(ctx context.Context, appID uuid.UUID, rule string) error {
	tag, err := s.db.Exec(ctx, `DELETE FROM sender_rules WHERE app_id = $1 AND rule = $2`, appID, strings.ToLower(strings.TrimSpace(rule)))
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// UnreserveSender releases an address reserved for the application.
func (s *Store) UnreserveSender(ctx context.Context, appID uuid.UUID, address string) error {
	a, err := policy.NormalizeAddress(address)
	if err != nil {
		return err
	}
	tag, err := s.db.Exec(ctx, `DELETE FROM reserved_senders WHERE app_id = $1 AND address = $2`, appID, a)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// ---- tokens ----

// TokenInfo is a token without its secret (only an HMAC of it is stored).
type TokenInfo struct {
	ID         string
	App        string
	Mode       string
	Scopes     []string
	Label      string
	CreatedAt  time.Time
	LastUsedAt *time.Time
	ExpiresAt  *time.Time
	RevokedAt  *time.Time
}

const tokenCols = `t.id, a.slug, t.mode, t.scopes, t.label, t.created_at, t.last_used_at, t.expires_at, t.revoked_at`

func scanToken(r pgx.Row) (TokenInfo, error) {
	var t TokenInfo
	err := r.Scan(&t.ID, &t.App, &t.Mode, &t.Scopes, &t.Label, &t.CreatedAt, &t.LastUsedAt, &t.ExpiresAt, &t.RevokedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return t, ErrNotFound
	}
	return t, err
}

// ListTokens returns the tokens of one application (appSlug) or of all, newest first.
func (s *Store) ListTokens(ctx context.Context, appSlug string) ([]TokenInfo, error) {
	rows, err := s.db.Query(ctx, `SELECT `+tokenCols+` FROM tokens t JOIN apps a ON a.id = t.app_id
		WHERE $1 = '' OR a.slug = $1 ORDER BY t.created_at DESC, t.id`, appSlug)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (TokenInfo, error) { return scanToken(r) })
}

// TokenByID returns one token.
func (s *Store) TokenByID(ctx context.Context, id string) (TokenInfo, error) {
	return scanToken(s.db.QueryRow(ctx, `SELECT `+tokenCols+` FROM tokens t JOIN apps a ON a.id = t.app_id WHERE t.id = $1`, id))
}

// ---- feedback: suppressions, bounces, complaints ----

// Suppression is a suppression row as the panel shows it (the masked address; the address itself is not stored).
type Suppression struct {
	SenderDomain string
	Masked       string
	Reason       string
	CreatedAt    time.Time
	LastAt       *time.Time
	ExpiresAt    *time.Time
}

// SuppressionFilter selects suppressions. Address, when set, is matched exactly through its HMAC.
type SuppressionFilter struct {
	Domain  string
	Reason  string
	Address string
	Offset  int
	Limit   int
}

// ListSuppressions returns matching suppressions (newest first) and how many match in all.
func (s *Store) ListSuppressions(ctx context.Context, f SuppressionFilter) ([]Suppression, int, error) {
	var hash []byte
	if f.Address != "" {
		hash = s.addressHash(f.Address)
	}
	const where = `($1 = '' OR sender_domain = $1) AND ($2 = '' OR reason = $2) AND ($3::bytea IS NULL OR address_hash = $3)`
	var total int
	if err := s.db.QueryRow(ctx, `SELECT count(*) FROM suppressions WHERE `+where, strings.ToLower(f.Domain), f.Reason, hash).
		Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.Query(ctx, `SELECT sender_domain, masked, reason, created_at, last_at, expires_at FROM suppressions
		WHERE `+where+` ORDER BY coalesce(last_at, created_at) DESC, sender_domain, masked OFFSET $4 LIMIT $5`,
		strings.ToLower(f.Domain), f.Reason, hash, f.Offset, f.Limit)
	if err != nil {
		return nil, 0, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Suppression, error) {
		var x Suppression
		err := r.Scan(&x.SenderDomain, &x.Masked, &x.Reason, &x.CreatedAt, &x.LastAt, &x.ExpiresAt)
		return x, err
	})
	return out, total, err
}

// DomainFeedback is one sender domain's suppressions (by reason) and its bounce / complaint events in the window.
type DomainFeedback struct {
	SenderDomain string
	Suppressions map[string]int
	Bounces      int
	Complaints   int
}

// FeedbackSummary counts suppressions and recent bounce / complaint events per sender domain.
func (s *Store) FeedbackSummary(ctx context.Context, since time.Time) ([]DomainFeedback, error) {
	rows, err := s.db.Query(ctx, `
		SELECT sender_domain, reason, count(*), 0, 0 FROM suppressions GROUP BY sender_domain, reason
		UNION ALL
		SELECT lower(split_part(m.from_addr, '@', 2)), '', 0,
			count(*) FILTER (WHERE e.type = 'bounced'), count(*) FILTER (WHERE e.type = 'complained')
		FROM events e JOIN messages m ON m.id = e.message_id
		WHERE e.type IN ('bounced', 'complained') AND e.occurred_at >= $1
		GROUP BY 1`, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	by := map[string]*DomainFeedback{}
	var order []string
	for rows.Next() {
		var d, reason string
		var n, b, c int
		if err := rows.Scan(&d, &reason, &n, &b, &c); err != nil {
			return nil, err
		}
		f := by[d]
		if f == nil {
			f = &DomainFeedback{SenderDomain: d, Suppressions: map[string]int{}}
			by[d] = f
			order = append(order, d)
		}
		if reason != "" {
			f.Suppressions[reason] += n
		}
		f.Bounces += b
		f.Complaints += c
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]DomainFeedback, 0, len(order))
	for _, d := range order {
		out = append(out, *by[d])
	}
	return out, nil
}

// FeedbackEvent is a bounce or complaint event with its message's application and sender domain.
type FeedbackEvent struct {
	ID           int64
	MessageID    uuid.UUID
	App          string
	SenderDomain string
	Type         string
	Detail       string
	OccurredAt   time.Time
}

// FeedbackEventFilter selects bounce / complaint events.
type FeedbackEventFilter struct {
	Domain   string // sender domain
	Type     string // bounced or complained; "" both
	From, To time.Time
	Offset   int
	Limit    int
}

// ListFeedbackEvents returns bounce / complaint events, newest first.
func (s *Store) ListFeedbackEvents(ctx context.Context, f FeedbackEventFilter) ([]FeedbackEvent, error) {
	var from, to *time.Time
	if !f.From.IsZero() {
		from = &f.From
	}
	if !f.To.IsZero() {
		to = &f.To
	}
	rows, err := s.db.Query(ctx, `SELECT e.id, e.message_id, a.slug, lower(split_part(m.from_addr, '@', 2)), e.type, e.detail,
			e.occurred_at
		FROM events e JOIN messages m ON m.id = e.message_id JOIN apps a ON a.id = m.for_app_id
		WHERE e.type IN ('bounced', 'complained') AND ($1 = '' OR e.type = $1)
			AND ($2 = '' OR lower(split_part(m.from_addr, '@', 2)) = $2)
			AND ($3::timestamptz IS NULL OR e.occurred_at >= $3) AND ($4::timestamptz IS NULL OR e.occurred_at < $4)
		ORDER BY e.id DESC OFFSET $5 LIMIT $6`, f.Type, strings.ToLower(f.Domain), from, to, f.Offset, f.Limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (FeedbackEvent, error) {
		var e FeedbackEvent
		err := r.Scan(&e.ID, &e.MessageID, &e.App, &e.SenderDomain, &e.Type, &e.Detail, &e.OccurredAt)
		return e, err
	})
}

// ---- reputation (read only) ----

// AppReputation is an application's 24-hour live sending sample and its stop state, read without changing anything
// (Reputation, run by the leader, is what stops and resumes).
type AppReputation struct {
	AppRate
	Reason        string
	PausedAt      *time.Time
	AutoResumedAt *time.Time
	Snapshot      *ReputationSnapshot // the rates at the stop (nil: not stopped, or stopped before snapshots)
}

// ReputationRates returns every application's last-24-hour rates (live mail, as the leader's check counts them).
func (s *Store) ReputationRates(ctx context.Context) ([]AppReputation, error) {
	rows, err := s.db.Query(ctx, `SELECT a.slug, a.reputation_paused, a.reputation_reason, a.reputation_paused_at,
			a.reputation_auto_resumed_at, a.reputation_snapshot, `+rateCounts+`
		FROM apps a LEFT JOIN messages m ON m.for_app_id = a.id AND `+rateSample+`
		GROUP BY a.slug, a.reputation_paused, a.reputation_reason, a.reputation_paused_at, a.reputation_auto_resumed_at,
			a.reputation_snapshot
		ORDER BY a.slug`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (AppReputation, error) {
		var x AppReputation
		err := r.Scan(&x.App, &x.Paused, &x.Reason, &x.PausedAt, &x.AutoResumedAt, &x.Snapshot, &x.Sent, &x.Bounced, &x.Complained)
		return x, err
	})
}

// DomainRates returns the reputation sample of mail from one sender domain (the From address's domain), counted as the
// gate counts an application's: live mail sent in the last ReputationWindow. App is empty. The gate judges
// applications, not domains; these are for the panel.
func (s *Store) DomainRates(ctx context.Context, domain string) (AppRate, error) {
	var r AppRate
	err := s.db.QueryRow(ctx, `SELECT `+rateCounts+` FROM messages m
		WHERE `+rateSample+` AND lower(split_part(m.from_addr, '@', 2)) = $1`, strings.ToLower(domain)).
		Scan(&r.Sent, &r.Bounced, &r.Complained)
	return r, err
}
