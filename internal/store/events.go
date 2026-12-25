package store

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kodbrew/openoutbox/internal/policy"
	"github.com/kodbrew/openoutbox/internal/sesevents"
)

// Suppression rules.
const (
	TransientLimit    = 3                  // consecutive soft bounces before a temporary suppression
	TransientSuppress = 7 * 24 * time.Hour // how long that suppression lasts
)

// Status precedence: a later, weaker event never overwrites a stronger one (a complaint after delivery wins; a
// delivery after a complaint does not undo it).
var statusRank = map[string]int{StatusSent: 1, StatusDelivered: 2, StatusBounced: 3, StatusComplained: 4}

// eventLockWait is how long an event waits for a row that someone else holds.
const eventLockWait = 5 * time.Second

// EventResult says what ApplySESEvent did.
type EventResult struct {
	Duplicate  bool   // the event id was already applied
	Unmatched  bool   // no message found (sent by something else on the account, or already purged)
	App        string // owner application slug
	Status     string // the message status after the event
	Suppressed int    // addresses added to the suppression list
	Relay      bool   // the message came through the SMTP relay (kind relay)
	From       string // the message's envelope sender (relay: the human sender); for a delivery status notification
}

// ApplySESEvent records one SES event: message status, an event row (no addresses: only the recipient domain), and
// suppressions for hard bounces, complaints and repeated soft bounces. It is idempotent on e.ID.
// eventTypes maps SES event types to the event names of the API contract (proto Event.type): delivered, bounced,
// complained, rejected, delivery_delay. A transient bounce is "bounced" too; its detail says bounce_type=Transient.
var eventTypes = map[string]string{
	sesevents.Delivery:      "delivered",
	sesevents.Bounce:        "bounced",
	sesevents.Complaint:     "complained",
	sesevents.Reject:        "rejected",
	sesevents.DeliveryDelay: "delivery_delay",
	sesevents.Send:          "ses_accepted",
}

