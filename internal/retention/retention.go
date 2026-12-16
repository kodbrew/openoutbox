// Package retention runs the store's retention windows on the leader: content after 7 days, addresses after 30,
// message rows after 13 months. Every run writes one summary line, retention.run, with the rows per class;
// a failure writes retention.error. Alert on retention.error and on no retention.run for 25 hours.
package retention

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/kodbrew/openoutbox/internal/obs"
	"github.com/kodbrew/openoutbox/internal/store"
)

// Mode is OPENOUTBOX_RETENTION: off, dry-run (count only; the default) or on.
type Mode string

const (
	Off    Mode = "off"
	DryRun Mode = "dry-run"
	On     Mode = "on"
)

// ParseMode reads OPENOUTBOX_RETENTION; empty means dry-run.
func ParseMode(v string) (Mode, error) {
	switch Mode(v) {
	case "", DryRun:
		return DryRun, nil
	case On, Off:
		return Mode(v), nil
	}
	return "", fmt.Errorf("OPENOUTBOX_RETENTION: %q is not off, dry-run or on", v)
}

// Store is the part of the store the job uses.
type Store interface {
	Retention(ctx context.Context, now time.Time, dryRun bool) (store.RetentionCounts, error)
}

type Job struct {
	Store    Store
	Log      *slog.Logger
	Mode     Mode
	Interval time.Duration // default 1 hour
	Now      func() time.Time
}

// RunOnce applies the windows once and logs the summary line.
func (j *Job) RunOnce(ctx context.Context) error {
	now := time.Now
	if j.Now != nil {
		now = j.Now
	}
	started := time.Now()
	c, err := j.Store.Retention(ctx, now(), j.Mode != On)
	if err != nil {
		j.Log.ErrorContext(ctx, "retention run failed", obs.Err(err), slog.String("event", "retention.error"),
			slog.String("mode", string(j.Mode)))
		return err
	}
	j.Log.InfoContext(ctx, "retention run", slog.String("event", "retention.run"), slog.String("mode", string(j.Mode)),
		slog.Int64("content_purged", c.ContentPurged), slog.Int64("addresses_reduced", c.AddressesReduced),
		slog.Int64("messages_deleted", c.MessagesDeleted), slog.Int64("suppressions_expired", c.SuppressionsExpire),
		slog.Int64("suppressions_aged", c.SuppressionsAged), slog.Int64("suppressions_dated", c.SuppressionsDated),
		slog.Int64("transient_cleared", c.TransientCleared), slog.Int64("duration_ms", time.Since(started).Milliseconds()))
	return nil
}

// Run runs the job while leader() is true: once soon after becoming leader, then every Interval.
func (j *Job) Run(ctx context.Context, leader func() bool) {
	if j.Mode == Off {
		return
	}
	interval := j.Interval
	if interval <= 0 {
		interval = time.Hour
	}
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	var next time.Time
	for {
		if leader() && time.Now().After(next) {
			if err := j.RunOnce(ctx); err != nil && ctx.Err() == nil {
				next = time.Now().Add(10 * time.Minute) // retry sooner after a failure
			} else {
				next = time.Now().Add(interval)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
