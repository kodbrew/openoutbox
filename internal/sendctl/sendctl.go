// Package sendctl is the sending state shared by every replica (the send_control row): the leader's queue sender and
// the SMTP relay obey one pause / warmup state, and the SES account's daily quota is split between them.
//
// Failure rule: when the row cannot be read or locked, nothing is sent (the relay answers 451, the queue does not pick).
package sendctl

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/sesv2"

	"github.com/kodbrew/openoutbox/internal/limiter"
	"github.com/kodbrew/openoutbox/internal/obs"
	"github.com/kodbrew/openoutbox/internal/store"
)

// Shares splits the SES account's 24-hour quota: the relay gets a fixed share, the queue the rest after a safety margin.
type Shares struct {
	Margin          float64 // kept free of both shares (0.03)
	RelayDaily      int     // the relay's share, recipients per rolling 24 hours (5000)
	FallbackAccount float64 // used until the account quota has been read once (OPENOUTBOX_ACCOUNT_DAILY, 50000)
}

// Account is the account quota in force: the last value read from SES, or the fallback.
func (s Shares) Account(c store.SendControl) float64 {
	if c.AccountMax24h > 0 {
		return c.AccountMax24h
	}
	return s.FallbackAccount
}

// App is the queue's daily share: account × (1 − margin) − the relay's share, never below zero.
func (s Shares) App(c store.SendControl) int {
	return max(0, int(math.Floor(s.Account(c)*(1-s.Margin)))-s.RelayDaily)
}

// ToControl turns the row into the limiter's state machine.
func ToControl(c store.SendControl) limiter.Control {
	return limiter.Control{State: limiter.State(c.State), ResumeAt: c.ResumeAt, WarmStart: c.WarmStart, Cooldown: c.Cooldown}
}

func setControl(r *store.SendControl, c limiter.Control) {
	r.State, r.ResumeAt, r.WarmStart, r.Cooldown = string(c.State), c.ResumeAt, c.WarmStart, c.Cooldown
}

// Shared reads and changes the send_control row.
type Shared struct {
	Store       *store.Store
	Limits      limiter.Config // the same configuration as the leader's limiter (rates, warmup, cooldowns)
	Shares      Shares
	LockTimeout time.Duration // longest wait for another replica's row lock (2s)
	CacheFor    time.Duration // a read is reused this long (1s)
	Log         *slog.Logger

	mu     sync.Mutex
	row    store.SendControl
	readAt time.Time
	cached bool
}

// ErrUnreadable wraps a failure to read or lock the row; callers fail closed on it.
var ErrUnreadable = errors.New("send_control unreadable")

func (s *Shared) lockTimeout() time.Duration {
	if s.LockTimeout > 0 {
		return s.LockTimeout
	}
	return 2 * time.Second
}

func (s *Shared) cacheFor() time.Duration {
	if s.CacheFor > 0 {
		return s.CacheFor
	}
	return time.Second
}

// Current returns the row (read at most CacheFor ago) and its state machine advanced to now.
func (s *Shared) Current(ctx context.Context, now time.Time) (store.SendControl, limiter.Control, error) {
	s.mu.Lock()
	if s.cached && now.Sub(s.readAt) < s.cacheFor() && !now.Before(s.readAt) {
		row := s.row
		s.mu.Unlock()
		return row, s.advanced(row, now), nil
	}
	s.mu.Unlock()
	row, err := s.Store.ReadSendControl(ctx)
	if err != nil {
		return store.SendControl{}, limiter.Control{}, errors.Join(ErrUnreadable, err)
	}
	s.remember(row, now)
	return row, s.advanced(row, now), nil
}

func (s *Shared) advanced(row store.SendControl, now time.Time) limiter.Control {
	return limiter.FromControl(s.Limits, ToControl(row), now).Control(now)
}

func (s *Shared) remember(row store.SendControl, now time.Time) {
	s.mu.Lock()
	s.row, s.readAt, s.cached = row, now, true
	s.mu.Unlock()
}

// RateFactor is the fraction of the full rate the shared state allows at now (0 while paused).
func (s *Shared) RateFactor(c limiter.Control, now time.Time) float64 {
	return limiter.RateFactor(s.Limits, c, now)
}

// apply locks the row, runs op on a limiter in the row's state (and on the row itself), and writes the result back.
func (s *Shared) apply(ctx context.Context, now time.Time, op func(*limiter.Limiter, *store.SendControl)) (limiter.Control, error) {
	row, err := s.Store.UpdateSendControl(ctx, s.lockTimeout(), func(r *store.SendControl) error {
		l := limiter.FromControl(s.Limits, ToControl(*r), now)
		op(l, r)
		setControl(r, l.Control(now))
		return nil
	})
	if err != nil {
		return limiter.Control{}, errors.Join(ErrUnreadable, err)
	}
	s.remember(row, now)
	return ToControl(row), nil
}