func (s *Store) ApplySESEvent(ctx context.Context, e sesevents.Event) (EventResult, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return EventResult{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	// The message's row is locked for the rest of the transaction. An error leaves the event for redelivery.
	if err := boundRowLock(ctx, tx, eventLockWait, rowHold); err != nil {
		return EventResult{}, err
	}

	tag, err := tx.Exec(ctx, `INSERT INTO ses_events_seen (id) VALUES ($1) ON CONFLICT DO NOTHING`, e.ID)
	if err != nil {
		return EventResult{}, err
	}
	if tag.RowsAffected() == 0 {
		return EventResult{Duplicate: true}, nil
	}

	// Find the message: by the service's id tag, else by the SES message id.
	var id, appID uuid.UUID
	var status, fromAddr, app, kind string
	q := `SELECT m.id, m.app_id, m.status, m.from_addr, a.slug, m.kind FROM messages m JOIN apps a ON a.id = m.for_app_id WHERE `
	var row pgx.Row
	if kid, perr := uuid.Parse(e.TaggedID); perr == nil {
		row = tx.QueryRow(ctx, q+`m.id = $1 FOR UPDATE OF m`, kid)
	} else {
		row = tx.QueryRow(ctx, q+`m.ses_message_id = $1 FOR UPDATE OF m`, e.SESMessageID)
	}
	if err := row.Scan(&id, &appID, &status, &fromAddr, &app, &kind); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return EventResult{Unmatched: true}, tx.Commit(ctx) // keep the dedup row
		}
		return EventResult{}, err
	}
	res := EventResult{App: app, Status: status, Relay: kind == KindRelay, From: fromAddr}
	senderDomain := policy.DomainOf(fromAddr)

	newStatus := ""
	switch e.Type {
	case sesevents.Delivery:
		newStatus = StatusDelivered
	case sesevents.Bounce:
		if e.Permanent() {
			newStatus = StatusBounced
		}
	case sesevents.Complaint:
		newStatus = StatusComplained
	}
	if newStatus != "" && statusRank[newStatus] > statusRank[status] {
		// The event may be here before the sender recorded that SES took the message, or that record was never made: then
		// this is the record. Without sent_at the message would be missing in the daily use. Not now(), which is
		// when this transaction began: the row's lock may have been waited for.
		if _, err := tx.Exec(ctx, `UPDATE messages SET status = $2, updated_at = now(), sent_at = coalesce(sent_at, clock_timestamp()),
			ses_message_id = CASE ses_message_id WHEN '' THEN $3 ELSE ses_message_id END WHERE id = $1`, id, newStatus, e.SESMessageID); err != nil {
			return EventResult{}, err
		}
		res.Status = newStatus
	}

	domains := map[string]bool{}
	for _, r := range e.Recipients {
		domains[policy.DomainOf(r)] = true
		switch {
		case e.Permanent():
			if err := s.suppressTx(ctx, tx, r, senderDomain, "bounce", nil); err != nil {
				return EventResult{}, err
			}
			res.Suppressed++
		case e.Type == sesevents.Complaint:
			if err := s.suppressTx(ctx, tx, r, senderDomain, "complaint", nil); err != nil {
				return EventResult{}, err
			}
			res.Suppressed++
		case e.Type == sesevents.Bounce: // transient or undetermined
			var n int
			if err := tx.QueryRow(ctx, `INSERT INTO transient_bounces (address_hash, sender_domain, count) VALUES ($1, $2, 1)
				ON CONFLICT (address_hash, sender_domain) DO UPDATE SET count = transient_bounces.count + 1, last_at = now()
				RETURNING count`, s.addressHash(r), senderDomain).Scan(&n); err != nil {
				return EventResult{}, err
			}
			if n >= TransientLimit {
				until := time.Now().Add(TransientSuppress)
				if err := s.suppressTx(ctx, tx, r, senderDomain, "transient", &until); err != nil {
					return EventResult{}, err
				}
				if _, err := tx.Exec(ctx, `DELETE FROM transient_bounces WHERE address_hash = $1 AND sender_domain = $2`, s.addressHash(r), senderDomain); err != nil {
					return EventResult{}, err
				}
				res.Suppressed++
			}
		case e.Type == sesevents.Delivery:
			// A delivery resets the soft-bounce streak.
			if _, err := tx.Exec(ctx, `DELETE FROM transient_bounces WHERE address_hash = $1 AND sender_domain = $2`, s.addressHash(r), senderDomain); err != nil {
				return EventResult{}, err
			}
		}
	}
	detail := []string{}
	if e.BounceType != "" {
		detail = append(detail, "bounce_type="+e.BounceType)
	}
	if e.BounceSub != "" {
		detail = append(detail, "bounce_subtype="+e.BounceSub)
	}
	for d := range domains {
		if d != "" {
			detail = append(detail, "rcpt_domain="+d)
		}
	}
	evType, ok := eventTypes[e.Type]
	if !ok {
		evType = strings.ToLower(e.Type)
	}
	if err := addEvent(ctx, tx, id, appID, evType, strings.Join(detail, " ")); err != nil {
		return EventResult{}, err
	}
	return res, tx.Commit(ctx)
}

