package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// SendControl is the send_control row: the sending state every replica obeys, and the SES account's limits last read.
type SendControl struct {
	State        string
	ResumeAt     time.Time // zero when null
	WarmStart    time.Time
	Cooldown     time.Duration
	ChangedAt    time.Time
	ManualBy     string
	ManualReason string
	// The SES account's limits as last read, each with its own time: 0 = never read. AccountMax24h may be -1, SES's
	// value for an unlimited quota.
	AccountMax24h     float64
	AccountReadAt     time.Time
	AccountMaxRate    float64 // recipients per second
	AccountRateReadAt time.Time
	AccountFailedAt   time.Time // the last read that failed for at least one of the two
	// An admin's own limits: 0 = automatic. LimitsRevision goes up with every change of them.
	ManualRate     float64 // recipients per second
	ManualDaily    float64 // recipients per rolling 24 hours
	LimitsRevision int64
}

const sendControlCols = `state, resume_at, warm_start, cooldown_ms, changed_at, manual_by, manual_reason, account_max24h, account_read_at,
	account_max_rate, account_rate_read_at, account_failed_at, coalesce(manual_rate, 0), coalesce(manual_daily, 0), limits_revision`

func scanSendControl(row pgx.Row) (SendControl, error) {
	var c SendControl
	var resume, warm, readAt, rateAt, failedAt *time.Time
	var cooldownMS int64
	if err := row.Scan(&c.State, &resume, &warm, &cooldownMS, &c.ChangedAt, &c.ManualBy, &c.ManualReason, &c.AccountMax24h, &readAt,
		&c.AccountMaxRate, &rateAt, &failedAt, &c.ManualRate, &c.ManualDaily, &c.LimitsRevision); err != nil {
		return SendControl{}, err
	}
	c.Cooldown = time.Duration(cooldownMS) * time.Millisecond
	for dst, src := range map[*time.Time]*time.Time{&c.ResumeAt: resume, &c.WarmStart: warm, &c.AccountReadAt: readAt,
		&c.AccountRateReadAt: rateAt, &c.AccountFailedAt: failedAt} {
		if src != nil {
			*dst = *src
		}
	}
	return c, nil
}

func nullTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

// ReadSendControl reads the row without locking it.
func (s *Store) ReadSendControl(ctx context.Context) (SendControl, error) {
	return scanSendControl(s.db.QueryRow(ctx, `SELECT `+sendControlCols+` FROM send_control WHERE id = 1`))
}

// rowHold ends a transaction that holds a row others need and stopped talking (its replica was frozen or vanished):
// without it the row would stay locked for every replica until the TCP connection is given up. It is shorter than the
// callers' lock timeout (2s), so whoever waits meanwhile gets the row. longRowHold is for transactions that work, or send
// much, between two statements; it is shorter than the sender's lease.
const (
	rowHold     = time.Second
	longRowHold = 10 * time.Second
)

// boundRowLock limits the wait for a row's lock, and how long this transaction may hold one while idle. Both are
// transaction scoped, safe under PgBouncer transaction pooling.
func boundRowLock(ctx context.Context, tx pgx.Tx, wait, hold time.Duration) error {
	_, err := tx.Exec(ctx, `SELECT set_config('lock_timeout', $1, true), set_config('idle_in_transaction_session_timeout', $2, true)`,
		millis(wait), millis(hold))
	return err
}

func millis(d time.Duration) string { return fmt.Sprintf("%dms", max(1, d.Milliseconds())) }

