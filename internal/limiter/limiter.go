// Package limiter holds the service's global sending rate and its pause state.
//
// One limiter exists per process; only the leader's limiter sends. States:
//
//	Normal       sending at the maximum rate (SetRate changes it while running)
//	Paused       SES said "rate exceeded": nothing is sent, in any class, until the cooldown ends
//	Warmup       after a cooldown or a manual resume: WarmupStart per second, doubled every WarmupStep up to the
//	             maximum rate; at least one step long
//	PausedQuota  the daily quota is used up: nothing is sent until the rolling window frees room; then Normal
//	Manual       an operator paused sending in the panel; only Resume ends it
//
// Each throttle while Paused or Warmup doubles the next cooldown (CooldownBase, capped at CooldownMax); reaching Normal
// resets it. All methods take the current time so tests drive a virtual clock.
package limiter

import (
	"math"
	"sync"
	"time"
)

type State string

const (
	Normal      State = "normal"
	Paused      State = "paused"
	Warmup      State = "warmup"
	PausedQuota State = "paused_quota"
	Manual      State = "manual"
)

type Config struct {
	MaxRate      float64       // recipients per second in Normal, until SetRate changes it
	WarmupStart  float64       // first warmup rate
	WarmupStep   time.Duration // the warmup rate doubles after each step
	CooldownBase time.Duration // first pause after a throttle
	CooldownMax  time.Duration
	// OnChange, when set, is called (with the limiter's lock held: do not call back into it) on every state change.
	OnChange func(from, to State, at time.Time)
}

// Snapshot is the limiter's state at one moment.
type Snapshot struct {
	State    State
	Rate     float64   // current recipients per second, all shares together (0 while paused)
	ResumeAt time.Time // when a timed pause ends; zero otherwise
}

type Limiter struct {
	mu          sync.Mutex
	cfg         Config
	state       State
	resumeAt    time.Time // Paused, PausedQuota
	warmStart   time.Time // Warmup
	cooldown    time.Duration
	tokens      float64
	lastRefill  time.Time
	currentRate float64
	share       float64 // the part of the rate this limiter's own bucket gets (SetRate)
}

func New(cfg Config, now time.Time) *Limiter {
	return &Limiter{cfg: cfg, state: Normal, tokens: cfg.MaxRate, lastRefill: now, currentRate: cfg.MaxRate, share: 1}
}

// SetRate changes the maximum rate, and the share of it that this limiter's slots get (the rest is another sender's),
// from now on. The state machine goes on where it is: a pause keeps its end, a warm-up its step, a cooldown its length.
// Slots saved up at the old rate are cut to one second of the new one; a debt stays.
func (l *Limiter) SetRate(maxRate, share float64, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if maxRate == l.cfg.MaxRate && share == l.share {
		return
	}
	l.refill(now) // the time until now counts at the old rate
	l.cfg.MaxRate, l.share = maxRate, share
	if l.state == Normal {
		l.currentRate = maxRate
	}
	l.advance(now)
	l.refill(now)
}

func (l *Limiter) set(to State, now time.Time) {
	if l.state == to {
		return
	}
	from := l.state
	l.state = to
	if l.cfg.OnChange != nil {
		l.cfg.OnChange(from, to, now)
	}
}

// advance applies the time-based transitions up to now.
func (l *Limiter) advance(now time.Time) {
	switch l.state {
	case Paused:
		if !now.Before(l.resumeAt) {
			l.startWarmup(l.resumeAt)
			l.advance(now)
		}
	case PausedQuota:
		if !now.Before(l.resumeAt) {
			l.resumeAt = time.Time{}
			l.currentRate = l.cfg.MaxRate
			l.tokens, l.lastRefill = 0, now
			l.set(Normal, now)
		}
	case Warmup:
		steps := int(now.Sub(l.warmStart) / l.cfg.WarmupStep)
		rate := l.cfg.WarmupStart * math.Pow(2, float64(steps))
		l.currentRate = math.Min(rate, l.cfg.MaxRate)
		if rate >= l.cfg.MaxRate && steps >= 1 {
			l.cooldown = 0
			l.set(Normal, now)
		}
	}
}

func (l *Limiter) startWarmup(at time.Time) {
	l.resumeAt = time.Time{}
	l.warmStart = at
	l.currentRate = math.Min(l.cfg.WarmupStart, l.cfg.MaxRate)
	l.tokens, l.lastRefill = 0, at
	l.set(Warmup, at)
}

// slotRate is how fast this limiter's own slots come back.
func (l *Limiter) slotRate() float64 { return l.currentRate * l.share }

func (l *Limiter) refill(now time.Time) {
	if now.After(l.lastRefill) {
		l.tokens += now.Sub(l.lastRefill).Seconds() * l.slotRate()
		l.lastRefill = now
	}
	if burst := math.Max(1, l.slotRate()); l.tokens > burst {
		l.tokens = burst
	}
}

