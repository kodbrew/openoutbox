package sendctl

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/kodbrew/openoutbox/internal/limiter"
	"github.com/kodbrew/openoutbox/internal/store"
	"github.com/kodbrew/openoutbox/internal/testdb"
)

var t0 = time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

type sentAt struct {
	at time.Time
	n  int
}

// worstSecond is the most recipients any one-second window holds, in recipients; a message alone in its second does
// not count, since it cannot be split.
func worstSecond(log []sentAt) int {
	worst, sum, j := 0, 0, 0
	for i := range log {
		sum += log[i].n
		for ; log[i].at.Sub(log[j].at) >= time.Second; j++ {
			sum -= log[j].n
		}
		if i > j {
			worst = max(worst, sum)
		}
	}
	return worst
}

func recipients(log []sentAt) (n int) {
	for _, s := range log {
		n += s.n
	}
	return n
}

// pacer books on a virtual clock, in a real send_pace row.
type pacer struct {
	t  *testing.T
	st *store.Store
}

func newPacer(t *testing.T) pacer {
	return pacer{t, store.New(testdb.New(t), []byte("test-pepper-test-pepper-test-pep"))}
}

func (p pacer) book(now time.Time, n int, rate, second float64, maxWait time.Duration) (time.Duration, bool) {
	p.t.Helper()
	w, ok, err := p.st.BookSend(context.Background(), store.Booking{N: n, Rate: rate, PerSecond: second, MaxWait: maxWait, Now: now})
	if err != nil {
		p.t.Fatal(err)
	}
	return w, ok
}

// sender is one path to SES in the simulation: it has a share of the rate (the queue's limiter, the relay's buckets),
// asks for its turn as soon as that allows, and waits at most maxWait for it.
type sender struct {
	sizes   []int
	share   *limiter.Limiter
	maxWait time.Duration
	next    time.Time // it does nothing before
	since   time.Time // it wants its turn since
	log     []sentAt
	refused int
	longest time.Duration // the longest from asking to sending
}

func (s *sender) step(p pacer, rate, second float64) {
	n := s.sizes[len(s.log)%len(s.sizes)]
	s.next = s.next.Add(time.Microsecond - 1).Truncate(time.Microsecond) // the database's precision
	if w := s.share.AcquireN(s.next, n); w > 0 {
		s.next = s.next.Add(min(w, s.maxWait))
		return
	}
	if s.since.IsZero() {
		s.since = s.next
	}
	w, ok := p.book(s.next, n, rate, second, s.maxWait)
	if !ok {
		s.share.Release(n)
		s.refused++
		s.next = s.next.Add(min(w, s.maxWait))
		return
	}
	s.next = s.next.Add(w)
	s.log = append(s.log, sentAt{s.next, n})
	s.longest = max(s.longest, s.next.Sub(s.since))
	s.since = time.Time{}
	s.next = s.next.Add(time.Millisecond)
}

