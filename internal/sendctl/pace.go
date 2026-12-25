package sendctl

import (
	"context"
	"errors"
	"math"
	"time"

	"github.com/kodbrew/openoutbox/internal/limiter"
	"github.com/kodbrew/openoutbox/internal/store"
)

// Pacing keeps everything that goes to SES (the queue's leader, the relay on any replica, the relay's bounce reports)
// within the account's rate, also inside a single second: SES answers a burst with a throttle, which costs a cooldown
// and a warm-up. Every message books its start in the send_pace row (store.BookSend) and then waits for it in memory.
// The booking is the turn: whoever asks first goes first, whatever its size, and nobody can take its place. The row is
// the one place that knows what goes out when, so a leader change or a replica with another configuration cannot add
// up to more.
//
// When the turns are far apart (a rate below about 1 per second), a turn is out of reach of those who wait for a short
// time only, and who books earliest would always win. So the relay and the reports have a bucket each, of at most half
// and a quarter of the rate: whatever they ask for, at least a quarter of the turns is left to the queue, and the queue,
// which books the least far ahead, cannot take theirs.

// pausedWait is what Take answers while sending is paused: longer than any caller waits.
const pausedWait = time.Minute

// Take waits, at most maxWait, for the turn of a message to n recipients. It returns 0 when the message must go out
// now. Otherwise it may not go out, nothing is booked for it, and the result says how far away its turn would be.
func (s *Shared) Take(ctx context.Context, n int, maxWait time.Duration) (time.Duration, error) {
	for until := time.Now().Add(maxWait); ; {
		rate, second, err := s.paceRate(ctx)
		if err != nil {
			return 0, err
		}
		if rate <= 0 {
			return pausedWait, nil
		}
		wait, ok, err := s.book(ctx, n, rate, second, time.Until(until))
		if err != nil || !ok || wait <= 0 {
			return max(wait, 0), err
		}
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(wait):
		}
		// Sending may have been paused or slowed down meanwhile: then the old place is worth nothing.
		if now, _, err := s.paceRate(ctx); err != nil || now >= rate {
			return 0, err
		}
	}
}

func (s *Shared) book(ctx context.Context, n int, rate, second float64, maxWait time.Duration) (time.Duration, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, s.lockTimeout())
	defer cancel()
	return s.Store.BookSend(ctx, store.Booking{N: n, Rate: rate, PerSecond: second, MaxWait: max(maxWait, 0)})
}

// paceRate is the total rate in force now and the most recipients one second may hold.
func (s *Shared) paceRate(ctx context.Context) (rate, second float64, err error) {
	now := time.Now()
	row, c, err := s.Current(ctx, now)
	if err != nil {
		return 0, 0, err
	}
	rate = s.RateNow(row, c, now)
	return rate, perSecond(rate, row.AccountMaxRate), nil
}

// perSecond is the most recipients any one second may hold at a rate. A fraction cannot be sent: 1.5 per second is two
// in one second and one in the next. Where that would pass the account's own rate, the second holds only one.
func perSecond(rate, ses float64) float64 {
	second := math.Ceil(rate)
	if usable(ses) {
		second = min(second, ses)
	}
	return second
}

// The rows of rate_buckets: the relay's mail, and its bounce reports.
const (
	relayBucket  = "relay"
	reportBucket = "relay_reports"
)

// TakeRelay takes the relay's share of the rate for a relay message to n recipients and waits, at most maxWait, for its
// turn. When the share is used up it returns false at once.
func (s *Shared) TakeRelay(ctx context.Context, n int, maxWait time.Duration) (bool, error) {
	now := time.Now()
	row, c, err := s.Current(ctx, now)
	if err != nil {
		return false, err
	}
	l := s.Settings.Rate(row)
	rest, err := s.takeShare(ctx, relayBucket, s.RateNow(row, c, now)*l.Relay/l.Applied, n, maxWait)
	return err == nil && rest == 0, err
}

// takeShare takes n recipients from a bucket that refills at share per second, and then a turn, as Take does. When the
// bucket has no room the result is pausedWait.
func (s *Shared) takeShare(ctx context.Context, bucket string, share float64, n int, maxWait time.Duration) (time.Duration, error) {
	if share <= 0 {
		return pausedWait, nil
	}
	if ok, err := s.tokens(ctx, bucket, n, share); err != nil || !ok {
		return pausedWait, err
	}
	rest, err := s.Take(ctx, n, maxWait)
	if err == nil && rest == 0 {
		return 0, nil
	}
	_, terr := s.tokens(context.WithoutCancel(ctx), bucket, -n, share) // not used: give it back
	return rest, errors.Join(err, terr)
}

// tokens has a limit of its own: a bounce report waits for hours, and the ones behind it wait with it.
func (s *Shared) tokens(ctx context.Context, bucket string, n int, share float64) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, s.lockTimeout())
	defer cancel()
	return s.Store.TakeTokens(ctx, bucket, n, share)
}

const (
	reportTurn  = store.MaxBookAhead // how far ahead a bounce report books its turn
	reportRest  = 5 * time.Second    // the longest it rests before it looks again
	reportShare = 0.25               // the reports' part of the rate
)

// TakeReport waits until ctx ends for room for a bounce report of the relay to n recipients: its turn in the account's
// rate, and room in the daily limit. The report uses the whole account's daily room, not the relay's share: it must not
// be lost because the relay sent much today. The caller counts it with store.ReportSent.
func (s *Shared) TakeReport(ctx context.Context, n int) error {
	for {
		now := time.Now()
		rest := pausedWait
		row, c, err := s.Current(ctx, now)
		if err == nil {
			var used store.Usage
			if used, err = s.Store.SentUsage(ctx, now); err == nil && float64(used.Total()+n) <= s.Settings.Daily(row).Applied {
				if rest, err = s.takeShare(ctx, reportBucket, s.RateNow(row, c, now)*reportShare, n, reportTurn); err == nil && rest == 0 {
					return nil
				}
			}
		}
		if err != nil {
			rest = pausedWait
		}
		select {
		case <-ctx.Done():
			return errors.Join(errors.New("sendctl: no room for the bounce report"), err)
		case <-time.After(max(100*time.Millisecond, min(rest-reportTurn, reportRest))): // a far turn: until it can be booked
		}
	}
}

// RateNow is the total rate the shared state allows at now: 0 while paused, the warm-up's rate, or the applied rate.
func (s *Shared) RateNow(row store.SendControl, c limiter.Control, now time.Time) float64 {
	return limiter.RateAt(s.machine(row), c, now)
}
