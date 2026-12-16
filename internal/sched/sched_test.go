package sched

import (
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

func TestHigherClassFirst(t *testing.T) {
	p := New(Config{Starve: 10 * time.Minute, StarveEvery: time.Second})
	heads := []Head{
		{Priority: Bulk, App: "globex", Oldest: t0.Add(-time.Minute)},
		{Priority: Transactional, App: "platform", Oldest: t0},
		{Priority: Critical, App: "sso", Oldest: t0},
	}
	h, ok := p.Pick(t0, heads, true)
	if !ok || h.Priority != Critical {
		t.Fatalf("picked %+v", h)
	}
}

func TestBulkNotAllowed(t *testing.T) {
	p := New(Config{Starve: 10 * time.Minute, StarveEvery: time.Second})
	heads := []Head{{Priority: Bulk, App: "globex", Oldest: t0}}
	if _, ok := p.Pick(t0, heads, false); ok {
		t.Fatal("bulk picked although its daily share is used up")
	}
}

func TestWeightedFairWithinClass(t *testing.T) {
	p := New(Config{Starve: 10 * time.Minute, StarveEvery: time.Second, Weights: map[string]int{"platform": 2}})
	heads := []Head{
		{Priority: Transactional, App: "platform", Oldest: t0},
		{Priority: Transactional, App: "globex", Oldest: t0.Add(-time.Hour)}, // older, but fairness is by weight
	}
	count := map[string]int{}
	for i := 0; i < 300; i++ {
		h, _ := p.Pick(t0, heads, true)
		count[h.App]++
	}
	if count["platform"] != 200 || count["globex"] != 100 {
		t.Fatalf("counts %v, want 200/100", count)
	}
}

func TestSmoothInterleave(t *testing.T) {
	p := New(Config{Starve: 10 * time.Minute, StarveEvery: time.Second})
	heads := []Head{
		{Priority: Critical, App: "a", Oldest: t0},
		{Priority: Critical, App: "b", Oldest: t0},
	}
	prev := ""
	for i := 0; i < 10; i++ {
		h, _ := p.Pick(t0, heads, true)
		if h.App == prev {
			t.Fatalf("pick %d repeated %s: equal weights must alternate", i, h.App)
		}
		prev = h.App
	}
}

func TestStarvationGuard(t *testing.T) {
	p := New(Config{Starve: 10 * time.Minute, StarveEvery: time.Second})
	heads := []Head{
		{Priority: Critical, App: "sso", Oldest: t0},
		{Priority: Bulk, App: "globex", Oldest: t0.Add(-11 * time.Minute)},
	}
	h, _ := p.Pick(t0, heads, true)
	if h.Priority != Bulk {
		t.Fatalf("starving bulk not picked: %+v", h)
	}
	// Within the next second the higher class goes first again.
	h, _ = p.Pick(t0.Add(500*time.Millisecond), heads, true)
	if h.Priority != Critical {
		t.Fatalf("starvation pick repeated within a second: %+v", h)
	}
	h, _ = p.Pick(t0.Add(1100*time.Millisecond), heads, true)
	if h.Priority != Bulk {
		t.Fatalf("starving bulk not picked after a second: %+v", h)
	}
}

func TestStarvationPicksMostStarved(t *testing.T) {
	p := New(Config{Starve: 10 * time.Minute, StarveEvery: time.Second})
	heads := []Head{
		{Priority: Critical, App: "sso", Oldest: t0},
		{Priority: Transactional, App: "platform", Oldest: t0.Add(-12 * time.Minute)},
		{Priority: Bulk, App: "globex", Oldest: t0.Add(-20 * time.Minute)},
	}
	h, _ := p.Pick(t0, heads, true)
	if h.App != "globex" {
		t.Fatalf("picked %+v, want the oldest starving head", h)
	}
}

func TestEmpty(t *testing.T) {
	p := New(Config{Starve: time.Minute, StarveEvery: time.Second})
	if _, ok := p.Pick(t0, nil, true); ok {
		t.Fatal("picked from nothing")
	}
}