// The queue's leader, the relay and its bounce reports, each always with the next message at hand: together within the
// rate in every second, each with its share, and nobody waits long for a turn, whatever the sizes and the rate.
func TestTurns(t *testing.T) {
	relayOn := func(set Settings) Settings { set.SES, set.Relay = true, true; return set }
	for name, tc := range map[string]struct {
		ses     float64
		set     Settings
		queue   []int // recipients per message, in turn
		relay   []int
		least   float64 // of its share that each path must reach
		waits   time.Duration
		leaders bool // the leader changes every few seconds, each with a full limiter of its own
		reports bool // a line of bounce reports too; the relay's mail may then be refused, and tried again
	}{
		"sandbox":                      {ses: 1, set: relayOn(Settings{RelayRate: 2}), queue: []int{1}, relay: []int{1}, least: 0.95, waits: 1100 * time.Millisecond},
		"default account":              {ses: 14, set: relayOn(Settings{RelayRate: 2}), queue: []int{1}, relay: []int{1}, least: 0.95, waits: 200 * time.Millisecond},
		"no relay":                     {ses: 14, set: Settings{SES: true}, queue: []int{1}, least: 0.98, waits: 100 * time.Millisecond},
		"busy queue, relay mail to 5":  {ses: 14, set: relayOn(Settings{RelayRate: 2}), queue: []int{1}, relay: []int{5}, least: 0.85, waits: 1100 * time.Millisecond},
		"queued mail to 20, relay 2/s": {ses: 14, set: relayOn(Settings{RelayRate: 2}), queue: []int{20, 1, 1, 1, 1, 1}, relay: []int{1}, least: 0.5, waits: 2500 * time.Millisecond},
		"largest messages both ways":   {ses: 14, set: relayOn(Settings{RelayRate: 7}), queue: []int{50}, relay: []int{50}, least: 0.8, waits: 5 * time.Second},
		"relay wants more":             {ses: 14, set: relayOn(Settings{RelayRate: 100}), queue: []int{1}, relay: []int{1, 3}, least: 0.8, waits: 1100 * time.Millisecond},
		"fractional setting":           {ses: 14, set: relayOn(Settings{MaxRate: 1.5, RelayRate: 2}), queue: []int{1}, relay: []int{1}, least: 0.95, waits: 1500 * time.Millisecond},
		"fractional account":           {ses: 1.5, set: Settings{SES: true}, queue: []int{1}, least: 0.6, waits: 1100 * time.Millisecond},
		"200 per second":               {ses: 200, set: relayOn(Settings{RelayRate: 20}), queue: []int{1}, relay: []int{1, 4}, least: 0.95, waits: 200 * time.Millisecond},
		"0.1 per second, reports":      {ses: 14, set: relayOn(Settings{MaxRate: 0.1, RelayRate: 2}), queue: []int{1}, relay: []int{1}, least: 0.45, waits: 60 * time.Second, reports: true},
		"0.4 per second, reports":      {ses: 14, set: relayOn(Settings{MaxRate: 0.4, RelayRate: 2}), queue: []int{1}, relay: []int{1}, least: 0.45, waits: 15 * time.Second, reports: true},
		"default account, reports":     {ses: 14, set: relayOn(Settings{RelayRate: 2}), queue: []int{1}, relay: []int{1}, least: 0.7, waits: time.Second, reports: true},
		"leader changes":               {ses: 14, set: relayOn(Settings{RelayRate: 2}), queue: []int{1, 3}, relay: []int{1}, least: 0.8, waits: 1100 * time.Millisecond, leaders: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			span := time.Minute
			if tc.reports {
				span = 20 * time.Minute
				if tc.set.MaxRate == 0 {
					span = time.Minute
				}
			}
			p := newPacer(t)
			l := tc.set.Rate(store.SendControl{State: "normal", AccountMaxRate: tc.ses})
			second := perSecond(l.Applied, tc.ses)
			share := func(part float64, at time.Time) *limiter.Limiter {
				lim := limiter.New(limiter.Config{MaxRate: l.Applied, WarmupStart: 1, WarmupStep: 30 * time.Second}, at)
				lim.SetRate(l.Applied, part, at)
				return lim
			}
			queue := &sender{sizes: tc.queue, share: share(l.Queue/l.Applied, t0), maxWait: 2 * time.Second, next: t0}
			relay := &sender{sizes: tc.relay, maxWait: 5 * time.Second, next: t0.Add(span)}
			if len(tc.relay) > 0 {
				relay.share, relay.next = share(l.Relay/l.Applied, t0), t0
			}
			reports := &sender{sizes: []int{1}, share: share(reportShare, t0), maxWait: reportTurn, next: t0.Add(span)}
			if tc.reports {
				reports.next = t0
			}
			senders := []*sender{queue, relay, reports}
			leaderUntil := t0.Add(7 * time.Second)
			for {
				s := slices.MinFunc(senders, func(a, b *sender) int { return a.next.Compare(b.next) })
				if !s.next.Before(t0.Add(span)) {
					break
				}
				if tc.leaders && queue.next.After(leaderUntil) {
					queue.share, leaderUntil = share(l.Queue/l.Applied, queue.next), leaderUntil.Add(7*time.Second)
				}
				s.step(p, l.Applied, second)
			}
			var all []sentAt // in order
			for _, s := range senders {
				for len(s.log) > 0 && !s.log[len(s.log)-1].at.Before(t0.Add(span)) { // booked in the span, starts after it
					s.log = s.log[:len(s.log)-1]
				}
				all = append(all, s.log...)
			}
			slices.SortFunc(all, func(a, b sentAt) int { return a.at.Compare(b.at) })
			if w := worstSecond(all); float64(w) > second || second > tc.ses {
				t.Errorf("%d recipients in one second, %v allowed", w, second)
			}
			if got, most := float64(recipients(all)), l.Applied*span.Seconds()+50; got > most {
				t.Errorf("sent %v, the applied rate allows %v", got, most)
			}
			for who, x := range map[string]struct {
				s     *sender
				share float64
			}{"queue": {queue, l.Queue}, "relay": {relay, l.Relay}, "reports": {reports, l.Applied * reportShare}} {
				if x.s == reports && !tc.reports {
					continue
				}
				if got, want := float64(recipients(x.s.log)), tc.least*x.share*span.Seconds(); len(x.s.sizes) > 0 && got < want {
					t.Errorf("the %s sent %v, want at least %.0f", who, got, want)
				}
				if x.s.longest > tc.waits {
					t.Errorf("the %s waited %s for a turn", who, x.s.longest)
				}
			}
			if relay.refused > 0 && !tc.reports {
				t.Errorf("%d relay messages were refused", relay.refused)
			}
			t.Logf("queue %d (waited %s), relay %d (waited %s), reports %d (waited %s) of %v; worst second %d", recipients(queue.log), queue.longest,
				recipients(relay.log), relay.longest, recipients(reports.log), reports.longest, l.Applied*span.Seconds(), worstSecond(all))
		})
	}
}

