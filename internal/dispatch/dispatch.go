// Package dispatch is the sender: the single leader replica that takes messages off the queue in priority order and
// hands them to SES within the global rate limit.
package dispatch

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"sync/atomic"
	"time"

	"github.com/kodbrew/openoutbox/internal/limiter"
	"github.com/kodbrew/openoutbox/internal/mimemsg"
	"github.com/kodbrew/openoutbox/internal/obs"
	"github.com/kodbrew/openoutbox/internal/policy"
	"github.com/kodbrew/openoutbox/internal/sched"
	"github.com/kodbrew/openoutbox/internal/sendctl"
	"github.com/kodbrew/openoutbox/internal/ses"
	"github.com/kodbrew/openoutbox/internal/store"
)

const leaseName = "sender"

type Config struct {
	Holder       string        // this replica's id (hostname + random)
	LeaseTTL     time.Duration // 15s
	Poll         time.Duration // idle poll interval, 250ms
	DailyQuota   int           // the queue's share of the SES daily quota, without Control
	BulkShare    float64       // BULK's share of the queue's daily share (0.3)
	BulkStop     float64       // BULK waits once the queue has used this part of its daily share (0.8)
	Backoff      []time.Duration
	MaxAge       time.Duration // a message older than this fails instead of retrying (24h)
	SendTimeout  time.Duration // one SES call (30s)
	StuckAfter   time.Duration // "sending" older than this is swept (5m)
	ConfigSetFor func(app string) string
	HoldMax      time.Duration // a claimed message is put back if the limiter asks for a longer wait (2s)
	Metrics      obs.Metrics   // zero value: no-op
	// Control, when set, is the sending state shared with the SMTP relay (send_control): it is read before every pick
	// (cached 1s), SES throttles are written to it, and it gives the rate and the queue's daily share. Unreadable: no pick.
	Control *sendctl.Shared
	// PausedLongAfter: a shared paused or manual state older than this is logged as sender.paused_long (30m).
	PausedLongAfter time.Duration
}

func (c *Config) defaults() {
	if c.LeaseTTL == 0 {
		c.LeaseTTL = 15 * time.Second
	}
	if c.Poll == 0 {
		c.Poll = 250 * time.Millisecond
	}
	if c.DailyQuota == 0 {
		c.DailyQuota = 45000
	}
	if c.BulkShare == 0 {
		c.BulkShare = 0.3
	}
	if c.BulkStop == 0 {
		c.BulkStop = 0.8
	}
	if len(c.Backoff) == 0 {
		c.Backoff = []time.Duration{10 * time.Second, time.Minute, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour}
	}
	if c.MaxAge == 0 {
		c.MaxAge = 24 * time.Hour
	}
	if c.SendTimeout == 0 {
		c.SendTimeout = 30 * time.Second
	}
	if c.StuckAfter == 0 {
		c.StuckAfter = 5 * time.Minute
	}
	if c.HoldMax == 0 {
		c.HoldMax = 2 * time.Second
	}
	if c.PausedLongAfter == 0 {
		c.PausedLongAfter = 30 * time.Minute
	}
}

type Dispatcher struct {
	cfg     Config
	store   *store.Store
	limiter *limiter.Limiter
	picker  *sched.Picker
	sender  ses.Sender
	log     *slog.Logger
	now     func() time.Time

	leader     atomic.Bool
	nextLease  time.Time
	nextSweep  time.Time
	nextWeight time.Time
	nextDepth  time.Time
	nextLong   time.Time
	quotaHold  bool    // the queue paused itself because its daily share is used up,
	heldShare  float64 // which was this large: another share ends the pause
}

func New(cfg Config, st *store.Store, l *limiter.Limiter, p *sched.Picker, s ses.Sender, log *slog.Logger) *Dispatcher {
	cfg.defaults()
	return &Dispatcher{cfg: cfg, store: st, limiter: l, picker: p, sender: s, log: log, now: time.Now}
}

// Leader reports whether this replica held the lease at its last check.
func (d *Dispatcher) Leader() bool { return d.leader.Load() }