// UpdateSendControl locks the row, lets fn change it and writes it back, in one short transaction. lockTimeout bounds
// the wait for another replica's lock; a wait past it is an error, and the caller fails closed. changed_at moves only
// when the state does.
func (s *Store) UpdateSendControl(ctx context.Context, lockTimeout time.Duration, fn func(*SendControl) error) (SendControl, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return SendControl{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := boundRowLock(ctx, tx, lockTimeout, rowHold); err != nil {
		return SendControl{}, err
	}
	c, err := scanSendControl(tx.QueryRow(ctx, `SELECT `+sendControlCols+` FROM send_control WHERE id = 1 FOR UPDATE`))
	if err != nil {
		return SendControl{}, err
	}
	if err := fn(&c); err != nil {
		return SendControl{}, err
	}
	if err := tx.QueryRow(ctx, `UPDATE send_control SET state = $1, resume_at = $2, warm_start = $3, cooldown_ms = $4,
			changed_at = CASE WHEN state = $1 THEN changed_at ELSE clock_timestamp() END,
			manual_by = $5, manual_reason = $6, account_max24h = $7, account_read_at = $8,
			account_max_rate = $9, account_rate_read_at = $10, account_failed_at = $11,
			manual_rate = nullif($12::float8, 0), manual_daily = nullif($13::float8, 0), limits_revision = $14
		WHERE id = 1 RETURNING changed_at`,
		c.State, nullTime(c.ResumeAt), nullTime(c.WarmStart), c.Cooldown.Milliseconds(), c.ManualBy, c.ManualReason,
		c.AccountMax24h, nullTime(c.AccountReadAt), c.AccountMaxRate, nullTime(c.AccountRateReadAt), nullTime(c.AccountFailedAt),
		c.ManualRate, c.ManualDaily, c.LimitsRevision).Scan(&c.ChangedAt); err != nil {
		return SendControl{}, err
	}
	return c, tx.Commit(ctx)
}

// MaxBookAhead is the longest anyone waits for a booked place.
const MaxBookAhead = 5 * time.Second

// Booking asks for a place in the account's rate for a message to N recipients.
type Booking struct {
	N         int
	Rate      float64       // recipients per second in force
	PerSecond float64       // the most recipients any one second may hold
	MaxWait   time.Duration // a place later than this is not booked; at most MaxBookAhead
	Now       time.Time     // tests: the time to use instead of the database's
}

// BookSend books the next free place, in the order of the calls, and returns how long it is until then (by the
// database's clock, one for every replica). When that is more than MaxWait nothing is booked and ok is false. Two rules
// decide the start:
//
//   - spacing: the message before takes its recipients/Rate seconds;
//   - window: no second holds more than PerSecond. A message to more recipients than that cannot be split: the second
//     before it stays empty, and it goes out alone.
//
// It is one statement, so the row is never locked while a replica is waited for: one that vanishes stops nobody.
// A booking further ahead than MaxBookAhead means that the database's clock was set back; it is dropped.
func (s *Store) BookSend(ctx context.Context, b Booking) (wait time.Duration, ok bool, err error) {
	var now *time.Time
	if !b.Now.IsZero() {
		now = &b.Now
	}
	var micros int64
	err = s.db.QueryRow(ctx, `WITH p AS MATERIALIZED (SELECT booked_at, booked_n FROM send_pace WHERE id = 1 FOR UPDATE),
		c AS MATERIALIZED (SELECT booked_at, booked_n, coalesce($5::timestamptz, clock_timestamp()) AS now FROM p), -- after the lock
		r AS MATERIALIZED (SELECT u.at, u.n, u.i, sum(u.n) OVER (ORDER BY u.i DESC) AS held, u.i = max(u.i) OVER () AS last
			FROM c, unnest(c.booked_at, c.booked_n) WITH ORDINALITY u(at, n, i) WHERE u.at <= c.now + $6::bigint * interval '1 microsecond'),
		s AS MATERIALIZED (SELECT now, greatest(now,
			(SELECT at + make_interval(secs => n / $2::float8) FROM r WHERE last),
			(SELECT max(at) + interval '1 second' FROM r WHERE held + $1::int > $3::float8)) AS start FROM c),
		b AS MATERIALIZED (SELECT now, start,
			ARRAY(SELECT at FROM r WHERE at > start - interval '1 second' ORDER BY i) || start AS at,
			ARRAY(SELECT n FROM r WHERE at > start - interval '1 second' ORDER BY i) || $1::int AS n FROM s),
		u AS (UPDATE send_pace SET booked_at = b.at, booked_n = b.n FROM b
			WHERE id = 1 AND b.start <= b.now + $4::bigint * interval '1 microsecond' RETURNING 1)
		SELECT (extract(epoch FROM start - now) * 1000000)::bigint, EXISTS (SELECT 1 FROM u) FROM b`,
		b.N, b.Rate, b.PerSecond, min(b.MaxWait, MaxBookAhead).Microseconds(), now, MaxBookAhead.Microseconds()).Scan(&micros, &ok)
	return time.Duration(micros) * time.Microsecond, ok, err
}

// Usage is what was handed to SES in a rolling 24 hours, in recipients, and when the oldest message of each kind leaves
// the window (zero when none).
type Usage struct {
	App, Relay           int
	AppFrees, RelayFrees time.Time
}

// Total is both kinds together: what SES counts.
func (u Usage) Total() int { return u.App + u.Relay }

// Frees is when the oldest message of either kind leaves the window.
func (u Usage) Frees() time.Time {
	if u.AppFrees.IsZero() || (!u.RelayFrees.IsZero() && u.RelayFrees.Before(u.AppFrees)) {
		return u.RelayFrees
	}
	return u.AppFrees
}

// SentUsage counts the recipients handed to SES in the 24 hours before now, by kind. The relay's bounce reports are relay mail.
func (s *Store) SentUsage(ctx context.Context, now time.Time) (Usage, error) {
	var u Usage
	var app, relay *time.Time
	err := s.db.QueryRow(ctx, `SELECT coalesce(sum(n) FILTER (WHERE kind = 'app'), 0), min(sent_at) FILTER (WHERE kind = 'app'),
			coalesce(sum(n) FILTER (WHERE kind = 'relay'), 0), min(sent_at) FILTER (WHERE kind = 'relay')
		FROM (SELECT kind, recipient_count AS n, sent_at FROM messages WHERE sent_at > $1::timestamptz - interval '24 hours'
			UNION ALL SELECT 'relay', recipients, sent_at FROM relay_reports WHERE sent_at > $1::timestamptz - interval '24 hours') m`, now).
		Scan(&u.App, &app, &u.Relay, &relay)
	if app != nil {
		u.AppFrees = app.Add(24 * time.Hour)
	}
	if relay != nil {
		u.RelayFrees = relay.Add(24 * time.Hour)
	}
	return u, err
}

// ReportSent counts a bounce report of the relay to n recipients that SES took, and drops the ones past the window.
func (s *Store) ReportSent(ctx context.Context, n int) error {
	_, err := s.db.Exec(ctx, `WITH old AS (DELETE FROM relay_reports WHERE sent_at < now() - interval '25 hours')
		INSERT INTO relay_reports (recipients) VALUES ($1)`, n)
	return err
}
