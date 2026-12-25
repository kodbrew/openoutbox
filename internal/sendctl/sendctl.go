// Package sendctl is the sending state shared by every replica (the send_control row): the leader's queue sender and
// the SMTP relay obey one pause / warmup state, share the SES account's rate and its daily quota (limits.go), and take
// turns within that rate (pace.go).
//
// Failure rule: when the row cannot be read or locked, nothing is sent (the relay answers 451, the queue does not pick).
package sendctl

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/sesv2"

	"github.com/kodbrew/openoutbox/internal/limiter"
	"github.com/kodbrew/openoutbox/internal/obs"
	"github.com/kodbrew/openoutbox/internal/store"
)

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
	Limits      limiter.Config // the state machine (warmup, cooldowns), as in the leader's limiter; MaxRate is not used
	Settings    Settings       // the environment's part of the limits
	LockTimeout time.Duration  // longest wait for another replica's row lock (2s)
	CacheFor    time.Duration  // a read is reused this long (1s)
	SESTimeout  time.Duration  // longest wait for GetAccount (30s)
	Log         *slog.Logger

	failure atomic.Pointer[string] // the account read failure last logged (RefreshAccount)

	mu     sync.Mutex
	row    store.SendControl
	readAt time.Time
	cached bool
}

// ErrUnreadable wraps a failure to read or lock the row; callers fail closed on it.
var ErrUnreadable = errors.New("send_control unreadable")

// dbTimeout bounds one read or change of the row, also when the network to the database is gone and nobody answers.
const dbTimeout = 10 * time.Second

func (s *Shared) lockTimeout() time.Duration {
	if s.LockTimeout > 0 {
		return s.LockTimeout
	}
	return 2 * time.Second
}

func (s *Shared) accountTimeout() time.Duration {
	if s.SESTimeout > 0 {
		return s.SESTimeout
	}
	return 30 * time.Second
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
	rctx, cancel := context.WithTimeout(ctx, dbTimeout)
	defer cancel()
	row, err := s.Store.ReadSendControl(rctx)
	if err != nil {
		return store.SendControl{}, limiter.Control{}, errors.Join(ErrUnreadable, err)
	}
	s.remember(row, now)
	return row, s.advanced(row, now), nil
}

// Forget drops the cached row: it was changed on another connection of this process.
func (s *Shared) Forget() {
	s.mu.Lock()
	s.cached = false
	s.mu.Unlock()
}

// machine is the state machine's configuration with the rate that applies now.
func (s *Shared) machine(row store.SendControl) limiter.Config {
	cfg := s.Limits
	cfg.MaxRate = s.Settings.Rate(row).Applied
	return cfg
}

func (s *Shared) advanced(row store.SendControl, now time.Time) limiter.Control {
	return limiter.FromControl(s.machine(row), ToControl(row), now).Control(now)
}

func (s *Shared) remember(row store.SendControl, now time.Time) {
	s.mu.Lock()
	s.row, s.readAt, s.cached = row, now, true
	s.mu.Unlock()
}

// apply locks the row, runs op on a limiter in the row's state (and on the row itself), and writes the result back.
func (s *Shared) apply(ctx context.Context, now time.Time, op func(*limiter.Limiter, *store.SendControl)) (limiter.Control, error) {
	ctx, cancel := context.WithTimeout(ctx, dbTimeout)
	defer cancel()
	row, err := s.Store.UpdateSendControl(ctx, s.lockTimeout(), func(r *store.SendControl) error {
		l := limiter.FromControl(s.machine(*r), ToControl(*r), now)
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

// RefreshAccount reads the account's sending rate and 24-hour quota from SES and stores them. Each value stands on its
// own: one that SES does not give keeps its last value (or stays unread) and the other is stored. A failure is stored
// with its time, returned, and logged once until it changes or a read goes well.
func (s *Shared) RefreshAccount(ctx context.Context, api AccountAPI, now time.Time) error {
	rctx, cancel := context.WithTimeout(ctx, s.accountTimeout())
	out, err := api.GetAccount(rctx, &sesv2.GetAccountInput{})
	cancel()
	var rate, daily float64
	if err == nil && out != nil && out.SendQuota != nil {
		rate, daily = out.SendQuota.MaxSendRate, out.SendQuota.Max24HourSend
	}
	rateOK, dailyOK := usable(rate), usable(daily) || daily == SESUnlimited
	if err == nil && !rateOK {
		err = errors.New("sendctl: GetAccount returned no sending rate")
	}
	if err == nil && !dailyOK {
		err = errors.New("sendctl: GetAccount returned no 24-hour quota")
	}
	// The write has a time of its own: a call to SES that hung until its end must still be recorded.
	wctx, cancel := context.WithTimeout(ctx, dbTimeout)
	defer cancel()
	var before store.SendControl
	row, werr := s.Store.UpdateSendControl(wctx, s.lockTimeout(), func(r *store.SendControl) error {
		before = *r
		if rateOK {
			r.AccountMaxRate, r.AccountRateReadAt = rate, now
		}
		if dailyOK {
			r.AccountMax24h, r.AccountReadAt = daily, now
		}
		if err != nil {
			r.AccountFailedAt = now
		}
		return nil
	})
	if werr != nil { // nothing changed: what was in force stays, as far as it can be read
		err = errors.Join(err, werr)
		if row, _, cerr := s.Current(wctx, time.Now()); cerr == nil {
			s.logFailure(err, "the values were not stored: "+s.failureNote(false, row), &row)
		} else {
			s.logFailure(err, "the shared state cannot be read or written: nothing is sent", nil)
		}
		return err
	}
	s.remember(row, now)
	if row.AccountMaxRate != before.AccountMaxRate || row.AccountMax24h != before.AccountMax24h {
		s.Log.Info("ses account limits read", slog.Float64("max_rate", row.AccountMaxRate), slog.Float64("previous_rate", before.AccountMaxRate),
			slog.Float64("max_24h", row.AccountMax24h), slog.Float64("previous_24h", before.AccountMax24h),
			slog.String("event", "sender.account_quota"))
	}
	if err != nil {
		s.logFailure(err, s.failureNote(rateOK, row), &row)
		return err
	}
	s.failure.Store(nil)
	return nil
}

// failureNote says what applies instead of the value that could not be read.
func (s *Shared) failureNote(rateOK bool, row store.SendControl) string {
	l := s.Settings.Rate(row)
	switch {
	case rateOK || l.SES > 0:
		return "the last value read stays"
	case l.Source == SourceNotRead:
		return "the rate was never read and none is configured: sending at 1 per second"
	}
	return "the rate was never read: the configured rate is used as it is"
}

// logFailure logs one line per kind of failure; row is the state in force, nil when unknown.
func (s *Shared) logFailure(err error, note string, row *store.SendControl) {
	if last := s.failure.Swap(&note); last != nil && *last == note {
		return // a retry of the same failure
	}
	attrs := []any{obs.Err(err), slog.String("in_use", note), slog.String("event", "sender.account_read_failed")}
	if row != nil {
		l := s.Settings.Rate(*row)
		attrs = append(attrs, slog.Float64("rate", l.Applied), slog.String("rate_source", string(l.Source)))
	}
	s.Log.Warn("ses account limits not read", attrs...)
}

// RunAccountRefresh refreshes the account's limits every interval while leader() is true, first soon after leading.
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
			if err := s.RefreshAccount(ctx, api, now); err != nil {
				next = now.Add(time.Minute)
			} else {
				next = now.Add(interval)
			}
		}
	}
}
