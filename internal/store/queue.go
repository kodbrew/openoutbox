package store

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kodbrew/openoutbox/internal/policy"
)

// Message statuses (the messages.status column).
const (
	StatusQueued     = "queued"
	StatusSending    = "sending"
	StatusSent       = "sent"
	StatusDelivered  = "delivered"
	StatusBounced    = "bounced"
	StatusComplained = "complained"
	StatusSuppressed = "suppressed"
	StatusRejected   = "rejected"
	StatusFailed     = "failed"
	StatusTest       = "test"
)

// Message kinds (the messages.kind column).
const (
	KindApp   = "app"   // queued and built by the service from the request's fields
	KindRelay = "relay" // SMTP relay: sent byte for byte during the transaction, content never stored
)

type Attachment struct {
	Filename    string
	ContentType string
	Content     []byte
}

// NewMessage is a validated Send request.
type NewMessage struct {
	AppID          uuid.UUID // caller
	ForAppID       uuid.UUID // owner (on_behalf_of or the caller)
	TokenID        string
	Mode           string
	IdempotencyKey string
	RequestHash    []byte
	Priority       int
	RecordOnly     bool // test mode without allowlisted recipients: store as "test", never send
	FromAddr       string
	FromName       string
	ReplyTo        string
	Recipients     []string // normalised addresses
	Subject        string
	HTML           string
	Text           string
	Tags           map[string]string
	Attachments    []Attachment
	HourlyLimit    int // of the owner application; 0 = no limit
	DailyLimit     int
	TraceCarrier   map[string]string // obs.Inject of the queuing request
	Headers        map[string]string // allow-listed extra headers
	// BypassSuppression sends to suppressed recipients too (critical mail only; the API enforces that).
	BypassSuppression bool
	// Relay records an SMTP relay message that the caller sends to SES itself, now: it is stored as "sending" (never
	// queued, no content) and ends with MarkSent, Fail or AbortRelay.
	Relay bool
}

type Enqueued struct {
	ID       uuid.UUID
	Status   string
	Priority int
	Existing bool // the idempotency key matched an earlier request
}

// HashRequest returns the fingerprint stored with an idempotency key.
func HashRequest(parts ...[]byte) []byte {
	h := sha256.New()
	for _, p := range parts {
		var n [8]byte
		l := len(p)
		for i := 0; i < 8; i++ {
			n[i] = byte(l >> (8 * i))
		}
		h.Write(n[:])
		h.Write(p)
	}
	return h.Sum(nil)
}

// IdempotencyWindow is how long an idempotency key is remembered (per calling application): within it the same key
// returns the first message (ErrIdempotencyConflict for a different request), after it the key starts a new message.
const IdempotencyWindow = 24 * time.Hour

