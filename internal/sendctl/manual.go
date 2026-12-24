package sendctl

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/kodbrew/openoutbox/internal/store"
)

// LimitName is one of the two sending limits an admin can set by hand.
type LimitName string

const (
	LimitRate  LimitName = "rate"  // recipients per second
	LimitDaily LimitName = "daily" // recipients per rolling 24 hours
)

// Bounds of a manual value. Stopping is not one of them: that is Pause. The least daily limit leaves room for both
// queue and relay; the largest values are far above any SES account's and only catch a slip of the keyboard.
const (
	MinManualRate  = 0.1
	MaxManualRate  = 10_000
	MinManualDaily = 10
	MaxManualDaily = 100_000_000
)

var (
	// ErrLimitValue wraps a refused manual value; its text is for the person who typed it.
	ErrLimitValue = errors.New("invalid limit")
	// ErrLimitsChanged: someone changed a limit after the caller read them.
	ErrLimitsChanged = errors.New("the sending limits were changed meanwhile")
)

type limitValueError string

func (e limitValueError) Error() string { return string(e) }
func (limitValueError) Unwrap() error   { return ErrLimitValue }

// CheckManual refuses a manual value outside the bounds, and a daily limit that is not a whole number.
func CheckManual(name LimitName, v float64) error {
	switch name {
	case LimitRate:
		if !(v >= MinManualRate && v <= MaxManualRate) { // also refuses NaN
			return limitValueError("the rate must be a number from 0.1 to 10,000 per second")
		}
	case LimitDaily:
		if !(v >= MinManualDaily && v <= MaxManualDaily) || v != math.Trunc(v) {
			return limitValueError("the daily limit must be a whole number from 10 to 100,000,000")
		}
	default:
		return fmt.Errorf("sendctl: no limit named %q", name)
	}
	return nil
}

// SetManual stores the manual value of one limit, or with nil removes it (back to automatic). Every replica applies it
// within CacheFor; the sending state does not change. With a revision, the change is refused with ErrLimitsChanged when
// someone else changed a limit after the caller read that revision. It returns the row before and after.
func (s *Shared) SetManual(ctx context.Context, now time.Time, name LimitName, value *float64, revision *int64) (before, after store.SendControl, err error) {
	v := 0.0
	if value != nil {
		v = *value
		if err := CheckManual(name, v); err != nil {
			return before, after, err
		}
	}
	after, err = s.Store.UpdateSendControl(ctx, s.lockTimeout(), func(r *store.SendControl) error {
		before = *r
		if revision != nil && *revision != r.LimitsRevision {
			return ErrLimitsChanged
		}
		if name == LimitRate {
			r.ManualRate = v
		} else {
			r.ManualDaily = v
		}
		r.LimitsRevision++
		return nil
	})
	if err != nil {
		return before, after, err
	}
	s.remember(after, now)
	return before, after, nil
}

// ManualAudit is one limit's setting as the audit log keeps it.
func ManualAudit(c store.SendControl, name LimitName) map[string]any {
	v := c.ManualRate
	if name == LimitDaily {
		v = c.ManualDaily
	}
	if v == 0 {
		return map[string]any{"mode": "automatic"}
	}
	return map[string]any{"mode": "manual", "value": v}
}
