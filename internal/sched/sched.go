// Package sched picks which queue the sender serves next.
//
// Order: the highest non-empty priority class; within a class, a smooth weighted round-robin over the applications
// that have queued mail (weight 1 unless configured); within an application, first in first out (the store returns
// each application's oldest message). Starvation guard: when a lower class's oldest message has waited longer than
// Starve, it is served at most once every StarveEvery ahead of higher classes.
package sched

import (
	"sync"
	"time"
)

type Priority int

// The values match the proto enum (openoutbox.v1.Priority).
const (
	Critical      Priority = 1
	Transactional Priority = 2
	Bulk          Priority = 3
)

// Head is the oldest queued message of one application in one class.
type Head struct {
	Priority Priority
	App      string
	Oldest   time.Time
}

type Config struct {
	Starve      time.Duration
	StarveEvery time.Duration
	Weights     map[string]int // application → weight (missing or < 1 means 1)
}

type Picker struct {
	mu         sync.Mutex
	cfg        Config
	current    map[Priority]map[string]int // smooth WRR running weights per class
	lastStarve time.Time
}

func New(cfg Config) *Picker {
	return &Picker{cfg: cfg, current: map[Priority]map[string]int{}}
}

// SetWeights replaces the application weights (panel change).
func (p *Picker) SetWeights(w map[string]int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cfg.Weights = w
}

func (p *Picker) weight(app string) int {
	if w := p.cfg.Weights[app]; w > 0 {
		return w
	}
	return 1
}

// Pick returns the head to serve next. bulkAllowed is false when BULK's daily share is used up.
func (p *Picker) Pick(now time.Time, heads []Head, bulkAllowed bool) (Head, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()

	var eligible []Head
	top := Priority(0)
	for _, h := range heads {
		if h.Priority == Bulk && !bulkAllowed {
			continue
		}
		eligible = append(eligible, h)
		if top == 0 || h.Priority < top {
			top = h.Priority
		}
	}
	if len(eligible) == 0 {
		return Head{}, false
	}

	// Starvation guard: the longest-waiting lower-class head past Starve.
	if now.Sub(p.lastStarve) >= p.cfg.StarveEvery {
		var starved *Head
		for i := range eligible {
			h := &eligible[i]
			if h.Priority > top && now.Sub(h.Oldest) > p.cfg.Starve && (starved == nil || h.Oldest.Before(starved.Oldest)) {
				starved = h
			}
		}
		if starved != nil {
			p.lastStarve = now
			return *starved, true
		}
	}

	// Smooth weighted round-robin among the applications of the top class.
	cur := p.current[top]
	if cur == nil {
		cur = map[string]int{}
		p.current[top] = cur
	}
	total := 0
	var best *Head
	for i := range eligible {
		h := &eligible[i]
		if h.Priority != top {
			continue
		}
		w := p.weight(h.App)
		cur[h.App] += w
		total += w
		if best == nil || cur[h.App] > cur[best.App] || (cur[h.App] == cur[best.App] && h.App < best.App) {
			best = h
		}
	}
	cur[best.App] -= total
	// Forget applications with nothing queued in this class, so one that comes back starts level with the others.
	for app := range cur {
		present := false
		for _, h := range eligible {
			if h.Priority == top && h.App == app {
				present = true
				break
			}
		}
		if !present {
			delete(cur, app)
		}
	}
	return *best, true
}