// Run sends until ctx ends, then releases the lease.
func (d *Dispatcher) Run(ctx context.Context) error {
	defer func() {
		d.cfg.Metrics.NoDailyUse()
		if d.leader.Load() {
			rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			_ = d.store.ReleaseLease(rctx, leaseName, d.cfg.Holder)
		}
	}()
	for {
		if err := ctx.Err(); err != nil {
			return nil
		}
		wait, err := d.Step(ctx)
		if err != nil && ctx.Err() == nil {
			d.log.Error("sender step failed", obs.Err(err), slog.String("event", "sender.error"))
			wait = time.Second
		}
		if wait > 0 {
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(wait):
			}
		}
	}
}

// Step does one unit of work and returns how long to wait before the next one.
func (d *Dispatcher) Step(ctx context.Context) (time.Duration, error) {
	now := d.now()
	if !now.Before(d.nextLease) {
		ok, err := d.store.TryLease(ctx, leaseName, d.cfg.Holder, d.cfg.LeaseTTL)
		if err != nil {
			d.leader.Store(false)
			d.cfg.Metrics.NoDailyUse()
			return time.Second, err
		}
		if ok != d.leader.Load() {
			d.log.Info("sender leadership changed", slog.Bool("leader", ok), slog.String("event", "sender.leader"))
		}
		d.leader.Store(ok)
		d.nextLease = now.Add(d.cfg.LeaseTTL / 3)
	}
	if !d.leader.Load() {
		d.cfg.Metrics.NoDailyUse() // only the leader reports it
		return time.Second, nil
	}
	if !now.Before(d.nextSweep) {
		n, err := d.store.SweepStuck(ctx, d.cfg.StuckAfter)
		if err != nil {
			return time.Second, err
		}
		if n > 0 {
			d.log.Warn("messages failed with unknown outcome", slog.Int("count", n), slog.String("event", "message.unknown_outcome"))
		}
		d.nextSweep = now.Add(time.Minute)
	}
	if !now.Before(d.nextDepth) {
		if depth, err := d.store.QueueDepth(ctx); err == nil {
			for p, n := range depth {
				d.cfg.Metrics.QueueDepth(ctx, p, n)
			}
		}
		d.dailyUse(ctx, now)
		d.nextDepth = now.Add(15 * time.Second)
	}
	if !now.Before(d.nextWeight) {
		if w, err := d.store.Weights(ctx); err == nil {
			d.picker.SetWeights(w)
		}
		d.nextWeight = now.Add(30 * time.Second)
	}

	share, total := float64(d.cfg.DailyQuota), math.Inf(1) // the queue's daily share, and the whole account's limit
	if d.cfg.Control != nil {
		row, c, err := d.cfg.Control.Current(ctx, now)
		if err != nil { // fail closed: without the shared state nothing is sent
			d.log.Error("sending state unreadable, not sending", obs.Err(err), slog.String("event", "sender.control_unreadable"))
			return time.Second, nil
		}
		rate, daily := d.cfg.Control.Settings.Rate(row), d.cfg.Control.Settings.Daily(row)
		share, total = daily.Queue, daily.Applied
		if d.quotaHold && share != d.heldShare { // the limit changed: check again whether there is room
			d.quotaHold = false
			d.limiter.LiftQuota(now)
		}
		d.limiter.SetRate(rate.Applied, rate.Queue/rate.Applied, now)
		d.limiter.SetControl(c, now)
		d.pausedLong(now, row, c)
	}

	if snap := d.limiter.Snapshot(now); snap.State != limiter.Normal && snap.State != limiter.Warmup {
		if snap.State == limiter.Manual {
			return time.Second, nil
		}
		return min(time.Until(snap.ResumeAt), 5*time.Second), nil
	}
	d.quotaHold = false

	// Daily quota (the queue's share), counted in recipients over the rolling 24 hours; relay mail has its own share. The
	// total counts too: relay mail is in it also when this replica runs without the relay.
	used, err := d.store.SentUsage(ctx, now)
	if err != nil {
		return time.Second, err
	}
	if float64(used.App) >= share || float64(used.Total()) >= total {
		d.holdForQuota(now, used, share)
		return time.Second, nil
	}
	bulk, err := d.store.BulkInWindow(ctx, now)
	if err != nil {
		return time.Second, err
	}
	// Bulk has its own part of the share, and waits first when the share runs short: the rest is kept for critical and
	// transactional mail. Both ends come back by themselves as the window frees room.
	bulkAllowed := float64(bulk) < share*d.cfg.BulkShare && float64(used.App) < share*d.cfg.BulkStop

	heads, err := d.store.Heads(ctx)
	if err != nil {
		return time.Second, err
	}
	sh := make([]sched.Head, len(heads))
	byKey := map[string]store.Head{}
	for i, h := range heads {
		sh[i] = sched.Head{Priority: sched.Priority(h.Priority), App: h.AppSlug, Oldest: h.Oldest}
		byKey[key(h.Priority, h.AppSlug)] = h
	}
	pick, ok := d.picker.Pick(now, sh, bulkAllowed)
	if !ok {
		return d.cfg.Poll, nil
	}
	head := byKey[key(int(pick.Priority), pick.App)]
	msg, err := d.store.Claim(ctx, head.Priority, head.AppID)
	if errors.Is(err, store.ErrNotFound) {
		return 0, nil
	}
	if err != nil {
		return time.Second, err
	}
	// A message that would pass the limit waits for room. One larger than the whole share is sent all the same, as long
	// as the share is not used up: it could never fit.
	if n := float64(len(msg.Recipients)); n <= share && (float64(used.App)+n > share || float64(used.Total())+n > total) {
		d.holdForQuota(now, used, share)
		return time.Second, d.store.Requeue(context.WithoutCancel(ctx), msg.ID)
	}
	// One send is one obs job: a span linked to the request that queued the message, the SES call as a child
	// span (obs.Transport), job.finished at debug when it went well. The job's error is only a database error.
	var wait time.Duration
	err = obs.Run(ctx, obs.JobSend, msg.TraceCarrier, func(jctx context.Context) error {
		var derr error
		wait, derr = d.deliver(jctx, msg)
		return derr
	}, obs.WithJobID(msg.ID.String()))
	return wait, err
}

