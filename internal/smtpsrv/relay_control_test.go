package smtpsrv_test

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/kodbrew/openoutbox/internal/limiter"
	"github.com/kodbrew/openoutbox/internal/sendctl"
	"github.com/kodbrew/openoutbox/internal/ses"
)

var relayLimits = limiter.Config{WarmupStart: 1, WarmupStep: 30 * time.Second, CooldownBase: time.Minute, CooldownMax: 15 * time.Minute}

// withControl gives the relay the shared sending state and returns another view of it (the queue's leader, or an
// operator's admin command).
func withControl(e *env, relayDaily int) *sendctl.Shared {
	// The relay's bucket is empty at the migration, which the package's first test may follow within a second.
	if _, err := e.st.Pool().Exec(context.Background(), `UPDATE rate_buckets SET updated_at = now() - interval '1 minute'`); err != nil {
		panic(err)
	}
	mk := func() *sendctl.Shared {
		return &sendctl.Shared{Store: e.st, Limits: relayLimits, CacheFor: time.Nanosecond, Log: slog.New(slog.NewJSONHandler(e.logs, nil)),
			Settings: sendctl.Settings{MaxRate: 1000, AccountDaily: 50000, Relay: true, RelayRate: 500, RelayDaily: relayDaily}}
	}
	e.api.Control = mk()
	return mk()
}

func TestRelayObeysAnOperatorPause(t *testing.T) {
	e := newEnv(t)
	op := withControl(e, 5000)
	id, secret := relayToken(t, e)
	ctx := context.Background()
	if _, err := op.Pause(ctx, time.Now(), "operator", "test"); err != nil {
		t.Fatal(err)
	}
	if err := relayDeliver(t, e, id, secret, "ada@example.org", []string{"ali@example.com"}, humanMsg("ada@example.org", "p1@x")); code(err) != "451" {
		t.Fatalf("relay during a pause = %v, want 451", err)
	}
	if n := len(e.ses.calls()); n != 0 {
		t.Fatalf("ses calls during a pause = %d", n)
	}
	if !strings.Contains(e.logs.String(), `"event":"relay.sending_paused"`) {
		t.Error("no relay.sending_paused line")
	}
	if _, err := op.Resume(ctx, time.Now(), "operator", "done"); err != nil {
		t.Fatal(err)
	}
	if err := relayDeliver(t, e, id, secret, "ada@example.org", []string{"ali@example.com"}, humanMsg("ada@example.org", "p1@x")); err != nil {
		t.Fatalf("relay after resume: %v", err)
	}
}

func TestRelayThrottlePausesTheQueue(t *testing.T) {
	e := newEnv(t)
	queue := withControl(e, 5000)
	id, secret := relayToken(t, e)
	e.ses.failNext(&ses.Error{Kind: ses.KindThrottled, Code: "TooManyRequestsException", Err: errors.New("rate")})
	if err := relayDeliver(t, e, id, secret, "ada@example.org", []string{"ali@example.com"}, humanMsg("ada@example.org", "t1@x")); code(err) != "451" {
		t.Fatalf("throttled = %v, want 451", err)
	}
	if _, c, err := queue.Current(context.Background(), time.Now()); err != nil || c.State != limiter.Paused {
		t.Fatalf("the queue's view after a relay throttle: %+v %v", c, err)
	}
	// The relay itself now waits out the shared cooldown without calling SES.
	if err := relayDeliver(t, e, id, secret, "ada@example.org", []string{"ali@example.com"}, humanMsg("ada@example.org", "t1@x")); code(err) != "451" {
		t.Fatalf("relay during the cooldown = %v, want 451", err)
	}
	if n := len(e.ses.calls()); n != 0 {
		t.Fatalf("ses calls = %d", n)
	}
}

func TestRelayDailyShare(t *testing.T) {
	e := newEnv(t)
	withControl(e, 2)
	id, secret := relayToken(t, e)
	if err := relayDeliver(t, e, id, secret, "ada@example.org", []string{"a@example.com", "b@example.com"}, humanMsg("ada@example.org", "d1@x")); err != nil {
		t.Fatalf("within the share: %v", err)
	}
	if !strings.Contains(e.logs.String(), `"event":"relay.quota_high"`) {
		t.Error("no relay.quota_high line at 100% of the share")
	}
	if err := relayDeliver(t, e, id, secret, "ada@example.org", []string{"c@example.com"}, humanMsg("ada@example.org", "d2@x")); code(err) != "451" {
		t.Fatalf("past the share = %v, want 451", err)
	}
	if !strings.Contains(e.logs.String(), `"event":"relay.quota_exceeded"`) {
		t.Error("no relay.quota_exceeded line")
	}
	if n := len(e.ses.calls()); n != 1 {
		t.Errorf("ses calls = %d, want 1", n)
	}
}

func TestRelayFailsClosedWithoutTheSharedState(t *testing.T) {
	e := newEnv(t)
	withControl(e, 5000)
	id, secret := relayToken(t, e)
	if _, err := e.db.Exec(context.Background(), `ALTER TABLE send_control RENAME TO send_control_gone`); err != nil {
		t.Fatal(err)
	}
	if err := relayDeliver(t, e, id, secret, "ada@example.org", []string{"ali@example.com"}, humanMsg("ada@example.org", "u1@x")); code(err) != "451" {
		t.Fatalf("relay without the shared state = %v, want 451", err)
	}
	if n := len(e.ses.calls()); n != 0 {
		t.Fatalf("ses calls = %d", n)
	}
	if !strings.Contains(e.logs.String(), `"event":"relay.control_unreadable"`) {
		t.Error("no relay.control_unreadable line")
	}
}
