package sendctl

import (
	"math"
	"time"

	"github.com/kodbrew/openoutbox/internal/store"
)

const (
	// UnreadRate applies while the SES account's rate was never read and none is configured: the rate of an account in
	// the SES sandbox, the lowest there is (recipients per second).
	UnreadRate = 1
	// FixedRate applies to a sender without an SES account (OPENOUTBOX_SENDER=log), unless one is configured.
	FixedRate = 12
	// SESUnlimited is SES's own value for a 24-hour quota without a limit (SendQuota.Max24HourSend).
	SESUnlimited = -1
)

// Settings is what this process's environment says about the limits. The rest is in the send_control row.
type Settings struct {
	SES          bool    // mail goes to Amazon SES; false: the log sender, which has no account to read
	MaxRate      float64 // OPENOUTBOX_MAX_RATE; 0 = not set
	AccountDaily float64 // OPENOUTBOX_ACCOUNT_DAILY, used until the 24-hour quota was read once (50000)
	// Relay: the SMTP listener is on (OPENOUTBOX_SMTP_LISTEN), so the relay gets a part of each limit. Without it the
	// queue gets everything.
	Relay      bool
	RelayRate  float64 // OPENOUTBOX_RELAY_RATE, recipients per second (2); 0 = no limit of its own
	RelayDaily int     // OPENOUTBOX_RELAY_DAILY, recipients per rolling 24 hours (5000); 0 = the relay sends nothing
}

// Source says where an applied limit comes from.
type Source string

const (
	SourceManual  Source = "manual"   // an admin's own value (SetManual)
	SourceSES     Source = "ses"      // the account's own value
	SourceSetting Source = "setting"  // the environment
	SourceNotRead Source = "not_read" // UnreadRate
	SourceFixed   Source = "fixed"    // FixedRate
)

// Limit is one limit as it applies now, with everything that decided it. Recipients per second, or per 24 hours.
type Limit struct {
	SES     float64 // the account's value; 0 = never read, SESUnlimited = no limit
	Manual  float64 // the admin's value; 0 = none
	Setting float64 // the environment's value; 0 = none
	Applied float64 // the total for queue and relay together; +Inf = no limit
	Source  Source
	Capped  bool    // Source's value is above the account's, so the account's applies
	Queue   float64 // the queue's part of Applied
	Relay   float64 // the relay's part
	ReadAt  time.Time
	// FailedAt is when reading SES failed after ReadAt; zero: the last read went well (or there was none).
	FailedAt time.Time
}

// usable: a limit SES or an operator may give. SES leaves a value it does not know at 0.
func usable(v float64) bool { return v > 0 && !math.IsInf(v, 0) && !math.IsNaN(v) }

func failedAfter(failed, read time.Time) time.Time {
	if failed.After(read) {
		return failed
	}
	return time.Time{}
}

// atMostSES lowers the applied value to a known account value: whatever the source, SES's limit is never exceeded.
func (l *Limit) atMostSES() {
	if usable(l.SES) && l.Applied > l.SES {
		l.Applied, l.Capped = l.SES, true
	}
}

// Rate is the sending rate in force. This is the one place that decides it: the admin's value, else the environment's,
// else the account's, else (never read) UnreadRate; never above a known account value.
func (s Settings) Rate(c store.SendControl) Limit {
	l := Limit{SES: c.AccountMaxRate, Manual: c.ManualRate, Setting: s.MaxRate, ReadAt: c.AccountRateReadAt,
		FailedAt: failedAfter(c.AccountFailedAt, c.AccountRateReadAt)}
	switch {
	case usable(l.Manual):
		l.Applied, l.Source = l.Manual, SourceManual
	case usable(l.Setting):
		l.Applied, l.Source = l.Setting, SourceSetting
	case usable(l.SES):
		l.Applied, l.Source = l.SES, SourceSES
	case s.SES:
		l.Applied, l.Source = UnreadRate, SourceNotRead
	default:
		l.Applied, l.Source = FixedRate, SourceFixed
	}
	l.atMostSES()
	if s.Relay {
		l.Relay = l.Applied / 2 // at most half, so that the queue moves too
		if s.RelayRate > 0 {
			l.Relay = min(l.Relay, s.RelayRate)
		}
	}
	l.Queue = l.Applied - l.Relay
	return l
}

// Daily is the rolling 24-hour limit in force: the admin's value, else the account's, or OPENOUTBOX_ACCOUNT_DAILY until
// that was read once; never above a known account value.
func (s Settings) Daily(c store.SendControl) Limit {
	l := Limit{SES: c.AccountMax24h, Manual: c.ManualDaily, Setting: s.AccountDaily, ReadAt: c.AccountReadAt,
		FailedAt: failedAfter(c.AccountFailedAt, c.AccountReadAt)}
	switch {
	case usable(l.Manual):
		l.Applied, l.Source = l.Manual, SourceManual
	case l.SES == SESUnlimited:
		l.Applied, l.Source = math.Inf(1), SourceSES
	case usable(l.SES):
		l.Applied, l.Source = l.SES, SourceSES
	default:
		l.Applied, l.Source = l.Setting, SourceSetting
	}
	l.atMostSES()
	if s.Relay {
		l.Relay = min(float64(max(s.RelayDaily, 0)), math.Floor(l.Applied/2))
	}
	l.Queue = l.Applied - l.Relay
	return l
}