// holdForQuota pauses the queue until the rolling window frees room, or the share changes.
func (d *Dispatcher) holdForQuota(now time.Time, used store.Usage, share float64) {
	resumeAt := used.AppFrees
	if float64(used.App) < share || resumeAt.IsZero() {
		resumeAt = used.Frees()
	}
	if resumeAt.IsZero() {
		resumeAt = now.Add(time.Hour)
	}
	d.quotaHold, d.heldShare = true, share
	d.limiter.OnQuotaExceeded(now, resumeAt)
	d.log.Warn("daily quota share used up", slog.Int("sent", used.App), slog.Int("sent_total", used.Total()),
		slog.Float64("share", share), slog.Time("resume_at", resumeAt), slog.String("event", "sender.quota"))
}

// dailyUse reports how much of the applied daily limit queue and relay used, for the operator's alert. Without a real
// limit (never read from SES, or an unlimited quota) there is nothing to report.
func (d *Dispatcher) dailyUse(ctx context.Context, now time.Time) {
	if d.cfg.Control == nil {
		return
	}
	row, _, err := d.cfg.Control.Current(ctx, now)
	daily := d.cfg.Control.Settings.Daily(row)
	if err != nil || daily.Source == sendctl.SourceSetting || math.IsInf(daily.Applied, 0) {
		d.cfg.Metrics.NoDailyUse()
		return
	}
	if used, err := d.store.SentUsage(ctx, now); err == nil {
		d.cfg.Metrics.DailyUse(used.Total(), daily.Applied)
	}
}

func key(p int, app string) string { return string(rune('0'+p)) + app }