// Everybody asks at once, on several connections: the turns do not overlap, and none is given twice.
func TestTurnsAreGivenOnce(t *testing.T) {
	p := newPacer(t)
	var mu sync.Mutex
	starts := map[time.Duration]bool{}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 25 {
				w, ok := p.book(t0, 1, 100, 100, time.Minute)
				mu.Lock()
				if !ok || starts[w] {
					t.Errorf("start %s: ok %v, given before %v", w, ok, starts[w])
				}
				starts[w] = true
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	for i := range 200 {
		if d := time.Duration(i) * 10 * time.Millisecond; !starts[d] {
			t.Fatalf("no turn at %s", d)
		}
	}
}

// A message to more recipients than one second allows waits for an empty second, goes out alone, and is paid for.
func TestLargeMessageGoesAlone(t *testing.T) {
	p := newPacer(t)
	if w, ok := p.book(t0, 1, 14, 14, 0); w != 0 || !ok {
		t.Fatal(w, ok)
	}
	if w, ok := p.book(t0.Add(500*time.Millisecond), 50, 14, 14, time.Second); w != 500*time.Millisecond || !ok {
		t.Fatalf("wait next to another message = %s, %v", w, ok)
	}
	if w, ok := p.book(t0.Add(500*time.Millisecond), 1, 14, 14, 5*time.Second); !ok || w != 500*time.Millisecond+3571429*time.Microsecond {
		t.Fatalf("wait behind 50 recipients at 14/s = %s, %v", w, ok)
	}
}

// A message whose turn is too far away is refused and leaves nothing behind.
func TestRefusedMessageBooksNothing(t *testing.T) {
	p := newPacer(t)
	p.book(t0, 50, 10, 10, 0)
	for range 3 {
		if w, ok := p.book(t0, 50, 10, 10, 4900*time.Millisecond); ok || w != 5*time.Second {
			t.Fatalf("%s, %v", w, ok)
		}
	}
	if w, ok := p.book(t0, 1, 10, 10, 5*time.Second); !ok || w != 5*time.Second {
		t.Fatalf("the next message waits %s, %v", w, ok)
	}
}

func TestTurnsFollowTheRate(t *testing.T) {
	p := newPacer(t)
	now := t0
	send := func(rate float64, until time.Time) (log []sentAt) {
		for {
			w, _ := p.book(now, 1, rate, rate, time.Minute)
			if now = now.Add(w); !now.Before(until) {
				return log
			}
			log = append(log, sentAt{now, 1})
		}
	}
	if n := len(send(20, t0.Add(10*time.Second))); n != 200 {
		t.Fatalf("%d in 10 s at 20/s", n)
	}
	log := send(2, t0.Add(20*time.Second)) // lowered: no old room is left over
	if n := len(log); n < 19 || n > 20 || worstSecond(log) > 2 {
		t.Fatalf("%d in 10 s after lowering to 2/s, %d in one second", n, worstSecond(log))
	}
	// Raised right after a large message at a low rate: the next one waits as long as the new rate says.
	now = t0.Add(time.Hour)
	p.book(now, 50, 1, 1, 0)
	if w, ok := p.book(now, 1, 50, 50, time.Minute); !ok || w != time.Second {
		t.Fatalf("wait after raising the rate = %s", w)
	}
}

func TestClockSetBack(t *testing.T) {
	p := newPacer(t)
	p.book(t0.Add(time.Hour), 1, 14, 14, 0)
	if w, ok := p.book(t0, 1, 14, 14, 0); w != 0 || !ok {
		t.Fatalf("the clock went back an hour: wait %s", w)
	}
	if w, ok := p.book(t0.Add(-20*time.Second), 1, 14, 14, 0); w != 0 || !ok {
		t.Fatalf("the clock went back 20 seconds: wait %s", w)
	}
	if _, err := p.st.Pool().Exec(t.Context(), `UPDATE rate_buckets SET tokens = 0, updated_at = now() + interval '1 hour'`); err != nil {
		t.Fatal(err)
	}
	if ok, err := p.st.TakeTokens(t.Context(), relayBucket, 1, 2); !ok || err != nil {
		t.Fatalf("the relay's bucket after the clock went back an hour: %v, %v", ok, err)
	}
	// Nobody books further ahead than MaxBookAhead, whatever they ask for: a place beyond it can only be a changed clock.
	p.book(t0, 50, 1, 1, 0)
	if w, ok := p.book(t0, 1, 1, 1, time.Hour); ok || w < 50*time.Second {
		t.Fatalf("booked %s ahead: %v", w, ok)
	}
}
