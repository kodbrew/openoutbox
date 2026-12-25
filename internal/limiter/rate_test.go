package limiter

import (
	"math"
	"testing"
	"time"
)

// sent counts the recipients a limiter grants between from and to, asking every 10 ms for single-recipient messages.
func sent(l *Limiter, from, to time.Time) int {
	n := 0
	for at := from; at.Before(to); at = at.Add(10 * time.Millisecond) {
		if l.Acquire(at) == 0 {
			n++
		}
	}
	return n
}

func TestSetRateInNormal(t *testing.T) {
	l := New(cfg(), t0)
	sent(l, t0, t0.Add(2*time.Second))
	at := t0.Add(time.Minute) // idle: the bucket is full with one second at 12
	l.SetRate(2, 1, at)
	if s := l.Snapshot(at); s.State != Normal || s.Rate != 2 {
		t.Fatalf("after lowering: %+v", s)
	}
	// No burst of old tokens: one second's worth of the new rate, then the new rate.
	if n := sent(l, at, at.Add(10*time.Second)); n > 22 {
		t.Fatalf("sent %d in 10 s after lowering 12 to 2", n)
	}
	up := at.Add(10 * time.Second)
	l.SetRate(20, 1, up)
	if n := sent(l, up, up.Add(10*time.Second)); n < 195 || n > 221 {
		t.Fatalf("sent %d in 10 s after raising to 20", n)
	}
}

func TestSetRateKeepsPauses(t *testing.T) {
	for name, tc := range map[string]struct {
		pause func(*Limiter)
		state State
	}{
		"cooldown": {func(l *Limiter) { l.OnThrottle(t0) }, Paused},
		"quota":    {func(l *Limiter) { l.OnQuotaExceeded(t0, t0.Add(time.Minute)) }, PausedQuota},
		"manual":   {func(l *Limiter) { l.Pause(t0) }, Manual},
	} {
		for _, rate := range []float64{0.5, 100} {
			l := New(cfg(), t0)
			tc.pause(l)
			before := l.Control(t0)
			at := t0.Add(10 * time.Second)
			l.SetRate(rate, 1, at)
			if c := l.Control(at); c != before || c.State != tc.state {
				t.Errorf("%s, rate %v: %+v, want %+v", name, rate, c, before)
			}
			if s := l.Snapshot(at); s.Rate != 0 {
				t.Errorf("%s, rate %v: sends at %v while paused", name, rate, s.Rate)
			}
		}
	}
	// The pause ends into the new rate.
	l := New(cfg(), t0)
	l.OnQuotaExceeded(t0, t0.Add(time.Minute))
	l.SetRate(3, 1, t0.Add(time.Second))
	if s := l.Snapshot(t0.Add(2 * time.Minute)); s.State != Normal || s.Rate != 3 {
		t.Fatalf("after the quota pause: %+v", s)
	}
}

func TestSetRateKeepsTheWarmup(t *testing.T) {
	l := New(cfg(), t0)
	l.OnThrottle(t0)
	warm := t0.Add(time.Minute)
	at := warm.Add(65 * time.Second) // 4/s
	l.SetRate(100, 1, at)
	if s := l.Snapshot(at); s.State != Warmup || s.Rate != 4 {
		t.Fatalf("raised during a warm-up: %+v", s)
	}
	if s := l.Snapshot(warm.Add(3*time.Minute + time.Second)); s.State != Warmup || s.Rate != 64 {
		t.Fatalf("the warm-up goes on to the new rate: %+v", s)
	}
	if c := l.Control(at); c.Cooldown != time.Minute {
		t.Fatalf("cooldown = %s", c.Cooldown)
	}
	// Lowered during a warm-up: never above the new rate.
	l = New(cfg(), t0)
	l.OnThrottle(t0)
	l.Snapshot(at)
	l.SetRate(3, 1, at)
	if s := l.Snapshot(at); s.Rate != 3 {
		t.Fatalf("lowered during a warm-up: %+v", s)
	}
}

// A maximum at or below the first warm-up rate still warms up for one step, so a throttle in it doubles the cooldown.
func TestWarmupAtALowRate(t *testing.T) {
	c := cfg()
	c.MaxRate = 0.5
	l := New(c, t0)
	l.OnThrottle(t0)
	at := t0.Add(time.Minute + 5*time.Second)
	if s := l.Snapshot(at); s.State != Warmup || s.Rate != 0.5 {
		t.Fatalf("warm-up = %+v", s)
	}
	l.OnThrottle(at)
	if got := l.Control(at).Cooldown; got != 2*time.Minute {
		t.Fatalf("second cooldown = %s", got)
	}
	if s := l.Snapshot(at.Add(2*time.Minute + 31*time.Second)); s.State != Normal || s.Rate != 0.5 {
		t.Fatalf("after one step = %+v", s)
	}
}

func TestShareOfTheRate(t *testing.T) {
	l := New(cfg(), t0)
	l.SetRate(1, 0.25, t0)
	if s := l.Snapshot(t0); s.Rate != 1 {
		t.Fatalf("the snapshot shows the total: %+v", s)
	}
	sent(l, t0, t0.Add(4*time.Second)) // the first token
	if n := sent(l, t0.Add(4*time.Second), t0.Add(404*time.Second)); n < 99 || n > 101 {
		t.Fatalf("a quarter of 1/s sent %d in 400 s", n)
	}
}

func TestReleaseGivesTheSlotsBack(t *testing.T) {
	c := cfg()
	c.MaxRate = 1
	l := New(c, t0)
	if w := l.AcquireN(t0, 5); w != 0 {
		t.Fatal(w)
	}
	l.Release(5)
	if w := l.AcquireN(t0, 1); w != 0 {
		t.Fatalf("wait after a release = %s", w)
	}
}

func TestLiftQuota(t *testing.T) {
	l := New(cfg(), t0)
	l.OnQuotaExceeded(t0, t0.Add(time.Hour))
	l.LiftQuota(t0.Add(time.Second))
	if s := l.Snapshot(t0.Add(time.Second)); s.State != Normal || s.Rate != 12 {
		t.Fatalf("lifted = %+v", s)
	}
	l.OnThrottle(t0.Add(2 * time.Second))
	l.LiftQuota(t0.Add(3 * time.Second))
	if s := l.Snapshot(t0.Add(3 * time.Second)); s.State != Paused {
		t.Fatalf("a cooldown was lifted: %+v", s)
	}
}

func TestWaitsAreFinite(t *testing.T) {
	c := cfg()
	c.MaxRate = 0.1
	l := New(c, t0)
	l.AcquireN(t0, 50)
	if w := l.Acquire(t0); w <= 0 || w > 511*time.Second || math.IsInf(w.Seconds(), 0) {
		t.Fatalf("wait after 50 recipients at 0.1/s = %s", w)
	}
}