// Enqueue stores a message (queued, test or suppressed) with its first event. A key repeated within IdempotencyWindow
// returns the first message; with a different request it returns ErrIdempotencyConflict. A key last used before the
// window starts a new message. An error with an ID means that the message may be stored: the answer to the commit was lost.
func (s *Store) Enqueue(ctx context.Context, m NewMessage) (Enqueued, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Enqueued{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // a no-op after Commit

	if e, ok, err := s.existing(ctx, tx, m); err != nil || ok {
		return e, err
	}

	if err := s.appLimits(ctx, tx, m); err != nil {
		return Enqueued{}, err
	}

	status := StatusQueued
	if m.Relay {
		status = StatusSending
	}
	recipients := m.Recipients
	suppressedCount := 0
	if m.RecordOnly {
		status = StatusTest
	} else if !m.BypassSuppression && !m.Relay { // the relay refuses permanently suppressed recipients at RCPT TO
		sup, err := s.suppressed(ctx, tx, m.Recipients, policy.DomainOf(m.FromAddr))
		if err != nil {
			return Enqueued{}, err
		}
		if len(sup) > 0 {
			kept := make([]string, 0, len(recipients))
			for _, r := range recipients {
				if !sup[r] {
					kept = append(kept, r)
				}
			}
			suppressedCount = len(recipients) - len(kept)
			if len(kept) == 0 {
				status = StatusSuppressed
			} else {
				recipients = kept
			}
		}
	}

	id, err := uuid.NewV7()
	if err != nil {
		return Enqueued{}, err
	}
	tags := m.Tags
	if tags == nil {
		tags = map[string]string{}
	}
	tagJSON, err := json.Marshal(tags)
	if err != nil {
		return Enqueued{}, err
	}
	carrier := m.TraceCarrier
	if carrier == nil {
		carrier = map[string]string{}
	}
	carrierJSON, err := json.Marshal(carrier)
	if err != nil {
		return Enqueued{}, err
	}
	hdr := m.Headers
	if hdr == nil {
		hdr = map[string]string{}
	}
	headersJSON, err := json.Marshal(hdr)
	if err != nil {
		return Enqueued{}, err
	}
	kind, attempts, claim := KindApp, 0, (*uuid.UUID)(nil)
	if m.Relay {
		kind, attempts, claim = KindRelay, 1, &id // a relay row is one attempt, never claimed again: its id is its claim
	}
	// The key is remembered for IdempotencyWindow: an older message holding it lets go of it (its key is cleared), so
	// this request is a new message rather than a unique-constraint conflict.
	// That message may still wait in the queue, and its row stays locked until this transaction ends: when there is one,
	// the transaction gets a limit on how long it may be idle, or a replica that stops here would hold up the sender.
	if _, err := tx.Exec(ctx, `UPDATE messages SET idempotency_key = NULL WHERE app_id = $1 AND idempotency_key = $2
		AND created_at <= now() - $3::interval AND set_config('idle_in_transaction_session_timeout', $4, true) <> ''`,
		m.AppID, m.IdempotencyKey, IdempotencyWindow.String(), millis(longRowHold)); err != nil {
		return Enqueued{}, err
	}
	tag, err := tx.Exec(ctx, `INSERT INTO messages (id, app_id, for_app_id, token_id, mode, idempotency_key, request_hash, priority,
			status, from_addr, from_name, reply_to, recipients, recipient_domain, recipient_count, subject, html, body_text, tags,
			trace_carrier, headers, bypass_suppression, kind, content_purged, attempts, claim_id)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,$26)
		ON CONFLICT (app_id, idempotency_key) DO NOTHING`,
		id, m.AppID, m.ForAppID, m.TokenID, m.Mode, m.IdempotencyKey, m.RequestHash, m.Priority, status,
		m.FromAddr, m.FromName, m.ReplyTo, recipients, policy.DomainOf(recipients[0]), len(recipients),
		m.Subject, m.HTML, m.Text, tagJSON, carrierJSON, headersJSON, m.BypassSuppression, kind, m.Relay, attempts, claim)
	if err != nil {
		return Enqueued{}, err
	}
	if tag.RowsAffected() == 0 { // a concurrent request with the same key won
		_ = tx.Rollback(ctx)
		e, ok, err := s.existing(ctx, s.db, m)
		if err == nil && !ok {
			err = errors.New("store: idempotent insert lost and no row found")
		}
		return e, err
	}
	for i, a := range m.Attachments {
		if _, err := tx.Exec(ctx, `INSERT INTO message_attachments (message_id, idx, filename, content_type, content) VALUES ($1,$2,$3,$4,$5)`,
			id, i, a.Filename, a.ContentType, a.Content); err != nil {
			return Enqueued{}, err
		}
	}
	detail := ""
	if suppressedCount > 0 && status == StatusQueued {
		detail = "suppressed_recipients=" + itoa(suppressedCount)
	}
	if err := addEvent(ctx, tx, id, m.AppID, status, detail); err != nil {
		return Enqueued{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Enqueued{ID: id}, err // it may be stored all the same
	}
	return Enqueued{ID: id, Status: status, Priority: m.Priority}, nil
}

type rowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Check answers what Enqueue would before it stores anything: the first message under this idempotency key (ok), or an
// application limit. The relay asks before it waits for its turn, so that a message that cannot go does not take one.
func (s *Store) Check(ctx context.Context, m NewMessage) (Enqueued, bool, error) {
	if e, ok, err := s.existing(ctx, s.db, m); err != nil || ok {
		return e, ok, err
	}
	return Enqueued{}, false, s.appLimits(ctx, s.db, m)
}

// appLimits checks the owner application's limits, for every message that will really be sent (a test token sending to
// the allowlist included). Approximate under concurrency; good enough for a guard rail.
func (s *Store) appLimits(ctx context.Context, q rowQuerier, m NewMessage) error {
	if m.RecordOnly {
		return nil
	}
	var hour, day int
	if err := q.QueryRow(ctx, `SELECT count(*) FILTER (WHERE created_at > now() - interval '1 hour'),
			count(*) FROM messages WHERE for_app_id = $1 AND status <> 'test'
			AND created_at > now() - interval '24 hours'`, m.ForAppID).Scan(&hour, &day); err != nil {
		return err
	}
	if m.HourlyLimit > 0 && hour >= m.HourlyLimit {
		return ErrHourlyLimit
	}
	if m.DailyLimit > 0 && day >= m.DailyLimit {
		return ErrDailyLimit
	}
	return nil
}

func (s *Store) existing(ctx context.Context, q rowQuerier, m NewMessage) (Enqueued, bool, error) {
	var e Enqueued
	var hash []byte
	err := q.QueryRow(ctx, `SELECT id, status, priority, request_hash FROM messages WHERE app_id = $1 AND idempotency_key = $2
		AND created_at > now() - $3::interval`, m.AppID, m.IdempotencyKey, IdempotencyWindow.String()).Scan(&e.ID, &e.Status, &e.Priority, &hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return e, false, nil
	}
	if err != nil {
		return e, false, err
	}
	if string(hash) != string(m.RequestHash) {
		return Enqueued{}, false, ErrIdempotencyConflict
	}
	e.Existing = true
	return e, true, nil
}

func addEvent(ctx context.Context, tx pgx.Tx, msgID, appID uuid.UUID, typ, detail string) error {
	_, err := tx.Exec(ctx, `INSERT INTO events (message_id, app_id, type, detail) VALUES ($1,$2,$3,$4)`, msgID, appID, typ, detail)
	return err
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

// ---- the sender's side ----

// Head is the oldest due message of one application in one class.
type Head struct {
	ID         uuid.UUID
	Recipients int
	Priority   int
	AppID      uuid.UUID
	AppSlug    string
	Oldest     time.Time
}

// AnySize is no limit for Heads.
const AnySize = math.MaxInt32

// Heads lists, per class and owner application, the oldest message that is due and goes to at most room recipients,
// without those in skip.
func (s *Store) Heads(ctx context.Context, room int, skip ...uuid.UUID) ([]Head, error) {
	return s.HeadsOf(ctx, []int{1, 2, 3}, room, skip...)
}

// HeadsOf is Heads for some of the classes.
//
// Each head is looked up on its own, in the queue's order (messages_queue), so the cost does not grow with the mail that
// waits behind it. What a lookup has to pass by are the messages in front that may not go: retries planned for later,
// and messages with too many recipients.
func (s *Store) HeadsOf(ctx context.Context, classes []int, room int, skip ...uuid.UUID) ([]Head, error) {
	rows, err := s.db.Query(ctx, `SELECT m.id, m.recipient_count, p.priority, a.id, a.slug, m.created_at
		FROM unnest($3::int[]) p(priority)
		JOIN apps a ON p.priority = 1 OR NOT a.reputation_paused -- a reputation stop holds everything but CRITICAL
		CROSS JOIN LATERAL (SELECT id, recipient_count, created_at FROM messages
			WHERE status = 'queued' AND priority = p.priority AND for_app_id = a.id
				AND next_attempt_at <= now() AND recipient_count <= $1::int AND id <> ALL(coalesce($2::uuid[], '{}'))
			ORDER BY created_at, id LIMIT 1) m
		ORDER BY p.priority, a.id`, room, skip, classes)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Head
	for rows.Next() {
		var h Head
		if err := rows.Scan(&h.ID, &h.Recipients, &h.Priority, &h.AppID, &h.AppSlug, &h.Oldest); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// Outgoing is a claimed message ready to hand to SES.
type Outgoing struct {
	ID           uuid.UUID
	ClaimID      uuid.UUID
	AppID        uuid.UUID
	ForAppSlug   string
	Mode         string
	Priority     int
	FromAddr     string
	FromName     string
	ReplyTo      string
	Recipients   []string
	Subject      string
	HTML         string
	Text         string
	Tags         map[string]string
	Attempts     int
	CreatedAt    time.Time
	TraceCarrier map[string]string
	Headers      map[string]string
	Attachments  []Attachment
}

// Claim moves a queued message (a Head) to "sending" under claimID, a new id of the caller's. Every write that ends the
// claim names it, and does nothing (ErrNotFound) when the message is no longer held by it. Claim returns ErrNotFound when
// the message is not queued, or someone else holds its row. After any other error it may have been claimed or not (a lost connection); the caller gives
// it back with Requeue.
//
// The content, which may be large, is read once the claim is committed: a replica that stops while it receives it holds
// no row.
func (s *Store) Claim(ctx context.Context, id, claimID uuid.UUID) (Outgoing, error) {
	o := Outgoing{ClaimID: claimID}
	var tags, carrier, headers []byte
	err := s.db.QueryRow(ctx, `WITH free AS MATERIALIZED (SELECT id FROM messages WHERE id = $1 AND status = 'queued' FOR NO KEY UPDATE SKIP LOCKED)
		UPDATE messages m SET status = 'sending', attempts = attempts + 1, claim_id = $2, updated_at = now()
		FROM apps a, free
		WHERE a.id = m.for_app_id AND m.id = free.id AND m.status = 'queued'
		RETURNING m.id, m.app_id, a.slug, m.mode, m.priority, m.from_addr, m.from_name, m.reply_to, m.recipients,
			m.subject, m.tags, m.attempts, m.created_at, m.trace_carrier`, id, claimID).
		Scan(&o.ID, &o.AppID, &o.ForAppSlug, &o.Mode, &o.Priority, &o.FromAddr, &o.FromName, &o.ReplyTo, &o.Recipients,
			&o.Subject, &tags, &o.Attempts, &o.CreatedAt, &carrier)
	if errors.Is(err, pgx.ErrNoRows) {
		return o, ErrNotFound
	}
	if err != nil {
		return o, err
	}
	if err := s.db.QueryRow(ctx, `SELECT html, body_text, headers FROM messages WHERE id = $1`, o.ID).Scan(&o.HTML, &o.Text, &headers); err != nil {
		return o, err
	}
	if err := json.Unmarshal(tags, &o.Tags); err != nil {
		return o, err
	}
	if err := json.Unmarshal(carrier, &o.TraceCarrier); err != nil {
		return o, err
	}
	if err := json.Unmarshal(headers, &o.Headers); err != nil {
		return o, err
	}
	rows, err := s.db.Query(ctx, `SELECT filename, content_type, content FROM message_attachments WHERE message_id = $1 ORDER BY idx`, o.ID)
	if err != nil {
		return o, err
	}
	defer rows.Close()
	for rows.Next() {
		var a Attachment
		if err := rows.Scan(&a.Filename, &a.ContentType, &a.Content); err != nil {
			return o, err
		}
		o.Attachments = append(o.Attachments, a)
	}
	return o, rows.Err()
}

// finish ends a claim: only the one that is in the row, so a write that comes late (its replica was frozen, or it is
// tried again because its answer was lost) cannot touch a message that someone else claimed since. In set, the arguments
// start at $3. The message and its event are one statement, so the row is never locked while a replica is waited for: one
// that stops or loses its network at this point holds nobody up.
func (s *Store) finish(ctx context.Context, id, claimID uuid.UUID, set string, event, detail string, args ...any) error {
	n := len(args) + 3
	all := append(append([]any{id, claimID}, args...), event, detail)
	var done int
	err := s.db.QueryRow(ctx, fmt.Sprintf(`WITH m AS (UPDATE messages SET %s, claim_id = NULL, updated_at = now()
			WHERE id = $1 AND status = 'sending' AND claim_id = $2 RETURNING app_id),
		e AS (INSERT INTO events (message_id, app_id, type, detail) SELECT $1, app_id, $%d::text, $%d::text FROM m WHERE $%d::text <> '')
		SELECT count(*) FROM m`, set, n, n+1, n), all...).Scan(&done)
	if err == nil && done == 0 {
		return ErrNotFound
	}
	return err
}

// Persist runs fn until it succeeds, for a write that must not be lost while the database is away: until the given time, or
// for five more seconds once ctx ended (a shutdown). It returns fn's last error.
func Persist(ctx context.Context, until time.Time, fn func(ctx context.Context) error) error {
	const oneTry, shutdown = 5 * time.Second, 5 * time.Second
	for pause := 100 * time.Millisecond; ; pause = min(2*pause, 2*time.Second) {
		if ctx.Err() != nil {
			ctx = context.WithoutCancel(ctx)
			if left := time.Now().Add(shutdown); left.Before(until) {
				until = left
			}
		}
		tctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), oneTry)
		err := fn(tctx)
		cancel()
		if err == nil || time.Now().Add(pause).After(until) {
			return err
		}
		select {
		case <-ctx.Done():
		case <-time.After(pause):
		}
	}
}

// MarkSent records SES's acceptance. It returns ErrNotFound when the claim is over (the sweep ended it) and the message
// does not show that SES took it. It does show it when an earlier try with the same SES id went through and only its
// answer was lost, and when an event of SES was applied first (ApplySESEvent).
func (s *Store) MarkSent(ctx context.Context, id, claimID uuid.UUID, sesID string) error {
	err := s.finish(ctx, id, claimID, `status = 'sent', sent_at = now(), ses_message_id = $3, last_error = ''`, StatusSent, "", sesID)
	if errors.Is(err, ErrNotFound) {
		var recorded bool
		if qerr := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM messages WHERE id = $1
			AND (ses_message_id = $2 OR status IN ('delivered', 'bounced', 'complained')))`, id, sesID).Scan(&recorded); qerr != nil {
			return qerr
		}
		if recorded {
			return nil
		}
	}
	return err
}

// AbortRelay removes a relay message that SES did not take (throttled, transient error): nothing was sent, and the
// SMTP client retries the transaction later under the same idempotency key, as a new row: id is this attempt alone.
func (s *Store) AbortRelay(ctx context.Context, id uuid.UUID) error {
	_, err := s.db.Exec(ctx, `DELETE FROM messages WHERE id = $1 AND kind = 'relay' AND status = 'sending'`, id)
	return err
}

// Requeue returns a message to the queue without counting the attempt (throttled or paused before SES saw it).
func (s *Store) Requeue(ctx context.Context, id, claimID uuid.UUID) error {
	return s.finish(ctx, id, claimID, `status = 'queued', attempts = greatest(attempts - 1, 0)`, "", "")
}

// Retry schedules another attempt after a transient error.
func (s *Store) Retry(ctx context.Context, id, claimID uuid.UUID, at time.Time, errText string) error {
	return s.finish(ctx, id, claimID, `status = 'queued', next_attempt_at = $3, last_error = $4`, "", "", at, errText)
}

// Fail ends a message as rejected or failed.
func (s *Store) Fail(ctx context.Context, id, claimID uuid.UUID, status, errText string) error {
	if status != StatusRejected && status != StatusFailed {
		return errors.New("store: Fail takes rejected or failed")
	}
	return s.finish(ctx, id, claimID, `status = $3, last_error = $4`, status, errText, status, errText)
}

// SweepStuck fails messages left in "sending" (the leader died mid-call). Their outcome is unknown, so they are not
// sent again: a lost message is preferred to a duplicate. A row that someone holds is left for the next sweep, and the
// sweep is one statement: neither can hold the other up.
func (s *Store) SweepStuck(ctx context.Context, olderThan time.Duration) (int, error) {
	var n int
	err := s.db.QueryRow(ctx, `WITH s AS (SELECT id FROM messages WHERE status = 'sending' AND updated_at < now() - $1::interval FOR NO KEY UPDATE SKIP LOCKED),
		m AS (UPDATE messages SET status = 'failed', last_error = 'outcome unknown: sender stopped while sending', claim_id = NULL,
			updated_at = now() WHERE id IN (SELECT id FROM s) RETURNING id, app_id),
		e AS (INSERT INTO events (message_id, app_id, type, detail) SELECT id, app_id, 'failed', 'unknown' FROM m)
		SELECT count(*) FROM m`, olderThan.String()).Scan(&n)
	return n, err
}

// ---- reads for the API ----

type Event struct {
	ID         int64
	MessageID  uuid.UUID
	Type       string
	Detail     string
	OccurredAt time.Time
}

type MessageView struct {
	ID              uuid.UUID
	Status          string
	Priority        int
	FromAddr        string
	RecipientDomain string
	ForAppSlug      string
	Tags            map[string]string
	CreatedAt       time.Time
	SentAt          *time.Time
	SESMessageID    string
	Events          []Event
}

// GetMessage returns a message the caller's application sent.
func (s *Store) GetMessage(ctx context.Context, appID, id uuid.UUID) (MessageView, error) {
	var v MessageView
	var tags []byte
	err := s.db.QueryRow(ctx, `SELECT m.id, m.status, m.priority, m.from_addr, m.recipient_domain, a.slug, m.tags, m.created_at,
			m.sent_at, m.ses_message_id
		FROM messages m JOIN apps a ON a.id = m.for_app_id WHERE m.id = $1 AND m.app_id = $2`, id, appID).
		Scan(&v.ID, &v.Status, &v.Priority, &v.FromAddr, &v.RecipientDomain, &v.ForAppSlug, &tags, &v.CreatedAt, &v.SentAt, &v.SESMessageID)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrNotFound
	}
	if err != nil {
		return v, err
	}
	if err := json.Unmarshal(tags, &v.Tags); err != nil {
		return v, err
	}
	rows, err := s.db.Query(ctx, `SELECT id, message_id, type, detail, occurred_at FROM events WHERE message_id = $1 ORDER BY id`, id)
	if err != nil {
		return v, err
	}
	defer rows.Close()
	for rows.Next() {
		var e Event
		if err := rows.Scan(&e.ID, &e.MessageID, &e.Type, &e.Detail, &e.OccurredAt); err != nil {
			return v, err
		}
		v.Events = append(v.Events, e)
	}
	return v, rows.Err()
}

// ListEvents returns the caller's events with id > after, oldest first.
func (s *Store) ListEvents(ctx context.Context, appID uuid.UUID, after int64, limit int) ([]Event, error) {
	rows, err := s.db.Query(ctx, `SELECT id, message_id, type, detail, occurred_at FROM events WHERE app_id = $1 AND id > $2
		ORDER BY id LIMIT $3`, appID, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var e Event
		if err := rows.Scan(&e.ID, &e.MessageID, &e.Type, &e.Detail, &e.OccurredAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// ---- leader lease ----

// TryLease takes or renews the named lease for holder. It returns true while holder owns it.
func (s *Store) TryLease(ctx context.Context, name, holder string, ttl time.Duration) (bool, error) {
	var got string
	err := s.db.QueryRow(ctx, `INSERT INTO leases (name, holder, expires_at) VALUES ($1, $2, now() + $3::interval)
		ON CONFLICT (name) DO UPDATE SET holder = EXCLUDED.holder, expires_at = EXCLUDED.expires_at
		WHERE leases.holder = EXCLUDED.holder OR leases.expires_at < now()
		RETURNING holder`, name, holder, ttl.String()).Scan(&got)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil && got == holder, err
}

// ReleaseLease gives the lease up (clean shutdown) so another replica takes over at once.
func (s *Store) ReleaseLease(ctx context.Context, name, holder string) error {
	_, err := s.db.Exec(ctx, `DELETE FROM leases WHERE name = $1 AND holder = $2`, name, holder)
	return err
}

// QueueDepth counts queued messages (due or not) per priority class.
func (s *Store) QueueDepth(ctx context.Context) (map[int]int, error) {
	rows, err := s.db.Query(ctx, `SELECT priority, count(*) FROM messages WHERE status = 'queued' GROUP BY priority`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int]int{1: 0, 2: 0, 3: 0}
	for rows.Next() {
		var p, n int
		if err := rows.Scan(&p, &n); err != nil {
			return nil, err
		}
		out[p] = n
	}
	return out, rows.Err()
}

// OldestDue is, per priority class, how long the message that has waited longest has been due without being finished:
// queued or in "sending". A planned retry counts from when it is due; a class where nothing waits has 0. Rows that
// someone locked are read all the same.
//
// The queue may be long, so it is not read as a whole. Per class and application a few messages are looked up in the
// queue's order (messages_queue): the first one that was never tried, which is the oldest of its kind, and the first 20
// that are due, because retries can be due in another order. With more due retries than that, the value is the longest
// among those that are sent next.
func (s *Store) OldestDue(ctx context.Context) (map[int]time.Duration, error) {
	const first = `(SELECT m.next_attempt_at AS due FROM messages m
		WHERE m.status = 'queued' AND m.priority = p.priority AND m.for_app_id = a.id AND %s ORDER BY m.created_at, m.id LIMIT %d)`
	rows, err := s.db.Query(ctx, `SELECT p.priority, greatest(extract(epoch FROM now() - min(d.due)), 0)::float8
		FROM (VALUES (1), (2), (3)) p(priority) LEFT JOIN LATERAL (
			SELECT q.due FROM apps a CROSS JOIN LATERAL (
				`+fmt.Sprintf(first, "m.next_attempt_at <= now()", 20)+` UNION ALL `+fmt.Sprintf(first, "m.attempts = 0", 1)+`) q
			UNION ALL SELECT m.next_attempt_at FROM messages m WHERE m.status = 'sending' AND m.priority = p.priority) d ON true
		GROUP BY p.priority`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int]time.Duration{}
	for rows.Next() {
		var p int
		var secs float64
		if err := rows.Scan(&p, &secs); err != nil {
			return nil, err
		}
		out[p] = time.Duration(secs * float64(time.Second))
	}
	return out, rows.Err()
}
