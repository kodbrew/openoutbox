package sendctl

import (
	"math"
	"testing"

	"github.com/kodbrew/openoutbox/internal/store"
)

func TestRateInForce(t *testing.T) {
	for name, tc := range map[string]struct {
		set     Settings
		ses     float64
		applied float64
		source  Source
		capped  bool
	}{
		"SES as it is":                {Settings{SES: true}, 14, 14, SourceSES, false},
		"setting below SES":           {Settings{SES: true, MaxRate: 12}, 14, 12, SourceSetting, false},
		"setting above SES":           {Settings{SES: true, MaxRate: 50}, 14, 14, SourceSetting, true},
		"never read":                  {Settings{SES: true}, 0, 1, SourceNotRead, false},
		"never read, setting":         {Settings{SES: true, MaxRate: 12}, 0, 12, SourceSetting, false},
		"never read, setting below 1": {Settings{SES: true, MaxRate: 0.5}, 0, 0.5, SourceSetting, false},
		"no SES sender":               {Settings{}, 0, 12, SourceFixed, false},
		"no SES sender, setting":      {Settings{MaxRate: 3}, 0, 3, SourceSetting, false},
		"fractional":                  {Settings{SES: true, MaxRate: 1.5}, 14, 1.5, SourceSetting, false},
	} {
		l := tc.set.Rate(store.SendControl{AccountMaxRate: tc.ses})
		if l.Applied != tc.applied || l.Source != tc.source || l.Capped != tc.capped {
			t.Errorf("%s: %+v", name, l)
		}
		if l.Relay != 0 || l.Queue != l.Applied {
			t.Errorf("%s: without the relay the queue gets everything: %+v", name, l)
		}
	}
}

// With the relay on, both parts are above zero and add up to the total, whatever the numbers.
func TestSharesAddUp(t *testing.T) {
	for _, ses := range []float64{0, 1, 1.7, 2, 3, 14, 500} {
		for _, relay := range []float64{0, 0.3, 2, 100} {
			l := Settings{SES: true, Relay: true, RelayRate: relay}.Rate(store.SendControl{AccountMaxRate: ses})
			if l.Relay <= 0 || l.Queue <= 0 || l.Relay+l.Queue != l.Applied || l.Relay > l.Applied/2 || (relay > 0 && l.Relay > relay) {
				t.Errorf("SES %v, relay %v: %+v", ses, relay, l)
			}
		}
	}
	for _, ses := range []float64{0, 2, 3, 200, 9999, 50000, -1} {
		l := Settings{SES: true, AccountDaily: 50000, Relay: true, RelayDaily: 5000}.Daily(store.SendControl{AccountMax24h: ses})
		if l.Relay < 1 || l.Queue < 1 || (!math.IsInf(l.Applied, 1) && l.Relay+l.Queue != l.Applied) || l.Relay > 5000 {
			t.Errorf("SES %v per day: %+v", ses, l)
		}
	}
}

func TestDailyInForce(t *testing.T) {
	set := Settings{SES: true, AccountDaily: 50000, Relay: true, RelayDaily: 5000}
	if l := set.Daily(store.SendControl{}); l.Applied != 50000 || l.Queue != 45000 || l.Source != SourceSetting {
		t.Errorf("before the first read: %+v", l)
	}
	// SES's value as it is: no margin.
	if l := set.Daily(store.SendControl{AccountMax24h: 200000}); l.Applied != 200000 || l.Queue != 195000 || l.Source != SourceSES {
		t.Errorf("read: %+v", l)
	}
	// No relay: nothing is set aside for it.
	set.Relay = false
	if l := set.Daily(store.SendControl{AccountMax24h: 200000}); l.Queue != 200000 || l.Relay != 0 {
		t.Errorf("without the relay: %+v", l)
	}
	set.Relay, set.RelayDaily = true, 0
	if l := set.Daily(store.SendControl{AccountMax24h: 200000}); l.Queue != 200000 || l.Relay != 0 {
		t.Errorf("relay share 0: %+v", l)
	}
}