// takeRoom waits for the queue's share of the rate and then for the account's room, which the relay also uses. It
// returns 0 when n recipients may be sent now. After HoldMax it gives up, so that a more urgent message can go first,
// and returns how long the queue should rest before the next pick.
func (d *Dispatcher) takeRoom(ctx context.Context, n int) (time.Duration, error) {
	until := d.now().Add(d.cfg.HoldMax)
	taken := false
	for {
		var w time.Duration
		var err error
		if !taken {
			w = d.limiter.AcquireN(d.now(), n)
			taken = w == 0
		}
		if taken && d.cfg.Control != nil {
			w, err = d.cfg.Control.TakeQueue(context.WithoutCancel(ctx), d.now(), n)
		}
		if w == 0 && err == nil {
			return 0, nil
		}
		if err != nil || d.now().Add(w).After(until) || ctx.Err() != nil {
			if taken {
				d.limiter.Release(n)
			}
			return max(time.Millisecond, min(w, d.cfg.HoldMax)), err
		}
		select {
		case <-ctx.Done():
		case <-time.After(w):
		}
	}
}

// deliver sends one claimed message. Database updates after the SES call ignore ctx cancellation so a shutdown never
// leaves a sent message in "sending".
func (d *Dispatcher) deliver(ctx context.Context, m store.Outgoing) (time.Duration, error) {
	dbctx := context.WithoutCancel(ctx)
	if wait, err := d.takeRoom(ctx, len(m.Recipients)); wait > 0 || err != nil {
		return wait, errors.Join(err, d.store.Requeue(dbctx, m.ID))
	}

	attachments := make([]mimemsg.Attachment, len(m.Attachments))
	for i, a := range m.Attachments {
		attachments[i] = mimemsg.Attachment(a)
	}
	raw, err := mimemsg.Build(mimemsg.Message{
		ID: m.ID.String(), FromAddr: m.FromAddr, FromName: m.FromName, To: m.Recipients, ReplyTo: m.ReplyTo,
		Subject: m.Subject, Text: m.Text, HTML: m.HTML, Attachments: attachments, Headers: m.Headers, Date: d.now(),
	})
	if err != nil { // validated at Send time; a failure here is a bug, not worth retrying
		return 0, d.store.Fail(dbctx, m.ID, store.StatusFailed, "build: "+err.Error())
	}
	cs := ""
	if d.cfg.ConfigSetFor != nil {
		cs = d.cfg.ConfigSetFor(m.ForAppSlug)
	}
	sctx, cancel := context.WithTimeout(dbctx, d.cfg.SendTimeout)
	start := d.now()
	sesID, err := d.sender.Send(sctx, ses.Raw{From: m.FromAddr, To: m.Recipients, Data: raw, ConfigurationSet: cs,
		Tags: map[string]string{ses.TagApp: m.ForAppSlug, ses.TagMessage: m.ID.String()}})
	cancel()
	attrs := []any{slog.String("message_id", m.ID.String()), slog.String("app", m.ForAppSlug), slog.Int("priority", m.Priority),
		slog.String("rcpt_domain", policy.DomainOf(m.Recipients[0])), slog.Int("rcpt_count", len(m.Recipients)),
		slog.Int64("duration_ms", d.now().Sub(start).Milliseconds()), slog.Int("attempt", m.Attempts)}

	if err == nil {
		d.log.InfoContext(ctx, "message sent", append(attrs, slog.String("event", "message.sent"), slog.String("ses_message_id", sesID))...)
		d.cfg.Metrics.Message(ctx, m.ForAppSlug, m.Priority, store.StatusSent)
		return 0, d.store.MarkSent(dbctx, m.ID, sesID)
	}
	kind := ses.KindOf(err)
	attrs = append(attrs, obs.Err(err))
	obs.SetErrorType(ctx, "ses."+kind.String())
	now := d.now()
	switch kind {
	case ses.KindThrottled:
		d.throttle(ctx, now)
		d.cfg.Metrics.Throttle(ctx, "throttled")
		d.log.WarnContext(ctx, "ses rate exceeded, sending paused", append(attrs, slog.String("event", "sender.throttled"))...)
		return 0, d.store.Requeue(dbctx, m.ID)
	case ses.KindQuota:
		_, resumeAt, qerr := d.store.SentInWindow(dbctx, now)
		if qerr != nil || resumeAt.IsZero() || resumeAt.Before(now) {
			resumeAt = now.Add(time.Hour)
		}
		d.accountQuota(ctx, now, resumeAt)
		d.cfg.Metrics.Throttle(ctx, "quota")
		d.log.WarnContext(ctx, "ses daily quota exceeded, sending paused", append(attrs, slog.String("event", "sender.quota"))...)
		return 0, d.store.Requeue(dbctx, m.ID)
	case ses.KindAccount:
		d.throttle(ctx, now)
		d.cfg.Metrics.Throttle(ctx, "account")
		d.log.ErrorContext(ctx, "ses account cannot send, sending paused", append(attrs, slog.String("event", "sender.account"))...)
		return 0, d.store.Requeue(dbctx, m.ID)
	case ses.KindRejected:
		d.log.WarnContext(ctx, "message rejected by ses", append(attrs, slog.String("event", "message.rejected"))...)
		d.cfg.Metrics.Message(ctx, m.ForAppSlug, m.Priority, store.StatusRejected)
		return 0, d.store.Fail(dbctx, m.ID, store.StatusRejected, err.Error())
	}
	// Transient: back off (the last step repeats) until the message is MaxAge old.
	delay := d.cfg.Backoff[int(math.Min(float64(m.Attempts-1), float64(len(d.cfg.Backoff)-1)))]
	if now.Add(delay).Sub(m.CreatedAt) > d.cfg.MaxAge {
		d.log.ErrorContext(ctx, "message failed after retries", append(attrs, slog.String("event", "message.failed"))...)
		d.cfg.Metrics.Message(ctx, m.ForAppSlug, m.Priority, store.StatusFailed)
		return 0, d.store.Fail(dbctx, m.ID, store.StatusFailed, err.Error())
	}
	d.log.WarnContext(ctx, "ses call failed, will retry", append(attrs, slog.String("event", "message.retry"), slog.Duration("retry_in", delay))...)
	return 0, d.store.Retry(dbctx, m.ID, now.Add(delay), err.Error())
}