// Throttle records an SES rate or account error seen by either path: every replica pauses.
func (s *Shared) Throttle(ctx context.Context, now time.Time) (limiter.Control, error) {
	return s.apply(ctx, now, func(l *limiter.Limiter, _ *store.SendControl) { l.OnThrottle(now) })
}

// AccountQuota records SES's own "daily quota exceeded": every replica pauses until the window frees room.
func (s *Shared) AccountQuota(ctx context.Context, now, until time.Time) (limiter.Control, error) {
	return s.apply(ctx, now, func(l *limiter.Limiter, _ *store.SendControl) { l.OnQuotaExceeded(now, until) })
}

// Pause stops all sending until Resume; who and why are kept on the row and logged as the audit line.
func (s *Shared) Pause(ctx context.Context, now time.Time, by, reason string) (limiter.Control, error) {
	if by == "" || reason == "" {
		return limiter.Control{}, errors.New("sendctl: pause needs who and why")
	}
	c, err := s.apply(ctx, now, func(l *limiter.Limiter, r *store.SendControl) {
		l.Pause(now)
		r.ManualBy, r.ManualReason = by, reason
	})
	if err == nil {
		s.Log.Warn("sending paused by an operator", slog.String("by", by), slog.String("reason", reason),
			slog.String("event", "sender.manual_pause"))
	}
	return c, err
}

// Resume ends a manual pause with a warmup.
func (s *Shared) Resume(ctx context.Context, now time.Time, by, reason string) (limiter.Control, error) {
	if by == "" || reason == "" {
		return limiter.Control{}, errors.New("sendctl: resume needs who and why")
	}
	var was limiter.State
	c, err := s.apply(ctx, now, func(l *limiter.Limiter, r *store.SendControl) {
		was = l.Snapshot(now).State
		l.Resume(now)
		r.ManualBy, r.ManualReason = by, reason
	})
	if err == nil {
		s.Log.Warn("sending resumed by an operator", slog.String("by", by), slog.String("reason", reason),
			slog.String("from", string(was)), slog.String("event", "sender.manual_resume"))
	}
	return c, err
}

// AccountAPI is the part of the SES v2 client the quota reader uses.
type AccountAPI interface {
	GetAccount(ctx context.Context, in *sesv2.GetAccountInput, opts ...func(*sesv2.Options)) (*sesv2.GetAccountOutput, error)
}

// RefreshAccount reads the account's 24-hour quota from SES and stores it. On failure the last value read (or the
// fallback) stays in force and the failure is logged.
func (s *Shared) RefreshAccount(ctx context.Context, api AccountAPI, now time.Time) error {
	out, err := api.GetAccount(ctx, &sesv2.GetAccountInput{})
	var max24 float64
	if err == nil && out != nil && out.SendQuota != nil {
		max24 = out.SendQuota.Max24HourSend
	}
	if err != nil || max24 <= 0 {
		if err == nil {
			err = errors.New("sendctl: GetAccount returned no 24-hour quota")
		}
		last := store.SendControl{}
		if row, _, rerr := s.Current(ctx, now); rerr == nil {
			last = row
		}
		s.Log.Warn("ses account quota not read, keeping the last value", obs.Err(err),
			slog.Float64("account_daily", s.Shares.Account(last)), slog.String("event", "sender.account_read_failed"))
		return err
	}
	_, err = s.Store.UpdateSendControl(ctx, s.lockTimeout(), func(r *store.SendControl) error {
		if r.AccountMax24h != max24 {
			s.Log.Info("ses account quota read", slog.Float64("max_24h", max24), slog.Float64("previous", r.AccountMax24h),
				slog.String("event", "sender.account_quota"))
		}
		r.AccountMax24h, r.AccountReadAt = max24, now
		return nil
	})
	return err
}

// RunAccountRefresh refreshes the account quota every interval while leader() is true, first soon after leading.
func (s *Shared) RunAccountRefresh(ctx context.Context, api AccountAPI, leader func() bool, interval time.Duration) {
	if interval <= 0 {
		interval = 15 * time.Minute
	}
	t := time.NewTicker(10 * time.Second)
	defer t.Stop()
	var next time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			if !leader() || now.Before(next) {
				continue
			}
			rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			if err := s.RefreshAccount(rctx, api, now); err != nil {
				next = now.Add(time.Minute)
			} else {
				next = now.Add(interval)
			}
			cancel()
		}
	}
}
