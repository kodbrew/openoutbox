package limiter

import (
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

func cfg() Config {
	return Config{MaxRate: 12, WarmupStart: 1, WarmupStep: 30 * time.Second, CooldownBase: 60 * time.Second, CooldownMax: 15 * time.Minute}
}

// sends counts how many Acquire calls succeed in one second of virtual time, polling every 10 ms.
func sends(l *Limiter, from time.Time) int {
	n := 0
	for ms := 0; ms < 1000; ms += 10 {
		if l.Acquire(from.Add(time.Duration(ms)*time.Millisecond)) == 0 {
			n++
		}
	}
	return n
}

func TestNormalRate(t *testing.T) {
	l := New(cfg(), t0)
	if s := l.Snapshot(t0); s.State != Normal || s.Rate != 12 {
		t.Fatalf("start = %+v", s)
	}
	// The bucket starts full (12) and refills 12/s: about 24 in the first second, then 12 per second.
	sends(l, t0)
	if n := sends(l, t0.Add(time.Second)); n < 11 || n > 13 {
		t.Fatalf("steady second sent %d, want ~12", n)
	}
}

func TestThrottlePausesEverything(t *testing.T) {
	l := New(cfg(), t0)
	l.OnThrottle(t0)
	s := l.Snapshot(t0)
	if s.State != Paused || !s.ResumeAt.Equal(t0.Add(60*time.Second)) {
		t.Fatalf("after throttle = %+v", s)
	}
	if w := l.Acquire(t0.Add(30 * time.Second)); w != 30*time.Second {
		t.Fatalf("paused Acquire wait = %v, want 30s", w)
	}
	if n := sends(l, t0.Add(10*time.Second)); n != 0 {
		t.Fatalf("sent %d while paused", n)
	}
}

func TestWarmupRamp(t *testing.T) {
	l := New(cfg(), t0)
	l.OnThrottle(t0)
	at := t0.Add(60 * time.Second)
	want := []struct {
		after time.Duration
		state State
		rate  float64
	}{
		{0, Warmup, 1},
		{30 * time.Second, Warmup, 2},
		{60 * time.Second, Warmup, 4},
		{90 * time.Second, Warmup, 8},
		{120 * time.Second, Normal, 12}, // 16 is capped at 12, which ends the warmup
	}
	for _, w := range want {
		s := l.Snapshot(at.Add(w.after))
		if s.State != w.state || s.Rate != w.rate {
			t.Errorf("+%v: %+v, want %s %v", w.after, s, w.state, w.rate)
		}
	}
	// Time only moves forward: measure the warmup rate on a fresh limiter.
	l2 := New(cfg(), t0)
	l2.OnThrottle(t0)
	if n := sends(l2, at.Add(5*time.Second)); n < 1 || n > 2 {
		// rate 1 with a bucket of 1: one or two sends in a second
		t.Errorf("warmup at 1/s sent %d in a second", n)
	}
}

func TestThrottleDuringWarmupDoublesCooldown(t *testing.T) {
	l := New(cfg(), t0)
	l.OnThrottle(t0)
	at := t0.Add(70 * time.Second) // warmup
	if s := l.Snapshot(at); s.State != Warmup {
		t.Fatalf("not warming up: %+v", s)
	}
	l.OnThrottle(at)
	if s := l.Snapshot(at); s.State != Paused || !s.ResumeAt.Equal(at.Add(120*time.Second)) {
		t.Fatalf("second throttle = %+v, want pause of 120s", s)
	}
	// Cooldown is capped.
	for i := 0; i < 10; i++ {
		l.OnThrottle(at)
	}
	if s := l.Snapshot(at); !s.ResumeAt.Equal(at.Add(15 * time.Minute)) {
		t.Fatalf("cooldown not capped: %+v", s)
	}
}

func TestNormalResetsCooldown(t *testing.T) {
	l := New(cfg(), t0)
	l.OnThrottle(t0)
	normalAt := t0.Add(60*time.Second + 120*time.Second)
	if s := l.Snapshot(normalAt); s.State != Normal {
		t.Fatalf("not normal: %+v", s)
	}
	l.OnThrottle(normalAt)
	if s := l.Snapshot(normalAt); !s.ResumeAt.Equal(normalAt.Add(60 * time.Second)) {
		t.Fatalf("cooldown not reset after normal: %+v", s)
	}
}

func TestQuotaPauseSkipsWarmup(t *testing.T) {
	l := New(cfg(), t0)
	until := t0.Add(3 * time.Hour)
	l.OnQuotaExceeded(t0, until)
	if s := l.Snapshot(t0.Add(time.Hour)); s.State != PausedQuota || !s.ResumeAt.Equal(until) {
		t.Fatalf("quota pause = %+v", s)
	}
	if s := l.Snapshot(until); s.State != Normal || s.Rate != 12 {
		t.Fatalf("after quota window = %+v", s)
	}
}

func TestManualPause(t *testing.T) {
	l := New(cfg(), t0)
	l.Pause(t0)
	if s := l.Snapshot(t0.Add(24 * time.Hour)); s.State != Manual {
		t.Fatalf("manual pause expired by itself: %+v", s)
	}
	if w := l.Acquire(t0.Add(time.Hour)); w <= 0 {
		t.Fatal("sent during manual pause")
	}
	// A throttle while manually paused does not resume anything.
	l.OnThrottle(t0.Add(time.Hour))
	if s := l.Snapshot(t0.Add(2 * time.Hour)); s.State != Manual {
		t.Fatalf("throttle changed manual pause: %+v", s)
	}
	l.Resume(t0.Add(2 * time.Hour))
	if s := l.Snapshot(t0.Add(2 * time.Hour)); s.State != Warmup || s.Rate != 1 {
		t.Fatalf("resume should warm up: %+v", s)
	}
}

func TestTransitionsReported(t *testing.T) {
	var got []State
	c := cfg()
	c.OnChange = func(from, to State, _ time.Time) { got = append(got, to) }
	l := New(c, t0)
	l.OnThrottle(t0)
	l.Snapshot(t0.Add(61 * time.Second))
	l.Snapshot(t0.Add(61*time.Second + 2*time.Minute))
	want := []State{Paused, Warmup, Normal}
	if len(got) != len(want) {
		t.Fatalf("transitions %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("transitions %v, want %v", got, want)
		}
	}
}

func TestAcquireNDebt(t *testing.T) {
	l := New(cfg(), t0)
	// A full bucket of 12 lets a 50-recipient message through, leaving a debt of 38.
	if w := l.AcquireN(t0, 50); w != 0 {
		t.Fatalf("first 50 waited %v", w)
	}
	// The debt plus one slot takes (38+1)/12 s to repay.
	w := l.AcquireN(t0, 1)
	if w < 3200*time.Millisecond || w > 3300*time.Millisecond {
		t.Fatalf("wait after debt = %v, want ~3.25s", w)
	}
	if w := l.AcquireN(t0.Add(3300*time.Millisecond), 1); w != 0 {
		t.Fatalf("still waiting after the debt was repaid: %v", w)
	}
}