// Acquire takes one send slot. It returns 0 when the caller may send now, otherwise how long to wait before asking
// again (for Manual, a polling interval of one second).
func (l *Limiter) Acquire(now time.Time) time.Duration { return l.AcquireN(now, 1) }

// AcquireN takes n slots at once (SES counts every recipient). When n is larger than the bucket, it waits for a full
// bucket and then goes into debt, so the long-run rate still holds.
func (l *Limiter) AcquireN(now time.Time, n int) time.Duration {
	if n < 1 {
		n = 1
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.advance(now)
	switch l.state {
	case Paused, PausedQuota:
		return l.resumeAt.Sub(now)
	case Manual:
		return time.Second
	}
	l.refill(now)
	need := math.Min(float64(n), math.Max(1, l.slotRate()))
	if l.tokens >= need {
		l.tokens -= float64(n)
		return 0
	}
	wait := time.Duration((need - l.tokens) / l.slotRate() * float64(time.Second))
	if wait < time.Millisecond {
		wait = time.Millisecond
	}
	return wait
}

// Release gives back n slots taken with AcquireN and not used.
func (l *Limiter) Release(n int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.tokens += float64(n)
}

// OnThrottle records an SES "maximum sending rate exceeded" answer.
func (l *Limiter) OnThrottle(now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.advance(now)
	if l.state == Manual {
		return
	}
	switch {
	case l.cooldown == 0:
		l.cooldown = l.cfg.CooldownBase
	case l.state == Paused || l.state == Warmup:
		l.cooldown *= 2
	}
	if l.cooldown > l.cfg.CooldownMax {
		l.cooldown = l.cfg.CooldownMax
	}
	l.resumeAt = now.Add(l.cooldown)
	l.currentRate = 0
	l.set(Paused, now)
}

// OnQuotaExceeded pauses sending until the rolling daily window has room again.
func (l *Limiter) OnQuotaExceeded(now, until time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.advance(now)
	if l.state == Manual {
		return
	}
	l.resumeAt = until
	l.currentRate = 0
	l.set(PausedQuota, now)
}

// LiftQuota ends a quota pause early: the daily limit was raised. Any other state stays.
func (l *Limiter) LiftQuota(now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.state == PausedQuota {
		l.resumeAt = now
		l.advance(now)
	}
}

// Pause stops sending until Resume (panel button).
func (l *Limiter) Pause(now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.resumeAt = time.Time{}
	l.currentRate = 0
	l.set(Manual, now)
}

// Resume ends a manual pause with a warmup.
func (l *Limiter) Resume(now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.state == Manual {
		l.startWarmup(now)
	}
}

func (l *Limiter) Snapshot(now time.Time) Snapshot {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.advance(now)
	return Snapshot{State: l.state, Rate: l.currentRate, ResumeAt: l.resumeAt}
}

// Control is the limiter's state machine without its token bucket: what the replicas share (the send_control row).
type Control struct {
	State     State
	ResumeAt  time.Time // Paused, PausedQuota
	WarmStart time.Time // Warmup
	Cooldown  time.Duration
}

// Control returns the state machine at now (time-based transitions applied).
func (l *Limiter) Control(now time.Time) Control {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.advance(now)
	return Control{State: l.state, ResumeAt: l.resumeAt, WarmStart: l.warmStart, Cooldown: l.cooldown}
}

// SetControl replaces the state machine with a shared one. The token bucket is kept, but emptied when the state moves
// from a pause into sending (as a local resume does). A local PausedQuota that has not ended survives a shared Normal or
// Warmup: it is the queue's own daily share, which the relay does not share.
func (l *Limiter) SetControl(c Control, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.advance(now)
	if l.state == PausedQuota && now.Before(l.resumeAt) && (c.State == Normal || c.State == Warmup) {
		return
	}
	wasPaused := l.state == Paused || l.state == PausedQuota || l.state == Manual
	l.resumeAt, l.warmStart, l.cooldown = c.ResumeAt, c.WarmStart, c.Cooldown
	switch c.State {
	case Paused, PausedQuota, Manual:
		l.currentRate = 0
	case Warmup:
		l.currentRate = l.cfg.WarmupStart
	default:
		l.currentRate = l.cfg.MaxRate
	}
	if wasPaused && (c.State == Normal || c.State == Warmup) {
		l.tokens, l.lastRefill = 0, now
	}
	l.set(c.State, now)
	l.advance(now)
}

// FromControl builds a limiter in the shared state c, to apply one transition to it and read the result.
func FromControl(cfg Config, c Control, now time.Time) *Limiter {
	cfg.OnChange = nil
	l := New(cfg, now)
	l.SetControl(c, now)
	return l
}

// RateAt is the rate the shared state c allows at now: 0 while paused, the warm-up's rate while warming up, cfg.MaxRate
// in Normal.
func RateAt(cfg Config, c Control, now time.Time) float64 {
	return FromControl(cfg, c, now).Snapshot(now).Rate
}
