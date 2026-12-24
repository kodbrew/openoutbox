package admin

import (
	"context"
	"testing"
	"time"

	"github.com/kodbrew/openoutbox/internal/sendctl"
	"github.com/kodbrew/openoutbox/internal/store"
)

type limitJSON struct {
	SES       *float64   `json:"ses"`
	Unlimited bool       `json:"ses_unlimited"`
	Setting   *float64   `json:"setting"`
	Applied   *float64   `json:"applied"`
	Source    string     `json:"source"`
	Capped    bool       `json:"capped"`
	Queue     *float64   `json:"queue"`
	Relay     float64    `json:"relay"`
	ReadAt    *time.Time `json:"read_at"`
	FailedAt  *time.Time `json:"failed_at"`
}

type sendingJSON struct {
	State     string  `json:"state"`
	SESSender bool    `json:"ses_sender"`
	Relay     bool    `json:"relay_enabled"`
	RateNow   float64 `json:"rate_now"`
	Limits    struct {
		Rate, Daily limitJSON
	} `json:"limits"`
}

// row changes the shared state as another replica would, and makes this one read it again.
func (e *tenv) row(fn func(*store.SendControl)) {
	e.t.Helper()
	if _, err := e.st.UpdateSendControl(context.Background(), time.Second, func(r *store.SendControl) error { fn(r); return nil }); err != nil {
		e.t.Fatal(err)
	}
}

func (e *tenv) sending(s session) sendingJSON {
	e.t.Helper()
	e.srv.Control.CacheFor = time.Nanosecond
	w := e.do(s, "GET", "/admin/api/sending", nil)
	if w.Code != 200 {
		e.t.Fatalf("sending: %d %s", w.Code, w.Body)
	}
	var out sendingJSON
	decodeBody(e.t, w, &out)
	return out
}

func is(p *float64, want float64) bool { return p != nil && *p == want }

func TestSendingLimits(t *testing.T) {
	e := newEnv(t)
	s := e.login("view@example.org")

	got := e.sending(s) // never read
	if r := got.Limits.Rate; !got.SESSender || !got.Relay || got.RateNow != 1 || r.SES != nil || r.Setting != nil || !is(r.Applied, 1) ||
		r.Source != "not_read" || !is(r.Queue, 0.5) || r.Relay != 0.5 || r.ReadAt != nil || r.FailedAt != nil {
		t.Errorf("never read: %+v", got)
	}
	if d := got.Limits.Daily; d.SES != nil || !is(d.Applied, 50000) || d.Source != "setting" || !is(d.Queue, 45000) || d.Relay != 5000 {
		t.Errorf("never read, daily: %+v", d)
	}

	read := time.Now().Add(-time.Hour)
	e.row(func(r *store.SendControl) {
		r.AccountMaxRate, r.AccountRateReadAt, r.AccountMax24h, r.AccountReadAt = 14, read, sendctl.SESUnlimited, read
		r.AccountFailedAt = read.Add(15 * time.Minute)
	})
	got = e.sending(s)
	if r := got.Limits.Rate; !is(r.SES, 14) || !is(r.Applied, 14) || r.Source != "ses" || !is(r.Queue, 12) || r.ReadAt == nil || r.FailedAt == nil || got.RateNow != 14 {
		t.Errorf("read, then failed: %+v", r)
	}
	if d := got.Limits.Daily; !d.Unlimited || d.SES != nil || d.Applied != nil || d.Queue != nil || d.Relay != 5000 || d.Source != "ses" {
		t.Errorf("unlimited: %+v", d)
	}

	e.srv.Control.Settings.MaxRate = 50
	if r := e.sending(s).Limits.Rate; !is(r.Setting, 50) || !is(r.Applied, 14) || r.Source != "setting" || !r.Capped {
		t.Errorf("setting above SES: %+v", r)
	}
	e.srv.Control.Settings.MaxRate = 12
	if _, err := e.srv.Control.Throttle(context.Background(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if got = e.sending(s); got.State != "paused" || got.RateNow != 0 || !is(got.Limits.Rate.Applied, 12) {
		t.Errorf("throttled: %+v", got)
	}
}
