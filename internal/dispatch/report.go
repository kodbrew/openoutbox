package dispatch

import (
	"context"
	"log/slog"
	"time"

	"github.com/kodbrew/openoutbox/internal/limiter"
	"github.com/kodbrew/openoutbox/internal/obs"
)

const (
	reportEvery   = 15 * time.Second
	reportTimeout = 3 * time.Second // of each read
)

// Report keeps the queue's gauges and the sender's state up to date until ctx ends. Every replica runs it, beside its
// sender and not inside a step: these values must not fall silent when the sender is stuck.
func (d *Dispatcher) Report(ctx context.Context) {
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

// report reads each value on its own. One that cannot be read is not reported: an old value would look like a queue
// that is well. The reads wait for no row lock.
func (d *Dispatcher) report(ctx context.Context) {
	oldest, err := reported(ctx, d, "queue.oldest_age", d.store.OldestDue)
	if err != nil {
		oldest = nil
	}
	d.cfg.Metrics.QueueOldestAge(oldest)
	depth, err := reported(ctx, d, "queue.depth", d.store.QueueDepth)
	if err != nil {
		depth = nil
	}
	d.cfg.Metrics.QueueDepth(depth)
	if d.cfg.Control == nil {
		return
	}
	state, err := reported(ctx, d, "sender.state", d.state)
	if err != nil {
		state = ""
	}
	d.cfg.Metrics.State(string(state))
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

func reported[T any](ctx context.Context, d *Dispatcher, metric string, read func(context.Context) (T, error)) (T, error) {
	rctx, cancel := context.WithTimeout(ctx, reportTimeout)
	defer cancel()
	v, err := read(rctx)
	if err != nil && ctx.Err() == nil {
		d.log.Warn("metric not reported", slog.String("metric", metric), obs.Err(err), slog.String("event", "sender.report_failed"))
	}
	return v, err
}
