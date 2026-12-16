// Package retention runs the store's retention windows on the leader: by default content after 7 days, addresses
// after 30, message rows after 13 months, suppressions 3 years after the last bounce or complaint. The mode and the
// periods come from the environment and may be changed at runtime through the admin API (settings table); every run
// reads the effective values. Every run writes one summary line, retention.run, with the rows per class and the
// periods used; a failure writes retention.error. Alert on retention.error and on no retention.run for 25 hours.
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
	RetentionWith(ctx context.Context, now time.Time, w store.RetentionWindows, dryRun bool) (store.RetentionCounts, error)
}

type Job struct {
	Store Store
	Log   *slog.Logger
	Mode  Mode // used when Settings is nil, with the default periods
	// Settings returns the effective settings; it is called at every run, so a change made in the admin UI applies at
	// the next run without a restart.
	Settings func(ctx context.Context) (Config, error)
	Interval time.Duration // default 1 hour
	Now      func() time.Time
}

func (j *Job) config(ctx context.Context) (Config, error) {
	if j.Settings != nil {
		return j.Settings(ctx)
	}
	return Config{Mode: j.Mode, ContentDays: 7, HashDays: 30, RowsDays: 396, SuppressionDays: 1096}, nil
}

// RunOnce applies the windows once and logs the summary line. In mode off it does nothing.
func (j *Job) RunOnce(ctx context.Context) error {
	now := time.Now
	if j.Now != nil {
		now = j.Now
	}
	started := time.Now()
	cfg, err := j.config(ctx)
	if err != nil {
		j.Log.ErrorContext(ctx, "retention settings unreadable", obs.Err(err), slog.String("event", "retention.error"))
		return err
	}
	if cfg.Mode == Off {
		return nil
	}
	c, err := j.Store.RetentionWith(ctx, now(), cfg.Windows(), cfg.Mode != On)
	if err != nil {
		j.Log.ErrorContext(ctx, "retention run failed", obs.Err(err), slog.String("event", "retention.error"),
			slog.String("mode", string(cfg.Mode)))
		return err
	}
	j.Log.InfoContext(ctx, "retention run", slog.String("event", "retention.run"), slog.String("mode", string(cfg.Mode)),
		slog.Int("content_days", cfg.ContentDays), slog.Int("hash_days", cfg.HashDays), slog.Int("rows_days", cfg.RowsDays),
		slog.Int("suppression_days", cfg.SuppressionDays),
		slog.Int64("content_purged", c.ContentPurged), slog.Int64("addresses_reduced", c.AddressesReduced),
		slog.Int64("messages_deleted", c.MessagesDeleted), slog.Int64("suppressions_expired", c.SuppressionsExpire),
		slog.Int64("suppressions_aged", c.SuppressionsAged), slog.Int64("suppressions_dated", c.SuppressionsDated),
		slog.Int64("transient_cleared", c.TransientCleared), slog.Int64("duration_ms", time.Since(started).Milliseconds()))
	return nil
}

// Run runs the job while leader() is true: once soon after becoming leader, then every Interval. With Settings, the
// mode is read at every run (off skips the run); without, mode off stops the job.
func (j *Job) Run(ctx context.Context, leader func() bool) {
	if j.Settings == nil && j.Mode == Off {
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
