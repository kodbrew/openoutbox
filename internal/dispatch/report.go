package dispatch

import (
	"context"
	"log/slog"
	"time"

	"github.com/kodbrew/openoutbox/internal/limiter"
	"github.com/kodbrew/openoutbox/internal/obs"
	"github.com/kodbrew/openoutbox/internal/store"
)

const (
	reportEvery   = 15 * time.Second
	reportTimeout = 3 * time.Second // of each read,
	countTimeout  = 5 * time.Second // but counting the waiting mail takes longer the more there is
)

// Report keeps the queue's gauges and the sender's state up to date until ctx ends. Every replica runs it, beside its
// sender and not inside a step: these values must not fall silent when the sender is stuck.
func (d *Dispatcher) Report(ctx context.Context) {
	obs.Go(ctx, "daily-use", d.keepDailyUse)
	t := time.NewTicker(reportEvery)
	defer t.Stop()
	for {
		d.report(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// keepDailyUse keeps what the store knows of the last 24 hours up to date on every replica. After a day with very much
// mail the first read takes many seconds, and a replica that takes over the lead could not send until then.
func (d *Dispatcher) keepDailyUse(ctx context.Context) {
	t := time.NewTicker(reportEvery)
	defer t.Stop()
	for {
		// An error is the sender's to report; what was read until then stays.
		_, _ = within(ctx, reportEvery, func(ctx context.Context) (store.Usage, error) { return d.store.SentUsage(ctx, d.now()) })
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// report reads each value on its own. One that cannot be read is not reported: an old value would look like a queue
// that is well. The reads wait for no row lock.
func (d *Dispatcher) report(ctx context.Context) {
	oldest := map[int]time.Duration{}
	for _, class := range allClasses { // each on its own: very many planned retries of one must not hide the others
		age, err := reported(ctx, d, "queue.oldest_age", reportTimeout, func(ctx context.Context) (time.Duration, error) { return d.store.OldestDue(ctx, class) })
		if err == nil {
			oldest[class] = age
		}
	}
	d.cfg.Metrics.QueueOldestAge(oldest)
	if d.cfg.Control != nil {
		state, err := reported(ctx, d, "sender.state", reportTimeout, d.state)
		if err != nil {
			state = ""
		}
		d.cfg.Metrics.State(string(state))
	}
	depth, err := reported(ctx, d, "queue.depth", countTimeout, d.store.QueueDepth)
	if err != nil {
		depth = nil
	}
	d.cfg.Metrics.QueueDepth(depth)
}

// state is the state every replica shares, except that the leader may have used up the queue's part of the daily limit.
func (d *Dispatcher) state(ctx context.Context) (limiter.State, error) {
	now := d.now()
	_, c, err := d.cfg.Control.Current(ctx, now)
	if err != nil {
		return "", err
	}
	if (c.State == limiter.Normal || c.State == limiter.Warmup) && d.Leader() && d.limiter.Snapshot(now).State == limiter.PausedQuota {
		return limiter.PausedQuota, nil
	}
	return c.State, nil
}

func reported[T any](ctx context.Context, d *Dispatcher, metric string, limit time.Duration, read func(context.Context) (T, error)) (T, error) {
	v, err := within(ctx, limit, read)
	if err != nil && ctx.Err() == nil {
		d.log.Warn("metric not reported", slog.String("metric", metric), obs.Err(err), slog.String("event", "sender.report_failed"))
	}
	return v, err
}
