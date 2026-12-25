package store

import (
	"context"
	"encoding/hex"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kodbrew/openoutbox/internal/policy"
)

// Retention windows. Content goes after 7 days, the recipient addresses after 30 (replaced by their HMACs;
// the recipient domain stays), the message row with its events after 13 months. A suppression (address HMAC + sender
// domain + the masked form "v***@example.com") is kept 3 years from the address's last bounce or complaint (since
// 2026-12-08); a temporary one ends at its expires_at.
const (
	ContentRetention     = 7 * 24 * time.Hour
	AddressRetention     = 30 * 24 * time.Hour
	MessageRetention     = 396 * 24 * time.Hour  // 13 months
	TransientStaleAge    = 30 * 24 * time.Hour   // a soft-bounce streak older than this is forgotten
	SuppressionRetention = 1096 * 24 * time.Hour // 3 years from the last bounce / complaint
	retentionBatch       = 2000                  // rows per class per run; the job runs hourly
)

// RetentionWindows are the periods one retention run applies (the constants above by default; the admin settings
// can change them at runtime).
type RetentionWindows struct {
	Content     time.Duration
	Address     time.Duration
	Message     time.Duration
	Suppression time.Duration
}

// DefaultRetentionWindows are the built-in periods.
var DefaultRetentionWindows = RetentionWindows{Content: ContentRetention, Address: AddressRetention,
	Message: MessageRetention, Suppression: SuppressionRetention}

// RetentionCounts is one run's result per class (rows affected; in a dry run the rows that would be affected, within
// the same per-run batch limit).
type RetentionCounts struct {
	ContentPurged      int64
	AddressesReduced   int64
	MessagesDeleted    int64
	SuppressionsExpire int64 // temporary suppressions past their expires_at
	SuppressionsAged   int64 // suppressions with no bounce / complaint for SuppressionRetention
	SuppressionsDated  int64 // suppressions from before migration 00010 given their last_at
	TransientCleared   int64
}

// finished: a message still queued or being sent keeps everything (a paused application can hold mail for a while).
const finished = `status NOT IN ('queued', 'sending')`

// Retention applies the retention windows once, in ONE transaction: the same statements run in a dry run, which then
// rolls back, so a dry run proves the SQL and the role's privileges. No temporary tables (the application role has no
// TEMPORARY privilege) and no session state, so it is safe through PgBouncer transaction pooling.
//
// The windows are the built-in ones (DefaultRetentionWindows).
func (s *Store) Retention(ctx context.Context, now time.Time, dryRun bool) (RetentionCounts, error) {
	return s.RetentionWith(ctx, now, DefaultRetentionWindows, dryRun)
}

