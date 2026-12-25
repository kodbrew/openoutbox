// Package dispatch is the sender: the single leader replica that takes messages off the queue in priority order and
// hands them to SES within the global rate limit.
package dispatch

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"math"
	"slices"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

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
	SweepEvery   time.Duration // how often (1m)
	DBTimeout    time.Duration // one database call of a step (5s): longer means a held lock, or a database out of reach
	ConfigSetFor func(app string) string
	HoldMax      time.Duration // the longest wait for a message's turn; then the queue picks again (2s)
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
	if c.SweepEvery == 0 {
		c.SweepEvery = time.Minute
	}
	if c.DBTimeout == 0 {
		c.DBTimeout = 5 * time.Second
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
	leaseUntil time.Time // the lease is surely this replica's until then
	nextSweep  time.Time
	nextWeight time.Time
	nextDaily  time.Time
	nextLong   time.Time
	held       map[uuid.UUID]time.Time // messages that could not be claimed, left out of the pick until then
	slowUntil  time.Time               // the heads are looked up class by class until then
	resting    map[int]time.Time       // a class whose heads took too long is left out until then
	headsOf    func(ctx context.Context, classes []int, room int, skip ...uuid.UUID) ([]store.Head, error)
	quotaHold  bool    // the queue paused itself because its daily share is used up,
	heldShare  float64 // which was this large: another share ends the pause
}

