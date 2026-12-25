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
	"github.com/kodbrew/openoutbox/internal/store"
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

// A message to more recipients than the relay may send to in a whole day waits at the mail server: the limit may be
// raised. The same with a share of 0.
func TestRelayMessageLargerThanTheDailyShare(t *testing.T) {
	for _, daily := range []int{2, 0} {
		e := newEnv(t)
		withControl(e, daily)
		id, secret := relayToken(t, e)
		rcpts := []string{"a@example.com", "b@example.com", "c@example.com"}
		if err := relayDeliver(t, e, id, secret, "ada@example.org", rcpts, humanMsg("ada@example.org", "l1@x")); code(err) != "451" {
			t.Errorf("three recipients, %d a day: %v, want 451", daily, err)
		}
		if n := len(e.ses.calls()); n != 0 {
			t.Errorf("ses calls = %d", n)
		}
		e.api.Control.Settings.RelayDaily = 5000
		if err := relayDeliver(t, e, id, secret, "ada@example.org", rcpts, humanMsg("ada@example.org", "l1@x")); err != nil {
			t.Errorf("the retry with a higher limit: %v", err)
		}
	}
}

// away makes the database fail for d, and then closes back.
func away(t *testing.T, e *env, d time.Duration, back chan<- struct{}) {
	if _, err := e.db.Exec(context.Background(), `ALTER TABLE messages RENAME TO messages_gone; ALTER TABLE send_pace RENAME TO send_pace_gone`); err != nil {
		t.Error(err)
	}
	go func() {
		defer close(back)
		time.Sleep(d)
		if _, err := e.db.Exec(context.Background(), `ALTER TABLE messages_gone RENAME TO messages; ALTER TABLE send_pace_gone RENAME TO send_pace`); err != nil {
			t.Error(err)
		}
	}()
}

// sweep is what the leader does with messages left in "sending", five minutes later.
func sweep(t *testing.T, e *env) {
	t.Helper()
	ctx := context.Background()
	if _, err := e.db.Exec(ctx, `UPDATE messages SET updated_at = now() - interval '1 hour' WHERE status = 'sending'`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.SweepStuck(ctx, 5*time.Minute); err != nil {
		t.Fatal(err)
	}
}

// The database goes away while a relay message waits for its turn, or right after SES refused it. The mail server gets
// 451, and its retry is really sent: it is not answered as if the first attempt had been.
func TestRelayRetryAfterTheDatabaseWasAway(t *testing.T) {
	for name, during := range map[string]bool{"while waiting": false, "after a refusal": true} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			queue := withControl(e, 5000)
			id, secret := relayToken(t, e)
			deliver := func() error {
				return relayDeliver(t, e, id, secret, "ada@example.org", []string{"ali@example.com"}, humanMsg("ada@example.org", "away@x"))
			}
			back := make(chan struct{})
			if during {
				e.ses.during = func() { away(t, e, time.Second, back) }
				e.ses.next = &ses.Error{Kind: ses.KindTransient, Code: "InternalFailure", Err: errors.New("down")}
			} else {
				e.api.Control.Settings.MaxRate, queue.Settings.MaxRate = 10, 10
				if _, err := queue.Take(context.Background(), 20, 0); err != nil { // the next turn is two seconds away
					t.Fatal(err)
				}
				time.AfterFunc(time.Second, func() { away(t, e, 2*time.Second, back) })
			}
			if err := deliver(); code(err) != "451" {
				t.Fatalf("without a database = %v, want 451", err)
			}
			<-back
			time.Sleep(2 * time.Second) // longer than the pause between two tries
			sweep(t, e)
			if err := deliver(); err != nil {
				t.Fatalf("retry: %v", err)
			}
			if n := len(e.ses.calls()); n != 1 {
				t.Fatalf("the retry was answered 250 and %d messages were sent", n)
			}
		})
	}
}

// SES took a relayed message, but it was swept before that could be recorded: the mail server gets its 250, and one line
// names both ids.
func TestRelayAcceptedButNotRecorded(t *testing.T) {
	e := newEnv(t)
	id, secret := relayToken(t, e)
	e.ses.during = func() { sweep(t, e) }
	if err := relayDeliver(t, e, id, secret, "ada@example.org", []string{"ali@example.com"}, humanMsg("ada@example.org", "late@x")); err != nil {
		t.Fatal(err)
	}
	if l := e.logs.String(); strings.Count(l, `"event":"message.sent_not_recorded"`) != 1 || strings.Contains(l, `"event":"relay.error"`) {
		t.Fatalf("logs = %s", l)
	}
}

// SES took a relayed message, but the database does not let it be recorded for longer than one try: the mail server gets
// its 250, and the record follows, with the time at which it was made.
func TestRelayRecordIsTriedAgain(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id, secret := relayToken(t, e)
	ctx := context.Background()
	const held = 8 * time.Second
	released := make(chan time.Time, 1)
	e.ses.during = func() {
		tx, err := e.db.Begin(ctx)
		if err != nil {
			t.Error(err)
			return
		}
		if _, err := tx.Exec(ctx, `SELECT 1 FROM messages FOR UPDATE`); err != nil {
			t.Error(err)
		}
		time.AfterFunc(held, func() { _ = tx.Rollback(ctx); released <- time.Now() })
	}
	start := time.Now()
	if err := relayDeliver(t, e, id, secret, "ada@example.org", []string{"ali@example.com"}, humanMsg("ada@example.org", "held@x")); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took >= held {
		t.Errorf("the mail server waited %s for its answer", took)
	}
	end := <-released
	for i := 0; ; i++ {
		var status string
		var at *time.Time
		if err := e.db.QueryRow(ctx, `SELECT status, sent_at FROM messages`).Scan(&status, &at); err != nil {
			t.Fatal(err)
		}
		if status == store.StatusSent {
			if behind := end.Sub(*at); behind > 6*time.Second { // a write that waited for the lock from the start
				t.Errorf("recorded %s before it was committed", behind)
			}
			break
		}
		if i > 100 {
			t.Fatalf("status = %q", status)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if u, err := e.st.SentUsage(ctx, time.Now()); err != nil || u.Relay != 1 {
		t.Errorf("daily use = %+v, %v", u, err)
	}
}