func (s *Store) suppressTx(ctx context.Context, tx pgx.Tx, addr, senderDomain, reason string, expires *time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO suppressions (address_hash, sender_domain, masked, reason, expires_at) VALUES ($1,$2,$3,$4,$5)
		ON CONFLICT (address_hash, sender_domain) DO UPDATE SET
			-- never shorten a permanent suppression, but every new bounce / complaint restarts its 3-year window
			reason = CASE WHEN suppressions.expires_at IS NULL THEN suppressions.reason ELSE EXCLUDED.reason END,
			expires_at = CASE WHEN suppressions.expires_at IS NULL THEN NULL ELSE EXCLUDED.expires_at END,
			last_at = now()`,
		s.addressHash(addr), strings.ToLower(senderDomain), Mask(addr), reason, expires)
	return err
}

// PruneSeenEvents forgets deduplication ids older than the SQS retention.
func (s *Store) PruneSeenEvents(ctx context.Context, olderThan time.Duration) error {
	_, err := s.db.Exec(ctx, `DELETE FROM ses_events_seen WHERE seen_at < now() - $1::interval`, olderThan.String())
	return err
}

// AppRate is one application's last-24-hour reputation.
type AppRate struct {
	App        string
	Sent       int
	Bounced    int
	Complained int
	Paused     bool
}

func (r AppRate) BounceRate() float64 {
	if r.Sent == 0 {
		return 0
	}
	return float64(r.Bounced) / float64(r.Sent)
}

func (r AppRate) ComplaintRate() float64 {
	if r.Sent == 0 {
		return 0
	}
	return float64(r.Complained) / float64(r.Sent)
}

// ReputationWindow is the period the reputation gate counts live mail over.
const ReputationWindow = 24 * time.Hour

// The reputation sample, shared by every count of it (the gate, the panel's application rates, a domain's rates): live
// messages m sent within ReputationWindow, joined on rateSample, counted with rateCounts (sent, bounced, complained).
const (
	rateSample = `m.mode = 'live' AND m.sent_at > now() - interval '24 hours'`
	rateCounts = `count(m.id) FILTER (WHERE m.sent_at IS NOT NULL),
			count(m.id) FILTER (WHERE m.status = 'bounced'),
			count(m.id) FILTER (WHERE m.status = 'complained')`
)

// ReputationSnapshot is what the gate saw when it stopped an application (apps.reputation_snapshot): the counts and
// rates over ReputationWindow and the thresholds that applied. The stop's time is reputation_paused_at.
type ReputationSnapshot struct {
	Sent          int     `json:"sent"`
	Bounced       int     `json:"bounced"`
	Complained    int     `json:"complained"`
	BounceRate    float64 `json:"bounce_rate"`
	ComplaintRate float64 `json:"complaint_rate"`
	WindowHours   int     `json:"window_hours"`
	MinSent       int     `json:"min_sent"`
	BounceStop    float64 `json:"bounce_stop"`
	ComplaintStop float64 `json:"complaint_stop"`
}

func (p ReputationPolicy) snapshot(r AppRate) ReputationSnapshot {
	return ReputationSnapshot{Sent: r.Sent, Bounced: r.Bounced, Complained: r.Complained, BounceRate: r.BounceRate(),
		ComplaintRate: r.ComplaintRate(), WindowHours: int(ReputationWindow.Hours()), MinSent: p.MinSent,
		BounceStop: p.BounceStop, ComplaintStop: p.ComplaintStop}
}

// ReputationPolicy holds the stop and recovery thresholds.
type ReputationPolicy struct {
	MinSent        int     // smallest 24-hour sample for a stop
	BounceStop     float64 // 24-hour rate that stops an application
	ComplaintStop  float64
	BounceClean    float64 // an hour is clean below these (the resume lines; a stop lifts after two clean hours)
	ComplaintClean float64
	MinPaused      time.Duration // a stop lasts at least this long (two clean hourly windows)
	// AutoResumeEvery: at most one automatic resume per application in this period (default 7 days). A stop within it
	// after an automatic resume waits for an operator (reputation-reset): a bad list is not retried every few hours.
	AutoResumeEvery time.Duration
}

func (p ReputationPolicy) over(sent, bounced, complained int) string {
	if sent == 0 {
		return ""
	}
	switch {
	case float64(complained)/float64(sent) > p.ComplaintStop:
		return "complaint_rate"
	case float64(bounced)/float64(sent) > p.BounceStop:
		return "bounce_rate"
	}
	return ""
}

func (p ReputationPolicy) clean(sent, bounced, complained int) bool {
	if sent == 0 {
		return true
	}
	return float64(bounced)/float64(sent) < p.BounceClean && float64(complained)/float64(sent) < p.ComplaintClean
}

// Reputation computes every application's 24-hour rates, stops (everything but CRITICAL) an application over the
// stop thresholds with at least MinSent messages, and lifts a stop by itself once the application has been stopped
// MinPaused, its 24-hour rate is back under the stop thresholds and the two hourly windows before the last hour were
// clean (the last hour is skipped: bounces arrive late). Automation first, bounded: one automatic resume
// per AutoResumeEvery; after that ResetReputation (an operator) is needed. It returns the rates, the newly stopped and
// the newly resumed slugs; a stop that needs an operator is in the reason ("..._repeat").
func (s *Store) Reputation(ctx context.Context, p ReputationPolicy) ([]AppRate, []string, []string, error) {
	every := p.AutoResumeEvery
	if every == 0 {
		every = 7 * 24 * time.Hour
	}
	rows, err := s.db.Query(ctx, `SELECT a.slug, a.reputation_paused, a.reputation_reason, coalesce(a.reputation_paused_at < now() - $1::interval, false),
			coalesce(a.reputation_auto_resumed_at > now() - $2::interval, false),
			`+rateCounts+`,
			count(m.id) FILTER (WHERE m.sent_at <= now() - interval '1 hour' AND m.sent_at > now() - interval '2 hours'),
			count(m.id) FILTER (WHERE m.sent_at <= now() - interval '1 hour' AND m.sent_at > now() - interval '2 hours' AND m.status = 'bounced'),
			count(m.id) FILTER (WHERE m.sent_at <= now() - interval '1 hour' AND m.sent_at > now() - interval '2 hours' AND m.status = 'complained'),
			count(m.id) FILTER (WHERE m.sent_at <= now() - interval '2 hours' AND m.sent_at > now() - interval '3 hours'),
			count(m.id) FILTER (WHERE m.sent_at <= now() - interval '2 hours' AND m.sent_at > now() - interval '3 hours' AND m.status = 'bounced'),
			count(m.id) FILTER (WHERE m.sent_at <= now() - interval '2 hours' AND m.sent_at > now() - interval '3 hours' AND m.status = 'complained')
		FROM apps a LEFT JOIN messages m ON m.for_app_id = a.id AND `+rateSample+`
		GROUP BY a.slug, a.reputation_paused, a.reputation_reason, a.reputation_paused_at, a.reputation_auto_resumed_at ORDER BY a.slug`,
		p.MinPaused.String(), every.String())
	if err != nil {
		return nil, nil, nil, err
	}
	type row struct {
		AppRate
		longEnough    bool
		recentAuto    bool
		reason        string
		h1s, h1b, h1c int
		h2s, h2b, h2c int
	}
	var all []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.App, &r.Paused, &r.reason, &r.longEnough, &r.recentAuto, &r.Sent, &r.Bounced, &r.Complained,
			&r.h1s, &r.h1b, &r.h1c, &r.h2s, &r.h2b, &r.h2c); err != nil {
			rows.Close()
			return nil, nil, nil, err
		}
		all = append(all, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, nil, err
	}
	var rates []AppRate
	var stopped, resumed []string
	for _, r := range all {
		switch {
		case !r.Paused && r.Sent >= p.MinSent:
			if reason := p.over(r.Sent, r.Bounced, r.Complained); reason != "" {
				if r.recentAuto {
					reason += "_repeat" // stopped again within AutoResumeEvery of an automatic resume: an operator decides
				}
				// The rates as they are now, kept with the stop: the panel shows what stopped it, not later rates.
				if _, err := s.db.Exec(ctx, `UPDATE apps SET reputation_paused = true, reputation_reason = $2, reputation_paused_at = now(),
					reputation_snapshot = $3 WHERE slug = $1 AND NOT reputation_paused`, r.App, reason, p.snapshot(r.AppRate)); err != nil {
					return nil, nil, nil, err
				}
				r.Paused = true
				stopped = append(stopped, r.App)
			}
		case r.Paused && r.longEnough && !r.recentAuto && !strings.HasSuffix(r.reason, "_repeat") && p.over(r.Sent, r.Bounced, r.Complained) == "" &&
			p.clean(r.h1s, r.h1b, r.h1c) && p.clean(r.h2s, r.h2b, r.h2c):
			if _, err := s.db.Exec(ctx, `UPDATE apps SET reputation_paused = false, reputation_reason = '', reputation_paused_at = NULL,
				reputation_snapshot = NULL, reputation_auto_resumed_at = now() WHERE slug = $1 AND reputation_paused`, r.App); err != nil {
				return nil, nil, nil, err
			}
			r.Paused = false
			resumed = append(resumed, r.App)
		}
		rates = append(rates, r.AppRate)
	}
	return rates, stopped, resumed, nil
}

// ResetReputation lifts an application's reputation pause.
func (s *Store) ResetReputation(ctx context.Context, slug string) error {
	tag, err := s.db.Exec(ctx, `UPDATE apps SET reputation_paused = false, reputation_reason = '', reputation_paused_at = NULL,
		reputation_snapshot = NULL WHERE slug = $1`, slug)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}
