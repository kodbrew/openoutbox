package limiter

import (
	"testing"
	"time"
)

func TestControlRoundTrip(t *testing.T) {
	a := New(cfg(), t0)
	a.OnThrottle(t0)
	c := a.Control(t0)
	if c.State != Paused || !c.ResumeAt.Equal(t0.Add(time.Minute)) || c.Cooldown != time.Minute {
		t.Fatalf("control = %+v", c)
	}
	// Another replica adopts it: same pause, same resume time, and a second throttle doubles the same cooldown.
	b := New(cfg(), t0)
	b.SetControl(c, t0)
	if s := b.Snapshot(t0); s.State != Paused || s.Rate != 0 {
		t.Fatalf("adopted = %+v", s)
	}
	b.OnThrottle(t0.Add(time.Second))
	if c2 := b.Control(t0.Add(time.Second)); c2.Cooldown != 2*time.Minute {
		t.Fatalf("second throttle cooldown = %s", c2.Cooldown)
	}
	// After the pause both compute the same warmup from the shared resume time.
	at := t0.Add(time.Minute + 45*time.Second)
	if s := FromControl(cfg(), c, at).Snapshot(at); s.State != Warmup || s.Rate != 2 {
		t.Fatalf("warmup from control = %+v", s)
	}
}

func TestSetControlKeepsTheLocalQuotaPause(t *testing.T) {
	l := New(cfg(), t0)
	l.OnQuotaExceeded(t0, t0.Add(time.Hour))
	l.SetControl(Control{State: Normal}, t0.Add(time.Minute))
	if s := l.Snapshot(t0.Add(time.Minute)); s.State != PausedQuota {
		t.Fatalf("a shared normal lifted the queue's own quota pause: %s", s.State)
	}
	// A shared pause still wins.
	l.SetControl(Control{State: Manual}, t0.Add(2*time.Minute))
	if s := l.Snapshot(t0.Add(2 * time.Minute)); s.State != Manual {
		t.Fatalf("state = %s, want manual", s.State)
	}
}

func TestRateFactor(t *testing.T) {
	for name, tc := range map[string]struct {
		c    Control
		want float64
	}{
		"normal":       {Control{State: Normal}, 1},
		"manual":       {Control{State: Manual}, 0},
		"paused":       {Control{State: Paused, ResumeAt: t0.Add(time.Minute)}, 0},
		"pause ended":  {Control{State: Paused, ResumeAt: t0.Add(-time.Second)}, 1.0 / 12},
		"warmup x4":    {Control{State: Warmup, WarmStart: t0.Add(-61 * time.Second)}, 4.0 / 12},
		"quota paused": {Control{State: PausedQuota, ResumeAt: t0.Add(time.Hour)}, 0},
	} {
		if got := RateFactor(cfg(), tc.c, t0); got != tc.want {
			t.Errorf("%s: factor = %v, want %v", name, got, tc.want)
		}
	}
}