// throttle pauses this replica at once and every replica through the shared state. A failed write keeps the local
// pause (the next read of the shared state may lift it; the relay then meets SES's throttle itself).
func (d *Dispatcher) throttle(ctx context.Context, now time.Time) {
	d.limiter.OnThrottle(now)
	if d.cfg.Control == nil {
		return
	}
	c, err := d.cfg.Control.Throttle(context.WithoutCancel(ctx), now)
	if err != nil {
		d.log.ErrorContext(ctx, "sending state not written", obs.Err(err), slog.String("event", "sender.control_write_failed"))
		return
	}
	d.limiter.SetControl(c, now)
}

// accountQuota is SES's own daily quota error: the whole account is out, so every replica pauses.
func (d *Dispatcher) accountQuota(ctx context.Context, now, until time.Time) {
	d.limiter.OnQuotaExceeded(now, until)
	if d.cfg.Control == nil {
		return
	}
	c, err := d.cfg.Control.AccountQuota(context.WithoutCancel(ctx), now, until)
	if err != nil {
		d.log.ErrorContext(ctx, "sending state not written", obs.Err(err), slog.String("event", "sender.control_write_failed"))
		return
	}
	d.limiter.SetControl(c, now)
}

// pausedLong logs, at most every 5 minutes, a shared paused or manual state older than PausedLongAfter (an alert).
func (d *Dispatcher) pausedLong(now time.Time, row store.SendControl, c limiter.Control) {
	if (c.State != limiter.Paused && c.State != limiter.Manual) || now.Sub(row.ChangedAt) < d.cfg.PausedLongAfter || now.Before(d.nextLong) {
		return
	}
	d.nextLong = now.Add(5 * time.Minute)
	d.log.Error("sending has been stopped for a long time", slog.String("state", string(c.State)), slog.Time("since", row.ChangedAt),
		slog.String("manual_by", row.ManualBy), slog.String("manual_reason", row.ManualReason), slog.String("event", "sender.paused_long"))
}
