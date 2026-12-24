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

func setLockTimeout(ctx context.Context, tx pgx.Tx, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	_, err := tx.Exec(ctx, fmt.Sprintf(`SET LOCAL lock_timeout = '%dms'`, max(1, d.Milliseconds())))
	return err
}

// UpdateSendControl locks the row, lets fn change it and writes it back, in one short transaction. lockTimeout bounds
// the wait for another replica's lock (SET LOCAL: transaction scoped, safe under PgBouncer transaction pooling); a wait
// past it is an error, and the caller fails closed. changed_at moves only when the state does.
func (s *Store) UpdateSendControl(ctx context.Context, lockTimeout time.Duration, fn func(*SendControl) error) (SendControl, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return SendControl{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := setLockTimeout(ctx, tx, lockTimeout); err != nil {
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

// SendPace is the send_pace row: what was just handed to SES, by every sender of the account.
type SendPace struct {
	LastAt   time.Time // the last send; zero: none yet
	Owed     float64   // recipients still to be paid for at LastAt
	RecentAt []time.Time
	RecentN  []int32
}

// UpdateSendPace locks the row, gives fn the row and the database's time (one clock for every replica, read once the
// lock is held), and writes the row back when fn returns true. lockTimeout as in UpdateSendControl.
func (s *Store) UpdateSendPace(ctx context.Context, lockTimeout time.Duration, fn func(now time.Time, p *SendPace) bool) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := setLockTimeout(ctx, tx, lockTimeout); err != nil {
		return err
	}
	var p SendPace
	var lastAt *time.Time
	var now time.Time
	if err := tx.QueryRow(ctx, `WITH p AS MATERIALIZED (SELECT last_at, owed, recent_at, recent_n FROM send_pace WHERE id = 1 FOR UPDATE)
		SELECT last_at, owed, recent_at, recent_n, clock_timestamp() FROM p`).
		Scan(&lastAt, &p.Owed, &p.RecentAt, &p.RecentN, &now); err != nil {
		return err
	}
	if lastAt != nil {
		p.LastAt = *lastAt
	}
	if !fn(now, &p) {
		return nil
	}
	if _, err := tx.Exec(ctx, `UPDATE send_pace SET last_at = $1, owed = $2, recent_at = $3, recent_n = $4 WHERE id = 1`,
		nullTime(p.LastAt), p.Owed, p.RecentAt, p.RecentN); err != nil {
		return err
	}
	return tx.Commit(ctx)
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

// SentUsage counts the recipients handed to SES in the 24 hours before now, by kind.
func (s *Store) SentUsage(ctx context.Context, now time.Time) (Usage, error) {
	var u Usage
	var app, relay *time.Time
	err := s.db.QueryRow(ctx, `SELECT coalesce(sum(recipient_count) FILTER (WHERE kind = 'app'), 0), min(sent_at) FILTER (WHERE kind = 'app'),
			coalesce(sum(recipient_count) FILTER (WHERE kind = 'relay'), 0), min(sent_at) FILTER (WHERE kind = 'relay')
		FROM messages WHERE sent_at > $1::timestamptz - interval '24 hours'`, now).Scan(&u.App, &app, &u.Relay, &relay)
	if app != nil {
		u.AppFrees = app.Add(24 * time.Hour)
	}
	if relay != nil {
		u.RelayFrees = relay.Add(24 * time.Hour)
	}
	return u, err
}
