// Package feedback consumes SES delivery events from the SQS queue (SES configuration set → SNS → SQS) and keeps the
// application reputations. No inbound webhook: the leader long-polls the queue (through the egress proxy, if any).
package feedback

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"
	"unicode"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sqs"

	"github.com/kodbrew/openoutbox/internal/dsn"
	"github.com/kodbrew/openoutbox/internal/obs"
	"github.com/kodbrew/openoutbox/internal/sesevents"
	"github.com/kodbrew/openoutbox/internal/store"
)

// SQS is the part of the SQS client the consumer uses.
type SQS interface {
	ReceiveMessage(ctx context.Context, in *sqs.ReceiveMessageInput, opts ...func(*sqs.Options)) (*sqs.ReceiveMessageOutput, error)
	DeleteMessage(ctx context.Context, in *sqs.DeleteMessageInput, opts ...func(*sqs.Options)) (*sqs.DeleteMessageOutput, error)
}

// Thresholds. SES reviews an account at 5 % bounces or 0.1 % complaints; the service stops the offending application
// (everything but CRITICAL) before the account is at risk, and opens it again by itself once two hourly windows are
// under the resume lines. There is no separate warning.
type Thresholds struct {
	MinSent        int           // smallest 24-hour sample for a stop (default 100)
	BounceStop     float64       // default 0.04
	ComplaintStop  float64       // default 0.0008
	BounceClean    float64       // default 0.02 (the resume line: an hour below it is clean)
	ComplaintClean float64       // default 0.0005
	MinPaused      time.Duration // default 2h: two clean hourly windows
	// AutoResumeEvery: one automatic resume per application in this period (default 7 days); then an operator.
	AutoResumeEvery time.Duration
}

// Policy is the store's reputation policy with the defaults filled in (the admin API shows these values).
func (t Thresholds) Policy() store.ReputationPolicy {
	p := store.ReputationPolicy{MinSent: t.MinSent, BounceStop: t.BounceStop, ComplaintStop: t.ComplaintStop,
		BounceClean: t.BounceClean, ComplaintClean: t.ComplaintClean, MinPaused: t.MinPaused, AutoResumeEvery: t.AutoResumeEvery}
	if p.MinSent == 0 {
		p.MinSent = 100
	}
	if p.BounceStop == 0 {
		p.BounceStop = 0.04
	}
	if p.ComplaintStop == 0 {
		p.ComplaintStop = 0.0008
	}
	if p.BounceClean == 0 {
		p.BounceClean = 0.02
	}
	if p.ComplaintClean == 0 {
		p.ComplaintClean = 0.0005
	}
	if p.MinPaused == 0 {
		p.MinPaused = 2 * time.Hour
	}
	if p.AutoResumeEvery == 0 {
		p.AutoResumeEvery = 7 * 24 * time.Hour
	}
	return p
}

type Consumer struct {
	SQS        SQS
	QueueURL   string
	Store      *store.Store
	Log        *slog.Logger
	Metrics    obs.Metrics
	Thresholds Thresholds
	// WaitSeconds is the long-poll time (0 = 20 s; negative = no wait, for tests).
	WaitSeconds int32
	// DSN writes delivery status notifications for bounced relay mail (nil: none; SES forwarding covers the domain).
	DSN *dsn.Notifier
}

// Poll receives one batch and applies it. A message is deleted from the queue only after it was applied (or found not
// to be an SES event); a database error leaves it for redelivery after the visibility timeout.
func (c *Consumer) Poll(ctx context.Context) (int, error) {
	wait := int32(20)
	if c.WaitSeconds != 0 {
		wait = max(c.WaitSeconds, 0)
	}
	out, err := c.SQS.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{
		QueueUrl: aws.String(c.QueueURL), MaxNumberOfMessages: 10, WaitTimeSeconds: wait, VisibilityTimeout: 60,
	})
	if err != nil {
		return 0, err
	}
	applied := 0
	for _, m := range out.Messages {
		ev, perr := sesevents.Parse([]byte(aws.ToString(m.Body)))
		if perr != nil {
			c.Log.WarnContext(ctx, "queue message is not an SES event, dropped", slog.String("event", "feedback.not_ses"))
			c.delete(ctx, m.ReceiptHandle)
			continue
		}
		res, err := c.Store.ApplySESEvent(ctx, ev)
		if err != nil {
			c.Log.ErrorContext(ctx, "ses event not applied, left for redelivery", obs.Err(err), slog.String("event", "feedback.error"),
				slog.String("type", ev.Type))
			continue
		}
		c.delete(ctx, m.ReceiptHandle)
		if res.Duplicate {
			continue
		}
		applied++
		c.Metrics.Feedback(ctx, ev.Type, res.App)
		attrs := []any{slog.String("event", EventName(ev.Type)), slog.String("app", res.App), slog.String("ses_message_id", ev.SESMessageID),
			slog.String("status", res.Status), slog.Int("suppressed", res.Suppressed), slog.Bool("unmatched", res.Unmatched)}
		if ev.BounceType != "" {
			attrs = append(attrs, slog.String("bounce_type", ev.BounceType), slog.String("bounce_subtype", ev.BounceSub))
		}
		switch ev.Type {
		case sesevents.Bounce, sesevents.Complaint, sesevents.Reject:
			c.Log.WarnContext(ctx, "ses feedback", attrs...)
			// The event is applied and deleted first: a failed report is logged (relay.dsn_failed) and not retried by
			// redelivery, so a store or SQS problem can never send the same report twice.
			if ev.Type == sesevents.Bounce && res.Relay && c.DSN.Wants(res.From) {
				// It may wait long for room in the sending limits: the events behind it do not wait with it.
				obs.Go(ctx, "bounce-report", func(ctx context.Context) { _ = c.DSN.Notify(ctx, ev, res.From, res.App) })
			}
		case sesevents.Delivery:
			// Info, so an application can see its delivery in the logs (one line per delivered message).
			c.Log.InfoContext(ctx, "ses feedback", attrs...)
		default:
			c.Log.DebugContext(ctx, "ses feedback", attrs...)
		}
	}
	return applied, nil
}

