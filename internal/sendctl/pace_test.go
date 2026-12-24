package sendctl

import (
	"math/rand/v2"
	"testing"
	"time"

	"github.com/kodbrew/openoutbox/internal/limiter"
	"github.com/kodbrew/openoutbox/internal/store"
)

var t0 = time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

type sentAt struct {
	at time.Time
	n  int
}

// worstSecond is the most recipients any one-second window holds.
func worstSecond(log []sentAt) int {
	worst, sum, j := 0, 0, 0
	for i := range log {
		sum += log[i].n
		for ; log[i].at.Sub(log[j].at) >= time.Second; j++ {
			sum -= log[j].n
		}
		worst = max(worst, sum)
	}
	return worst
}

func recipients(log []sentAt) (n int) {
	for _, s := range log {
		n += s.n
	}
	return n
}

// TestPaceSimulation runs what the service runs: two replicas whose leader changes, each with its own full limiter for
// the queue, and the relay on both, all asking as fast as they can, on a virtual clock.
func TestPaceSimulation(t *testing.T) {
	const seconds = 120
	for name, tc := range map[string]struct {
		ses      float64
		set      Settings
		queue    []int // recipients per message, in turn
		relay    []int
		minQueue float64 // the least of its share that each path must reach
		minRelay float64
	}{
		"sandbox":            {1, Settings{SES: true, Relay: true, RelayRate: 2}, []int{1}, []int{1}, 0.9, 0.9},
		"default account":    {14, Settings{SES: true, Relay: true, RelayRate: 2}, []int{1}, []int{1}, 0.9, 0.9},
		"no relay":           {14, Settings{SES: true}, []int{1}, nil, 0.97, 0},
		"small":              {3, Settings{SES: true, Relay: true, RelayRate: 2}, []int{1, 2}, []int{1}, 0.6, 0.6},
		"relay wants more":   {14, Settings{SES: true, Relay: true, RelayRate: 100}, []int{1}, []int{1, 3}, 0.8, 0.8},
		"several recipients": {14, Settings{SES: true, Relay: true, RelayRate: 2}, []int{1, 5, 2, 14}, []int{1, 4}, 0.4, 0.4},
		"fractional setting": {14, Settings{SES: true, MaxRate: 1.5, Relay: true, RelayRate: 2}, []int{1}, []int{1}, 0.9, 0.9},
		"replicas differ":    {14, Settings{SES: true, Relay: true, RelayRate: 2}, []int{1}, []int{1}, 0.5, 0},
	} {
		t.Run(name, func(t *testing.T) {
			row := store.SendControl{State: "normal", AccountMaxRate: tc.ses}
			l := tc.set.Rate(row)
			queueShare := l.Queue / l.Applied
			if name == "replicas differ" { // the leader runs without the relay and wants the whole rate
				queueShare = 1
			}
			limiterOf := func(share float64, at time.Time) *limiter.Limiter {
				lim := limiter.New(limiter.Config{MaxRate: l.Applied, WarmupStart: 1, WarmupStep: 30 * time.Second}, at)
				lim.SetRate(l.Applied, share, at)
				return lim
			}
			var pace store.SendPace
			var all, queue, relay []sentAt
			lead := limiterOf(queueShare, t0)
			relayShare := limiterOf(l.Relay/l.Applied, t0) // rate_buckets: one bucket for every replica
			r := rand.New(rand.NewPCG(1, 2))
			for ms := 0; ms < seconds*1000; ms += 1 + r.IntN(4) {
				now := t0.Add(time.Duration(ms) * time.Millisecond)
				if ms%20000 < 4 { // the leader changes: the next one starts with a full bucket of its own
					lead = limiterOf(queueShare, now)
				}
				order := []bool{true, false}
				if r.IntN(2) == 0 {
					order = []bool{false, true}
				}
				for _, isQueue := range order {
					sizes, lim, log := tc.relay, relayShare, &relay
					if isQueue {
						sizes, lim, log = tc.queue, lead, &queue
					}
					if len(sizes) == 0 {
						continue
					}
					n := sizes[len(*log)%len(sizes)]
					if lim.AcquireN(now, n) != 0 {
						continue
					}
					if paceTake(&pace, now, n, l.Applied, tc.ses) != 0 {
						lim.Release(n)
						continue
					}
					*log = append(*log, sentAt{now, n})
					all = append(all, sentAt{now, n})
				}
			}
			if w := worstSecond(all); float64(w) > tc.ses {
				t.Errorf("%d recipients in one second, SES allows %v", w, tc.ses)
			}
			if got, most := float64(recipients(all)), l.Applied*seconds+14; got > most {
				t.Errorf("sent %v in %d s, the applied rate allows %v", got, seconds, most)
			}
			if got, want := float64(recipients(queue)), tc.minQueue*l.Queue*seconds; got < want {
				t.Errorf("the queue sent %v, want at least %v of its share", got, want)
			}
			if got, want := float64(recipients(relay)), tc.minRelay*l.Relay*seconds; got < want {
				t.Errorf("the relay sent %v, want at least %v of its share", got, want)
			}
			t.Logf("queue %d, relay %d of %v; worst second %d", recipients(queue), recipients(relay), l.Applied*seconds, worstSecond(all))
		})
	}
}

