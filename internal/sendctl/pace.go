package sendctl

import (
	"context"
	"math"
	"time"

	"github.com/kodbrew/openoutbox/internal/limiter"
	"github.com/kodbrew/openoutbox/internal/store"
)

// Pacing keeps everything that goes to SES (the queue's leader, the relay on any replica, the relay's bounce reports)
// within the account's rate, also inside a single second: SES answers a burst with a throttle, which costs a cooldown
// and a warm-up. The send_pace row is the one place that knows what was just sent, so a leader change or a replica
// with another configuration cannot add up to more. Two rules, for a message to n recipients:
//
//   - spacing: n recipients take n/rate seconds, and the next message waits until they are over;
//   - window: any one second holds at most the account's rate. A message to more recipients than that cannot be split:
//     it waits for an empty second and goes out alone.

// paceWindow is the time SES's rate is counted over.
const paceWindow = time.Second

// paceTake records a send of n recipients at now and returns 0, or returns how long to wait and changes nothing that
// matters. rate is the rate in force, window the most recipients one second may hold.
func paceTake(p *store.SendPace, now time.Time, n int, rate, window float64) time.Duration {
	total := paceForget(p, now)
	wait := time.Duration(math.Ceil(owedAt(p, now, rate) / rate * float64(time.Second)))
	for i, left := 0, total; left > 0 && float64(left+n) > math.Ceil(window); i++ {
		left -= int(p.RecentN[i])
		wait = max(wait, p.RecentAt[i].Add(paceWindow).Sub(now))
	}
	if wait > 0 {
		return wait
	}
	paceAdd(p, now, n, rate)
	return 0
}

// paceAdd records a send of n recipients at now, whether or not there was room.
func paceAdd(p *store.SendPace, now time.Time, n int, rate float64) {
	p.Owed = owedAt(p, now, rate) + float64(n)
	p.LastAt = now
	p.RecentAt, p.RecentN = append(p.RecentAt, now), append(p.RecentN, int32(n))
}

func owedAt(p *store.SendPace, now time.Time, rate float64) float64 {
	if p.LastAt.IsZero() {
		return 0
	}
	return max(0, p.Owed-max(0, now.Sub(p.LastAt).Seconds())*rate)
}

// paceForget drops the sends older than the window and returns the recipients of the rest. Times ahead of now (the
// database's clock was set back) are dropped too.
func paceForget(p *store.SendPace, now time.Time) int {
	if p.LastAt.After(now.Add(paceWindow)) {
		*p = store.SendPace{}
	}
	total, keep := 0, 0
	for i, at := range p.RecentAt {
		if now.Sub(at) < paceWindow {
			p.RecentAt[keep], p.RecentN[keep] = at, p.RecentN[i]
			total += int(p.RecentN[i])
			keep++
		}
	}
	p.RecentAt, p.RecentN = p.RecentAt[:keep], p.RecentN[:keep]
	return total
}

// pausedWait is what a take answers while sending is paused: longer than any caller holds a message.
const pausedWait = time.Minute

// pace takes room for n recipients at the current rate, or says how long to wait.
func (s *Shared) pace(ctx context.Context, now time.Time, n int) (time.Duration, error) {
	row, c, err := s.Current(ctx, now)
	if err != nil {
		return 0, err
	}
	l := s.Settings.Rate(row)
	rate := s.RateNow(row, c, now)
	if rate <= 0 {
		return pausedWait, nil
	}
	window := l.Applied
	if usable(l.SES) {
		window = l.SES
	}
	var wait time.Duration
	err = s.Store.UpdateSendPace(ctx, s.lockTimeout(), func(at time.Time, p *store.SendPace) bool {
		if s.Clock != nil {
			at = s.Clock()
		}
		wait = paceTake(p, at, n, rate, window)
		return wait == 0
	})
	return wait, err
}

// TakeQueue takes the account's room for a queued message to n recipients. It returns 0 when the message may go out
// now, otherwise how long to wait before asking again. The queue's own share of the rate is the caller's limiter.
func (s *Shared) TakeQueue(ctx context.Context, now time.Time, n int) (time.Duration, error) {
	return s.pace(ctx, now, n)
}

// relayBucket is the relay's row in rate_buckets.
const relayBucket = "relay"

// TakeRelay takes the relay's share of the rate and the account's room for a relay message to n recipients. When the
// share is used up it returns false at once; the short wait for the account's room is at most maxWait.
func (s *Shared) TakeRelay(ctx context.Context, n int, maxWait time.Duration) (bool, error) {
	now := time.Now()
	row, c, err := s.Current(ctx, now)
	if err != nil {
		return false, err
	}
	l := s.Settings.Rate(row)
	share := s.RateNow(row, c, now) * l.Relay / l.Applied
	if share <= 0 {
		return false, nil
	}
	if ok, err := s.Store.TakeTokens(ctx, relayBucket, n, share); err != nil || !ok {
		return false, err
	}
	for until := now.Add(maxWait); ; {
		wait, err := s.pace(ctx, time.Now(), n)
		if err == nil && wait == 0 {
			return true, nil
		}
		if err != nil || time.Now().Add(wait).After(until) {
			_, terr := s.Store.TakeTokens(context.WithoutCancel(ctx), relayBucket, -n, share) // not used: give it back
			if err == nil {
				err = terr
			}
			return false, err
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(wait):
		}
	}
}

// Charge records a message to n recipients that goes out without waiting (a bounce report of the relay), so that the
// queue and the relay make room for it.
func (s *Shared) Charge(ctx context.Context, n int) error {
	row, _, err := s.Current(ctx, time.Now())
	if err != nil {
		return err
	}
	rate := s.Settings.Rate(row).Applied
	return s.Store.UpdateSendPace(ctx, s.lockTimeout(), func(at time.Time, p *store.SendPace) bool {
		paceForget(p, at)
		paceAdd(p, at, n, rate)
		return true
	})
}

// RateNow is the total rate the shared state allows at now: 0 while paused, the warm-up's rate, or the applied rate.
func (s *Shared) RateNow(row store.SendControl, c limiter.Control, now time.Time) float64 {
	return limiter.RateAt(s.machine(row), c, now)
}