// EventName turns an SES event type into a log event name: "Bounce" → "feedback.bounce", "DeliveryDelay" →
// "feedback.delivery_delay". Event names are lower snake case segments joined by dots (log queries rely on it).
func EventName(sesType string) string {
	var b strings.Builder
	b.WriteString("feedback.")
	for i, r := range sesType {
		switch {
		case unicode.IsUpper(r):
			if i > 0 {
				b.WriteByte('_')
			}
			b.WriteRune(unicode.ToLower(r))
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return b.String()
}

func (c *Consumer) delete(ctx context.Context, receipt *string) {
	if _, err := c.SQS.DeleteMessage(ctx, &sqs.DeleteMessageInput{QueueUrl: aws.String(c.QueueURL), ReceiptHandle: receipt}); err != nil {
		c.Log.WarnContext(ctx, "queue message not deleted", obs.Err(err), slog.String("event", "feedback.delete_failed"))
	}
}

// CheckReputation computes the 24-hour rates, records them as metrics, stops applications over the thresholds and
// reopens those whose last two hours were clean. Both changes are logged as audit lines (alerts read them).
func (c *Consumer) CheckReputation(ctx context.Context) error {
	rates, stopped, resumed, err := c.Store.Reputation(ctx, c.Thresholds.Policy())
	if err != nil {
		return err
	}
	for _, r := range rates {
		c.Metrics.Reputation(ctx, r.App, r.BounceRate(), r.ComplaintRate(), r.Paused)
	}
	for _, app := range stopped {
		c.Log.ErrorContext(ctx, "application sending stopped: reputation threshold", slog.String("event", "reputation.paused"),
			slog.String("app", app), slog.String("actor", obs.App))
	}
	for _, app := range resumed {
		c.Log.WarnContext(ctx, "application sending resumed: two clean hours", slog.String("event", "reputation.resumed"),
			slog.String("app", app), slog.String("actor", obs.App))
	}
	return nil
}

// Run polls while leader() is true, checks reputations every 5 minutes and forgets old dedup ids daily.
func (c *Consumer) Run(ctx context.Context, leader func() bool) {
	var nextRep, nextPrune time.Time
	for ctx.Err() == nil {
		if !leader() {
			select {
			case <-ctx.Done():
				return
			case <-time.After(2 * time.Second):
			}
			continue
		}
		if now := time.Now(); now.After(nextRep) {
			if err := c.CheckReputation(ctx); err != nil && !errors.Is(err, context.Canceled) {
				c.Log.ErrorContext(ctx, "reputation check failed", obs.Err(err), slog.String("event", "reputation.error"))
			}
			nextRep = now.Add(5 * time.Minute)
		}
		if now := time.Now(); now.After(nextPrune) {
			_ = c.Store.PruneSeenEvents(ctx, 15*24*time.Hour) // SQS keeps a message at most 14 days
			nextPrune = now.Add(24 * time.Hour)
		}
		if c.QueueURL == "" {
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Minute):
			}
			continue
		}
		if _, err := c.Poll(ctx); err != nil && ctx.Err() == nil {
			c.Log.WarnContext(ctx, "sqs receive failed", obs.Err(err), slog.String("event", "feedback.receive_failed"))
			select {
			case <-ctx.Done():
				return
			case <-time.After(10 * time.Second):
			}
		}
	}
}