// A message to more recipients than one second allows waits for an empty second, goes out alone, and is paid for.
func TestPaceLargeMessage(t *testing.T) {
	var p store.SendPace
	if w := paceTake(&p, t0, 1, 14, 14); w != 0 {
		t.Fatal(w)
	}
	if w := paceTake(&p, t0.Add(500*time.Millisecond), 50, 14, 14); w != 500*time.Millisecond {
		t.Fatalf("wait next to another message = %s", w)
	}
	at := t0.Add(time.Second)
	if w := paceTake(&p, at, 50, 14, 14); w != 0 {
		t.Fatalf("wait in an empty second = %s", w)
	}
	if w := paceTake(&p, at.Add(time.Second), 1, 14, 14); w < 2500*time.Millisecond || w > 2600*time.Millisecond {
		t.Fatalf("wait after 50 recipients at 14/s = %s, want 3.57 s less one", w)
	}
}

func TestPaceRateChange(t *testing.T) {
	var p store.SendPace
	now := t0
	var log []sentAt
	send := func(rate float64, until time.Time) {
		for now.Before(until) {
			if w := paceTake(&p, now, 1, rate, rate); w > 0 {
				now = now.Add(w)
				continue
			}
			log = append(log, sentAt{now, 1})
		}
	}
	send(20, t0.Add(10*time.Second))
	n := len(log)
	if n < 199 || n > 201 {
		t.Fatalf("%d in 10 s at 20/s", n)
	}
	send(2, t0.Add(20*time.Second)) // lowered: no old room is left over
	if got := len(log) - n; got < 18 || got > 20 {
		t.Fatalf("%d in 10 s after lowering to 2/s", got)
	}
	if w := worstSecond(log[n:]); w > 2 {
		t.Fatalf("%d in one second at 2/s", w)
	}
	// Raised right after a large message at a low rate: the debt is paid at the new rate.
	p = store.SendPace{}
	paceTake(&p, t0, 50, 1, 1)
	if w := paceTake(&p, t0.Add(time.Second), 1, 50, 50); w != 0 {
		t.Fatalf("wait after raising the rate = %s", w)
	}
}

func TestPaceClockSetBack(t *testing.T) {
	var p store.SendPace
	paceTake(&p, t0.Add(time.Hour), 1, 14, 14)
	if w := paceTake(&p, t0, 1, 14, 14); w != 0 {
		t.Fatalf("the clock went back an hour: wait %s", w)
	}
}

func TestChargeMakesRoomLater(t *testing.T) {
	var p store.SendPace
	paceTake(&p, t0, 1, 2, 2)
	paceAdd(&p, t0, 1, 2) // a bounce report, at once
	if w := paceTake(&p, t0.Add(500*time.Millisecond), 1, 2, 2); w != 500*time.Millisecond {
		t.Fatalf("wait after a charge = %s", w)
	}
}