func New(cfg Config, st *store.Store, l *limiter.Limiter, p *sched.Picker, s ses.Sender, log *slog.Logger) *Dispatcher {
	cfg.defaults()
	return &Dispatcher{cfg: cfg, store: st, limiter: l, picker: p, sender: s, log: log, now: time.Now, held: map[uuid.UUID]time.Time{},
		resting: map[int]time.Time{}, headsOf: st.HeadsOf}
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

// bounded is one database call of a step. Its limit ends the wait for a lock that someone holds, or for a database that
// does not answer: without one the leader would hang there, lose its lease, and the next leader would hang as well.
func bounded[T any](ctx context.Context, d *Dispatcher, call func(context.Context) (T, error)) (T, error) {
	return within(ctx, d.cfg.DBTimeout, call)
}

func within[T any](ctx context.Context, limit time.Duration, call func(context.Context) (T, error)) (T, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	return call(ctx)
}

// heldFor is how long a message that could not be claimed is left out.
const heldFor = 10 * time.Second

// Step does one unit of work and returns how long to wait before the next one.
func (d *Dispatcher) Step(ctx context.Context) (time.Duration, error) {
	now := d.now()
	if !now.Before(d.nextLease) {
		ok, err := bounded(ctx, d, func(ctx context.Context) (bool, error) {
			return d.store.TryLease(ctx, leaseName, d.cfg.Holder, d.cfg.LeaseTTL)
		})
		if err != nil {
			d.leader.Store(false)
			d.cfg.Metrics.NoDailyUse()
			return time.Second, err
		}
		if ok != d.leader.Load() {
			d.log.Info("sender leadership changed", slog.Bool("leader", ok), slog.String("event", "sender.leader"))
		}
		d.leader.Store(ok)
		d.nextLease, d.leaseUntil = now.Add(d.cfg.LeaseTTL/3), now.Add(d.cfg.LeaseTTL)
	}
	if !d.leader.Load() {
		d.cfg.Metrics.NoDailyUse() // only the leader reports it
		return time.Second, nil
	}
	if !now.Before(d.nextSweep) {
		n, err := bounded(ctx, d, func(ctx context.Context) (int, error) { return d.store.SweepStuck(ctx, d.cfg.StuckAfter) })
		if err != nil { // the next one takes them; the queue goes on
			d.log.Error("messages left in sending not swept", obs.Err(err), slog.String("event", "sender.sweep_failed"))
		}
		if n > 0 {
			d.log.Warn("messages failed with unknown outcome", slog.Int("count", n), slog.String("event", "message.unknown_outcome"))
		}
		d.nextSweep = now.Add(d.cfg.SweepEvery)
	}
	if !now.Before(d.nextDaily) {
		d.dailyUse(ctx, now)
		d.nextDaily = now.Add(15 * time.Second)
	}
	if !now.Before(d.nextWeight) {
		if w, err := bounded(ctx, d, d.store.Weights); err == nil {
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
	used, err := d.sentUsage(ctx, now)
	if err != nil {
		return time.Second, err
	}
	room := math.Floor(min(share-float64(used.App), total-float64(used.Total())))
	if room < 1 {
		d.holdForQuota(now, used, share)
		return time.Second, nil
	}
	// Bulk has its own part of the share, and waits first when the share runs short: the rest is kept for critical and
	// transactional mail. Both ends come back by themselves as the window frees room.
	bulkAllowed := float64(used.Bulk) < share*d.cfg.BulkShare && float64(used.App) < share*d.cfg.BulkStop

	// A message that does not fit in the room left waits until the window frees more, or the limit is raised; smaller ones go on.
	heads, err := d.heads(ctx, now, int(min(room, store.AnySize)))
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
	// The turn comes before the claim: a message that waits stays queued, whatever happens to this replica meanwhile.
	if rest, err := d.takeRoom(ctx, head.Recipients); rest > 0 || err != nil {
		return rest, err
	}
	msg, err := d.claim(ctx, head.ID)
	if errors.Is(err, store.ErrNotFound) { // no longer queued, or someone holds its row: the others go on
		d.held[head.ID] = now.Add(heldFor)
		return 0, nil
	}
	if err != nil {
		return time.Second, err
	}
	// One send is one obs job: a span linked to the request that queued the message, the SES call as a child
	// span (obs.Transport), job.finished at debug when it went well. The job's error is only a database error.
	return 0, obs.Run(ctx, obs.JobSend, msg.TraceCarrier, func(jctx context.Context) error { return d.deliver(jctx, msg) },
		obs.WithJobID(msg.ID.String()))
}

// slowFor is how long the classes are looked up one by one after a lookup that took too long.
const slowFor = time.Minute

var allClasses = []int{int(sched.Critical), int(sched.Transactional), int(sched.Bulk)}

// heads is what may be sent now, without the messages that could not be claimed a moment ago.
//
// A lookup can take longer than its limit when the database is slow, or when very many messages that may not go yet are
// in front. Trying the same again would send nothing, for as long as that lasts. So for a while the classes are looked up
// one by one, critical mail first, each with more time than all had together. A class that takes long ends the step's
// lookups, what was found goes out, and the class rests for four times as long as it took, so that the others go on.
// Critical mail that was found, however long that took, does not rest: it goes before the others anyway, and they are
// looked up in the time that is left.
//
// All of it must end well within the lease (15 s), which is renewed at the start of each of these steps: a class gets
// 1.5 times the limit (7.5 s), and all together twice the limit (10 s). "Long" is a quarter of the limit (1.25 s).
func (d *Dispatcher) heads(ctx context.Context, now time.Time, room int) ([]store.Head, error) {
	maps.DeleteFunc(d.held, func(_ uuid.UUID, until time.Time) bool { return !now.Before(until) })
	lookup := func(limit time.Duration, classes ...int) ([]store.Head, error) {
		return within(ctx, limit, func(ctx context.Context) ([]store.Head, error) {
			return d.headsOf(ctx, classes, room, slices.Collect(maps.Keys(d.held))...)
		})
	}
	tooSlow := func(err error) bool { return errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil }
	if !now.Before(d.slowUntil) {
		hs, err := lookup(d.cfg.DBTimeout, allClasses...)
		if tooSlow(err) {
			d.slowUntil, d.nextLease = d.now().Add(slowFor), time.Time{}
			clear(d.resting)
		}
		return hs, err
	}
	d.nextLease = time.Time{} // renew it before the next lookup
	var out []store.Head
	var used time.Duration
	for _, class := range allClasses {
		if now.Before(d.resting[class]) {
			continue
		}
		start := d.now()
		hs, err := lookup(min(d.cfg.DBTimeout*3/2, d.cfg.DBTimeout*2-used), class)
		if err != nil && !tooSlow(err) {
			return nil, err
		}
		out = append(out, hs...)
		took := d.now().Sub(start)
		used += took
		if err == nil && took <= d.cfg.DBTimeout/4 {
			continue
		}
		rests := class != int(sched.Critical) || len(hs) == 0
		d.log.Error("looking up the waiting mail of a class takes long", slog.Int("priority", class), slog.Bool("left_out", rests),
			slog.Int64("duration_ms", took.Milliseconds()), slog.Bool("timeout", err != nil), slog.String("event", "sender.lookup_slow"))
		if rests {
			d.resting[class] = d.now().Add(4 * took)
			break
		}
	}
	return out, nil
}

func (d *Dispatcher) sentUsage(ctx context.Context, now time.Time) (store.Usage, error) {
	return bounded(ctx, d, func(ctx context.Context) (store.Usage, error) { return d.store.SentUsage(ctx, now) })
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
	if used, err := d.sentUsage(ctx, now); err == nil {
		d.cfg.Metrics.DailyUse(used.Total(), daily.Applied)
	}
}

func key(p int, app string) string { return string(rune('0'+p)) + app }

// takeRoom waits for the queue's share of the rate and then for the message's turn in the account's, which the relay
// also uses. It returns 0 when n recipients must be sent now. When that takes longer than HoldMax it gives up, so that a
// more urgent message can go first, and returns how long the queue should rest before the next pick.
func (d *Dispatcher) takeRoom(ctx context.Context, n int) (time.Duration, error) {
	until := d.now().Add(d.cfg.HoldMax)
	rest := func(w time.Duration) time.Duration { return max(time.Millisecond, min(w, d.cfg.HoldMax)) }
	for w := d.limiter.AcquireN(d.now(), n); w > 0; w = d.limiter.AcquireN(d.now(), n) {
		if d.now().Add(w).After(until) {
			return rest(w), nil
		}
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(w):
		}
	}
	if d.cfg.Control == nil {
		return 0, nil
	}
	w, err := d.cfg.Control.Take(ctx, n, until.Sub(d.now()))
	if w == 0 && err == nil {
		return 0, nil
	}
	d.limiter.Release(n)
	return rest(w), err
}

// claim marks the message as being sent, right before the call to SES. When the answer is lost (the database went away)
// the message may be claimed all the same: it goes back to the queue, since SES was not called. The claim's own id keeps
// that from touching a message another leader claimed, when this replica was away for longer than its lease.
func (d *Dispatcher) claim(ctx context.Context, id uuid.UUID) (store.Outgoing, error) {
	cctx, cancel := context.WithDeadline(context.WithoutCancel(ctx), d.leaseUntil)
	defer cancel()
	claimID := uuid.New()
	msg, err := d.store.Claim(cctx, id, claimID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		_ = d.giveBack(ctx, id, claimID, d.now().Add(d.cfg.StuckAfter))
	}
	return msg, err
}

// giveBack returns a claimed message that SES did not take to the queue.
func (d *Dispatcher) giveBack(ctx context.Context, id, claimID uuid.UUID, until time.Time) error {
	return d.record(ctx, until, func(ctx context.Context) error { return d.store.Requeue(ctx, id, claimID) })
}

// record writes what became of a claimed message, and tries again while the database is away: a message left in
// "sending" ends as failed with an unknown outcome.
func (d *Dispatcher) record(ctx context.Context, until time.Time, write func(context.Context) error) error {
	return store.Persist(ctx, until, func(ctx context.Context) error {
		if err := write(ctx); !errors.Is(err, store.ErrNotFound) {
			return err
		}
		return nil // the claim has ended: an earlier try went through but its answer was lost, or the sweep was first
	})
}

// deliver sends one claimed message, whose turn it is. Database updates after the SES call ignore ctx cancellation so a
// shutdown never leaves a sent message in "sending".
func (d *Dispatcher) deliver(ctx context.Context, m store.Outgoing) error {
	dbctx := context.WithoutCancel(ctx)
	until := d.now().Add(d.cfg.StuckAfter) // past that, another leader's sweep has the last word
	fail := func(status, reason string) error {
		return d.record(ctx, until, func(ctx context.Context) error { return d.store.Fail(ctx, m.ID, m.ClaimID, status, reason) })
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
		return fail(store.StatusFailed, "build: "+err.Error())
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
		return d.record(ctx, until, func(wctx context.Context) error {
			err := d.store.MarkSent(wctx, m.ID, m.ClaimID, sesID)
			if errors.Is(err, store.ErrNotFound) {
				d.log.WarnContext(ctx, "message accepted by ses but not recorded as sent: its claim was over",
					slog.String("message_id", m.ID.String()), slog.String("ses_message_id", sesID), slog.String("event", "message.sent_not_recorded"))
			}
			return err
		})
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
		return d.giveBack(ctx, m.ID, m.ClaimID, until)
	case ses.KindQuota:
		used, qerr := d.sentUsage(dbctx, now)
		resumeAt := used.Frees()
		if qerr != nil || resumeAt.IsZero() || resumeAt.Before(now) {
			resumeAt = now.Add(time.Hour)
		}
		d.accountQuota(ctx, now, resumeAt)
		d.cfg.Metrics.Throttle(ctx, "quota")
		d.log.WarnContext(ctx, "ses daily quota exceeded, sending paused", append(attrs, slog.String("event", "sender.quota"))...)
		return d.giveBack(ctx, m.ID, m.ClaimID, until)
	case ses.KindAccount:
		d.throttle(ctx, now)
		d.cfg.Metrics.Throttle(ctx, "account")
		d.log.ErrorContext(ctx, "ses account cannot send, sending paused", append(attrs, slog.String("event", "sender.account"))...)
		return d.giveBack(ctx, m.ID, m.ClaimID, until)
	case ses.KindRejected:
		d.log.WarnContext(ctx, "message rejected by ses", append(attrs, slog.String("event", "message.rejected"))...)
		d.cfg.Metrics.Message(ctx, m.ForAppSlug, m.Priority, store.StatusRejected)
		return fail(store.StatusRejected, err.Error())
	}
	// Transient: back off (the last step repeats) until the message is MaxAge old. One that waited that long for a limit
	// still gets every step.
	delay := d.cfg.Backoff[int(math.Min(float64(m.Attempts-1), float64(len(d.cfg.Backoff)-1)))]
	if m.Attempts > len(d.cfg.Backoff) && now.Add(delay).Sub(m.CreatedAt) > d.cfg.MaxAge {
		d.log.ErrorContext(ctx, "message failed after retries", append(attrs, slog.String("event", "message.failed"))...)
		d.cfg.Metrics.Message(ctx, m.ForAppSlug, m.Priority, store.StatusFailed)
		return fail(store.StatusFailed, err.Error())
	}
	d.log.WarnContext(ctx, "ses call failed, will retry", append(attrs, slog.String("event", "message.retry"), slog.Duration("retry_in", delay))...)
	return d.record(ctx, until, func(ctx context.Context) error {
		return d.store.Retry(ctx, m.ID, m.ClaimID, now.Add(delay), err.Error())
	})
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
