package dispatch

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/smithy-go"

	"github.com/kodbrew/openoutbox/internal/limiter"
	"github.com/kodbrew/openoutbox/internal/sendctl"
)

type lockedBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}
func (l *lockedBuf) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

var testLimits = limiter.Config{WarmupStart: 1000, WarmupStep: time.Second, CooldownBase: 300 * time.Millisecond, CooldownMax: time.Second}

// withControl gives the dispatcher the shared state and returns a second view of it (another replica, the relay, or
// an operator's admin command), plus the dispatcher's log.
func withControl(t *testing.T, e *env, settings sendctl.Settings) (*sendctl.Shared, *lockedBuf) {
	t.Helper()
	logs := &lockedBuf{}
	e.d.log = slog.New(slog.NewJSONHandler(logs, nil))
	mk := func() *sendctl.Shared {
		return &sendctl.Shared{Store: e.st, Limits: testLimits, Settings: settings, CacheFor: time.Nanosecond, Log: e.d.log}
	}
	e.d.cfg.Control = mk()
	return mk(), logs
}

var bigShares = sendctl.Settings{MaxRate: 1000, AccountDaily: 50000, Relay: true, RelayRate: 2, RelayDaily: 5000}

func TestQueueThrottleIsShared(t *testing.T) {
	e := newEnv(t, limiter.Config{})
	other, _ := withControl(t, e, bigShares)
	e.fake.errs = []error{&smithy.GenericAPIError{Code: "TooManyRequestsException", Message: "Maximum sending rate exceeded.", Fault: smithy.FaultClient}}
	e.enqueue(t, "acme", 2, "a")
	if _, err := e.d.Step(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, c, err := other.Current(context.Background(), time.Now()); err != nil || c.State != limiter.Paused {
		t.Fatalf("the relay's view after a queue throttle: %+v %v", c, err)
	}
	// The shared cooldown ends and the queue sends again.
	e.drain(t, func() bool { return len(e.fake.subjects()) == 1 }, 5*time.Second)
}

func TestSharedPauseStopsTheQueue(t *testing.T) {
	e := newEnv(t, limiter.Config{})
	op, logs := withControl(t, e, bigShares)
	e.d.cfg.PausedLongAfter = time.Millisecond
	ctx := context.Background()
	if _, err := op.Pause(ctx, time.Now(), "operator", "test"); err != nil {
		t.Fatal(err)
	}
	e.enqueue(t, "sso", 1, "x")
	time.Sleep(5 * time.Millisecond)
	for range 3 {
		if _, err := e.d.Step(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if e.fake.calls != 0 {
		t.Fatal("the queue sent during an operator's pause on another replica")
	}
	if !strings.Contains(logs.String(), `"event":"sender.paused_long"`) {
		t.Error("no sender.paused_long line for a pause older than PausedLongAfter")
	}
	if _, err := op.Resume(ctx, time.Now(), "operator", "test done"); err != nil {
		t.Fatal(err)
	}
	e.drain(t, func() bool { return len(e.fake.subjects()) == 1 }, 5*time.Second)
}

func TestUnreadableControlStopsPicking(t *testing.T) {
	e := newEnv(t, limiter.Config{})
	_, logs := withControl(t, e, bigShares)
	ctx := context.Background()
	if _, err := e.st.Pool().Exec(ctx, `ALTER TABLE send_control RENAME TO send_control_gone`); err != nil {
		t.Fatal(err)
	}
	e.enqueue(t, "sso", 1, "x")
	for range 3 {
		if _, err := e.d.Step(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if e.fake.calls != 0 {
		t.Fatal("sent without the shared state")
	}
	if !strings.Contains(logs.String(), `"event":"sender.control_unreadable"`) {
		t.Error("no sender.control_unreadable line")
	}
}

func TestQueueShareComesFromTheAccount(t *testing.T) {
	e := newEnv(t, limiter.Config{})
	// 3 − 1 (the relay's, at most half) = 2 recipients for the queue; bulk is not involved.
	withControl(t, e, sendctl.Settings{MaxRate: 1000, AccountDaily: 3, Relay: true, RelayDaily: 2})
	e.enqueue(t, "acme", 2, "zeroth")
	e.enqueue(t, "acme", 2, "first")
	e.enqueue(t, "acme", 2, "second")
	e.drain(t, func() bool { return len(e.fake.subjects()) == 2 }, 5*time.Second)
	if _, err := e.d.Step(context.Background()); err != nil {
		t.Fatal(err)
	}
	if s := e.lim.Snapshot(time.Now()); s.State != limiter.PausedQuota {
		t.Fatalf("state = %s, want paused_quota", s.State)
	}
	if len(e.fake.subjects()) != 2 {
		t.Fatal("sent past the queue's share")
	}
}
