package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// SendControl is the send_control row: the sending state every replica obeys, and the SES account quota last read.
type SendControl struct {
	State         string
	ResumeAt      time.Time // zero when null
	WarmStart     time.Time
	Cooldown      time.Duration
	ChangedAt     time.Time
	ManualBy      string
	ManualReason  string
	AccountMax24h float64 // 0 = never read
	AccountReadAt time.Time
}

const sendControlCols = `state, resume_at, warm_start, cooldown_ms, changed_at, manual_by, manual_reason, account_max24h, account_read_at`

func scanSendControl(row pgx.Row) (SendControl, error) {
	var c SendControl
	var resume, warm, readAt *time.Time
	var cooldownMS int64
	if err := row.Scan(&c.State, &resume, &warm, &cooldownMS, &c.ChangedAt, &c.ManualBy, &c.ManualReason, &c.AccountMax24h, &readAt); err != nil {
		return SendControl{}, err
	}
	c.Cooldown = time.Duration(cooldownMS) * time.Millisecond
	if resume != nil {
		c.ResumeAt = *resume
	}
	if warm != nil {
		c.WarmStart = *warm
	}
	if readAt != nil {
		c.AccountReadAt = *readAt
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
	return scanSendControl(s.pool.QueryRow(ctx, `SELECT `+sendControlCols+` FROM send_control WHERE id = 1`))
}

// UpdateSendControl locks the row, lets fn change it and writes it back, in one short transaction. lockTimeout bounds
// the wait for another replica's lock (SET LOCAL: transaction scoped, safe under PgBouncer transaction pooling); a wait
// past it is an error, and the caller fails closed. changed_at moves only when the state does.
func (s *Store) UpdateSendControl(ctx context.Context, lockTimeout time.Duration, fn func(*SendControl) error) (SendControl, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return SendControl{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if lockTimeout > 0 {
		if _, err := tx.Exec(ctx, fmt.Sprintf(`SET LOCAL lock_timeout = '%dms'`, max(1, lockTimeout.Milliseconds()))); err != nil {
			return SendControl{}, err
		}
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
			manual_by = $5, manual_reason = $6, account_max24h = $7, account_read_at = $8
		WHERE id = 1 RETURNING changed_at`,
		c.State, nullTime(c.ResumeAt), nullTime(c.WarmStart), c.Cooldown.Milliseconds(), c.ManualBy, c.ManualReason,
		c.AccountMax24h, nullTime(c.AccountReadAt)).Scan(&c.ChangedAt); err != nil {
		return SendControl{}, err
	}
	return c, tx.Commit(ctx)
}

// SentInWindowKind counts the recipients of one kind ("app" or "relay") handed to SES in the 24 hours before now, and
// returns when the oldest of them leaves the window (zero when none).
func (s *Store) SentInWindowKind(ctx context.Context, now time.Time, kind string) (int, time.Time, error) {
	var n int
	var oldest *time.Time
	err := s.pool.QueryRow(ctx, `SELECT coalesce(sum(recipient_count), 0), min(sent_at) FROM messages
		WHERE kind = $2 AND sent_at > $1::timestamptz - interval '24 hours'`, now, kind).Scan(&n, &oldest)
	if err != nil || oldest == nil {
		return n, time.Time{}, err
	}
	return n, oldest.Add(24 * time.Hour), nil
}