// RetentionWith is Retention with the given windows.
func (s *Store) RetentionWith(ctx context.Context, now time.Time, w RetentionWindows, dryRun bool) (RetentionCounts, error) {
	var c RetentionCounts
	contentBefore, addrBefore, msgBefore := now.Add(-w.Content), now.Add(-w.Address), now.Add(-w.Message)
	staleBefore := now.Add(-TransientStaleAge)

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return c, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if err := boundRowLock(ctx, tx, longRowHold, longRowHold); err != nil {
		return c, err
	}

	// First, before any message (and its events) goes: date the suppressions that predate last_at.
	if c.SuppressionsDated, err = s.dateSuppressions(ctx, tx); err != nil {
		return c, err
	}

	// 13 months: the row goes, its events and attachments with it (ON DELETE CASCADE).
	tag, err := tx.Exec(ctx, `DELETE FROM messages WHERE id IN (
		SELECT id FROM messages WHERE `+finished+` AND created_at < $1 ORDER BY created_at LIMIT $2 FOR UPDATE SKIP LOCKED)`,
		msgBefore, retentionBatch)
	if err != nil {
		return c, err
	}
	c.MessagesDeleted = tag.RowsAffected()

	// 7 days: body, extra headers (List-Unsubscribe URLs may identify the recipient) and attachments, in one statement.
	if err := tx.QueryRow(ctx, `WITH sel AS (
			SELECT id FROM messages WHERE NOT content_purged AND `+finished+` AND created_at < $1
			ORDER BY created_at LIMIT $2 FOR UPDATE SKIP LOCKED),
		att AS (DELETE FROM message_attachments WHERE message_id IN (SELECT id FROM sel)),
		upd AS (UPDATE messages SET html = '', body_text = '', headers = '{}', content_purged = true
			WHERE id IN (SELECT id FROM sel) RETURNING 1)
		SELECT count(*) FROM upd`, contentBefore, retentionBatch).Scan(&c.ContentPurged); err != nil {
		return c, err
	}

	// 30 days: recipients and reply-to become HMACs ("h:" + hex, the suppression list's key), subject, the last error
	// and the failed / rejected events' detail (an SES error can echo an address) are cleared. recipient_domain and
	// recipient_count stay. The HMAC needs the pepper, so the rows are read, hashed here and written back.
	rows, err := tx.Query(ctx, `SELECT id, recipients, reply_to FROM messages
		WHERE NOT addresses_reduced AND `+finished+` AND created_at < $1 ORDER BY created_at LIMIT $2 FOR UPDATE SKIP LOCKED`,
		addrBefore, retentionBatch)
	if err != nil {
		return c, err
	}
	type reduce struct {
		id      uuid.UUID
		rcpts   []string
		replyTo string
	}
	var todo []reduce
	for rows.Next() {
		var r reduce
		if err := rows.Scan(&r.id, &r.rcpts, &r.replyTo); err != nil {
			rows.Close()
			return c, err
		}
		todo = append(todo, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return c, err
	}
	for _, r := range todo {
		hashed := make([]string, len(r.rcpts))
		for i, a := range r.rcpts {
			hashed[i] = s.hashedAddress(a)
		}
		replyTo := ""
		if r.replyTo != "" {
			replyTo = s.hashedAddress(r.replyTo)
		}
		tag, err := tx.Exec(ctx, `UPDATE messages SET recipients = $2, reply_to = $3, subject = '', last_error = '',
			addresses_reduced = true WHERE id = $1 AND NOT addresses_reduced`, r.id, hashed, replyTo)
		if err != nil {
			return c, err
		}
		c.AddressesReduced += tag.RowsAffected()
		if _, err := tx.Exec(ctx, `UPDATE events SET detail = '' WHERE message_id = $1 AND type IN ('failed', 'rejected')`, r.id); err != nil {
			return c, err
		}
	}

	tag, err = tx.Exec(ctx, `DELETE FROM suppressions WHERE expires_at IS NOT NULL AND expires_at < $1`, now)
	if err != nil {
		return c, err
	}
	c.SuppressionsExpire = tag.RowsAffected()
	tag, err = tx.Exec(ctx, `DELETE FROM suppressions WHERE expires_at IS NULL AND last_at < $1`, now.Add(-w.Suppression))
	if err != nil {
		return c, err
	}
	c.SuppressionsAged = tag.RowsAffected()
	tag, err = tx.Exec(ctx, `DELETE FROM transient_bounces WHERE last_at < $1`, staleBefore)
	if err != nil {
		return c, err
	}
	c.TransientCleared = tag.RowsAffected()

	if dryRun {
		return c, tx.Rollback(ctx)
	}
	return c, tx.Commit(ctx)
}

// dateSuppressions gives the suppressions written before migration 00010 (last_at NULL) their last_at: the latest
// bounced / complained event of a message that went to the address from the same sender domain, or created_at when
// there is none (or when that is later). Events name only the recipient domain, so on a multi-recipient message every
// recipient gets the event's time: that can only keep a suppression longer, never delete it early. Recipients are
// plain addresses or, after AddressRetention, "h:" + hex HMAC; both map to the suppression key here.
func (s *Store) dateSuppressions(ctx context.Context, tx pgx.Tx) (int64, error) {
	var undated int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM suppressions WHERE last_at IS NULL`).Scan(&undated); err != nil || undated == 0 {
		return 0, err
	}
	rows, err := tx.Query(ctx, `SELECT m.recipients, m.from_addr, max(e.occurred_at) FROM events e
		JOIN messages m ON m.id = e.message_id WHERE e.type IN ('bounced', 'complained') GROUP BY m.id`)
	if err != nil {
		return 0, err
	}
	type key struct{ hash, domain string }
	latest := map[key]time.Time{}
	for rows.Next() {
		var rcpts []string
		var from string
		var at time.Time
		if err := rows.Scan(&rcpts, &from, &at); err != nil {
			rows.Close()
			return 0, err
		}
		domain := strings.ToLower(policy.DomainOf(from))
		for _, r := range rcpts {
			k := key{strings.TrimPrefix(s.hashedAddress(r), "h:"), domain}
			if at.After(latest[k]) {
				latest[k] = at
			}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	hashes, domains, times := []string{}, []string{}, []time.Time{}
	for k, at := range latest {
		hashes, domains, times = append(hashes, k.hash), append(domains, k.domain), append(times, at)
	}
	tag, err := tx.Exec(ctx, `UPDATE suppressions s SET last_at = GREATEST(s.created_at, COALESCE((
			SELECT max(ev.at) FROM unnest($1::text[], $2::text[], $3::timestamptz[]) AS ev(hash, domain, at)
			WHERE decode(ev.hash, 'hex') = s.address_hash AND ev.domain = s.sender_domain), s.created_at))
		WHERE s.last_at IS NULL`,
		hashes, domains, times)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// hashedAddress is the stored form of an address after the retention window: "h:" + hex HMAC (the same key as the
// suppression list, so an operator can still match a known address against old rows).
func (s *Store) hashedAddress(addr string) string {
	if len(addr) > 2 && addr[:2] == "h:" {
		return addr
	}
	return "h:" + hex.EncodeToString(s.addressHash(addr))
}
