package sendctl

import (
	"errors"
	"math"
	"testing"

	"github.com/kodbrew/openoutbox/internal/store"
)

func TestRateInForce(t *testing.T) {
	for name, tc := range map[string]struct {
		set     Settings
		ses     float64
		manual  float64
		applied float64
		source  Source
		capped  bool
	}{
		"SES as it is":                    {Settings{SES: true}, 14, 0, 14, SourceSES, false},
		"setting below SES":               {Settings{SES: true, MaxRate: 12}, 14, 0, 12, SourceSetting, false},
		"setting above SES":               {Settings{SES: true, MaxRate: 50}, 14, 0, 14, SourceSetting, true},
		"never read":                      {Settings{SES: true}, 0, 0, 1, SourceNotRead, false},
		"never read, setting":             {Settings{SES: true, MaxRate: 12}, 0, 0, 12, SourceSetting, false},
		"never read, setting below 1":     {Settings{SES: true, MaxRate: 0.5}, 0, 0, 0.5, SourceSetting, false},
		"no SES sender":                   {Settings{}, 0, 0, 12, SourceFixed, false},
		"no SES sender, setting":          {Settings{MaxRate: 3}, 0, 0, 3, SourceSetting, false},
		"manual before the setting":       {Settings{SES: true, MaxRate: 12}, 14, 5, 5, SourceManual, false},
		"manual above the setting":        {Settings{SES: true, MaxRate: 5}, 14, 12, 12, SourceManual, false},
		"manual above SES":                {Settings{SES: true}, 14, 20, 14, SourceManual, true},
		"SES went below the manual value": {Settings{SES: true}, 3, 12, 3, SourceManual, true},
		"never read, manual":              {Settings{SES: true}, 0, 20, 20, SourceManual, false},
		"no SES sender, manual":           {Settings{}, 0, 4, 4, SourceManual, false},
		"fractional":                      {Settings{SES: true, MaxRate: 1.5}, 14, 0, 1.5, SourceSetting, false},
	} {
		l := tc.set.Rate(store.SendControl{AccountMaxRate: tc.ses, ManualRate: tc.manual})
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

func TestManualDaily(t *testing.T) {
	set := Settings{SES: true, AccountDaily: 50000, Relay: true, RelayDaily: 5000}
	for name, tc := range map[string]struct {
		ses, manual, applied, relay float64
		source                      Source
		capped                      bool
	}{
		"below SES":        {200000, 20000, 20000, 5000, SourceManual, false},
		"above SES":        {200000, 300000, 200000, 5000, SourceManual, true},
		"SES went below":   {200, 20000, 200, 100, SourceManual, true},
		"never read":       {0, 70000, 70000, 5000, SourceManual, false},
		"unlimited":        {SESUnlimited, 70000, 70000, 5000, SourceManual, false},
		"small, relay too": {200000, MinManualDaily, 10, 5, SourceManual, false},
		"automatic":        {200000, 0, 200000, 5000, SourceSES, false},
	} {
		l := set.Daily(store.SendControl{AccountMax24h: tc.ses, ManualDaily: tc.manual})
		if l.Applied != tc.applied || l.Source != tc.source || l.Capped != tc.capped || l.Relay != tc.relay || l.Queue != tc.applied-tc.relay {
			t.Errorf("%s: %+v", name, l)
		}
	}
}

func TestCheckManual(t *testing.T) {
	bad := []float64{0, -1, math.NaN(), math.Inf(1), math.Inf(-1), 1e300}
	for _, v := range append(bad, 0.09, 10001) {
		if err := CheckManual(LimitRate, v); !errors.Is(err, ErrLimitValue) {
			t.Errorf("rate %v: %v", v, err)
		}
	}
	for _, v := range append(bad, 9, 10.5, 100_000_001) {
		if err := CheckManual(LimitDaily, v); !errors.Is(err, ErrLimitValue) {
			t.Errorf("daily %v: %v", v, err)
		}
	}
	for name, vs := range map[LimitName][]float64{LimitRate: {0.1, 1.5, 12, 10000}, LimitDaily: {10, 50000, 100_000_000}} {
		for _, v := range vs {
			if err := CheckManual(name, v); err != nil {
				t.Errorf("%s %v: %v", name, v, err)
			}
		}
	}
}
