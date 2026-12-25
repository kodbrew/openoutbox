package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kodbrew/openoutbox/internal/sendctl"
	"github.com/kodbrew/openoutbox/internal/store"
)

type limitJSON struct {
	SES       *float64   `json:"ses"`
	Unlimited bool       `json:"ses_unlimited"`
	Manual    *float64   `json:"manual"`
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
		Revision    int64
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

func TestSetLimit(t *testing.T) {
	e := newEnv(t)
	s := e.login("root@example.org")
	e.row(func(r *store.SendControl) { r.AccountMaxRate, r.AccountMax24h = 14, 50000 })
	put := func(as session, limit string, body any) (int, string) {
		t.Helper()
		w := e.do(as, "PUT", "/admin/api/sending/limits/"+limit, body)
		return w.Code, w.Body.String()
	}
	set := func(limit string, v any) sendingJSON {
		t.Helper()
		if code, body := put(s, limit, map[string]any{"value": v, "revision": e.sending(s).Limits.Revision}); code != 200 {
			t.Fatalf("%s = %v: %d %s", limit, v, code, body)
		}
		return e.sending(s)
	}

	if r := set("rate", 5).Limits.Rate; !is(r.Manual, 5) || !is(r.Applied, 5) || r.Source != "manual" || !is(r.SES, 14) || r.Capped {
		t.Errorf("manual rate: %+v", r)
	}
	if r := set("rate", 20).Limits.Rate; !is(r.Manual, 20) || !is(r.Applied, 14) || !r.Capped { // saved, and the SES value applies
		t.Errorf("above SES: %+v", r)
	}
	if d := set("daily", 20).Limits.Daily; !is(d.Applied, 20) || !is(d.Queue, 10) || d.Relay != 10 {
		t.Errorf("small daily limit: %+v", d)
	}
	if r := set("rate", nil).Limits; r.Rate.Manual != nil || r.Rate.Source != "ses" || !is(r.Daily.Manual, 20) {
		t.Errorf("back to automatic: %+v", r)
	}

	// The audit log has who, the old and the new value, for every change and no other.
	var al struct {
		Entries []struct {
			Actor, Action, Target string
			Before, After         json.RawMessage
		} `json:"entries"`
	}
	decodeBody(t, e.do(s, "GET", "/admin/api/audit?action=sending.limit", nil), &al)
	var got []string
	for _, x := range al.Entries {
		got = append(got, x.Actor+" "+x.Target+" "+string(x.Before)+" "+string(x.After))
	}
	want := []string{ // newest first
		`root@example.org rate {"mode": "manual", "value": 20} {"mode": "automatic"}`,
		`root@example.org daily {"mode": "automatic"} {"mode": "manual", "value": 20}`,
		`root@example.org rate {"mode": "manual", "value": 5} {"mode": "manual", "value": 20}`,
		`root@example.org rate {"mode": "automatic"} {"mode": "manual", "value": 5}`,
	}
	if norm := func(x []string) string { return strings.ReplaceAll(strings.Join(x, "\n"), " ", "") }; norm(got) != norm(want) {
		t.Errorf("audit log:\n%s", strings.Join(got, "\n"))
	}

	// Refused values change nothing and say which numbers are accepted.
	audits, rev := e.auditCount(), e.sending(s).Limits.Revision
	for _, tc := range []struct{ limit, value string }{
		{"rate", "0"}, {"rate", "-1"}, {"rate", "0.05"}, {"rate", "10001"}, {"rate", "1e999"}, {"rate", `"NaN"`}, {"rate", `"Infinity"`},
		{"rate", `"12"`}, {"rate", `""`}, {"rate", "true"}, {"daily", "0"}, {"daily", "-5"}, {"daily", "9"}, {"daily", "10.5"}, {"daily", "1e12"},
	} {
		code, body := put(s, tc.limit, map[string]any{"value": json.RawMessage(tc.value), "revision": rev})
		if code != http.StatusBadRequest || !strings.Contains(body, `"invalid_limit"`) || !strings.Contains(body, "from") {
			t.Errorf("%s = %s: %d %s", tc.limit, tc.value, code, body)
		}
	}
	for _, body := range []map[string]any{{"value": 5}, {"revision": rev}, {}} {
		if code, _ := put(s, "rate", body); code != http.StatusBadRequest {
			t.Errorf("%v: %d", body, code)
		}
	}
	if code, _ := put(s, "hourly", map[string]any{"value": 5, "revision": rev}); code != http.StatusNotFound {
		t.Errorf("unknown limit: %d", code)
	}
	if code, body := put(s, "rate", map[string]any{"value": 7, "revision": rev - 1}); code != http.StatusConflict || !strings.Contains(body, "concurrent_change") {
		t.Errorf("outdated revision: %d %s", code, body)
	}
	// A viewer sees the limits and cannot change them; nobody can without the CSRF token.
	view := e.login("view@example.org")
	if code, _ := put(view, "rate", map[string]any{"value": 5, "revision": rev}); code != http.StatusForbidden {
		t.Errorf("viewer: %d", code)
	}
	if code, _ := put(session{cookie: s.cookie}, "rate", map[string]any{"value": 5, "revision": rev}); code != http.StatusForbidden {
		t.Errorf("without the CSRF token: %d", code)
	}
	if code, _ := put(session{}, "rate", map[string]any{"value": 5, "revision": rev}); code != http.StatusUnauthorized {
		t.Errorf("without a session: %d", code)
	}
	if after := e.sending(s).Limits; e.auditCount() != audits || after.Revision != rev || after.Rate.Manual != nil {
		t.Errorf("a refused change left a trace: %+v", after)
	}
}

// A queued message to more recipients than the queue may send to in 24 hours says so, as long as that is true.
func TestMessageWaitsForTheDailyLimit(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.srv.Control.CacheFor = time.Nanosecond
	app, _ := e.st.AppBySlug(ctx, "acme")
	to := make([]string, 25)
	for i := range to {
		to[i] = "r" + strconv.Itoa(i) + "@example.net"
	}
	m, err := e.st.Enqueue(ctx, store.NewMessage{AppID: app.ID, ForAppID: app.ID, TokenID: "oobk_live_0000000000000000",
		Mode: "live", IdempotencyKey: "k1", RequestHash: store.HashRequest([]byte("k1")), Priority: 2,
		FromAddr: "no-reply@acme.example", Recipients: to, Subject: "s", Text: "t"})
	if err != nil {
		t.Fatal(err)
	}
	s := e.login("view@example.org")
	share := func() *float64 {
		t.Helper()
		var out struct {
			Message struct {
				DailyShare *float64 `json:"daily_share"`
			} `json:"message"`
		}
		w := e.do(s, "GET", "/admin/api/messages/"+m.ID.String(), nil)
		if w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		decodeBody(t, w, &out)
		return out.Message.DailyShare
	}
	if v := share(); v != nil {
		t.Errorf("without a small limit: %v", *v)
	}
	e.row(func(r *store.SendControl) { r.ManualDaily = 40 })
	if v := share(); !is(v, 20) {
		t.Errorf("with a daily limit of 40, half for the relay: %v", v)
	}
	e.row(func(r *store.SendControl) { r.ManualDaily = 0 })
	if v := share(); v != nil {
		t.Errorf("after the limit was raised: %v", *v)
	}
}
