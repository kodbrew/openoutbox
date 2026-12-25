package dispatch

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/smithy-go"

	"github.com/kodbrew/openoutbox/internal/limiter"
	"github.com/kodbrew/openoutbox/internal/sched"
	"github.com/kodbrew/openoutbox/internal/ses"
	"github.com/kodbrew/openoutbox/internal/store"
	"github.com/kodbrew/openoutbox/internal/testdb"
	"github.com/kodbrew/openoutbox/internal/token"
)

type fakeSES struct {
	mu    sync.Mutex
	sent  []ses.Raw
	errs  []error // returned in order, then success
	calls int
}

func (f *fakeSES) Send(_ context.Context, m ses.Raw) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if len(f.errs) > 0 {
		err := f.errs[0]
		f.errs = f.errs[1:]
		if err != nil {
			return "", ses.Classify(err)
		}
	}
	f.sent = append(f.sent, m)
	return "ses-" + strings.Repeat("x", len(f.sent)), nil
}

func (f *fakeSES) subjects() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, m := range f.sent {
		for _, line := range strings.Split(string(m.Data), "\r\n") {
			if s, ok := strings.CutPrefix(line, "Subject: "); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

type env struct {
	st    *store.Store
	apps  map[string]store.App
	toks  map[string]string
	lim   *limiter.Limiter
	fake  *fakeSES
	d     *Dispatcher
	count int
}

func newEnv(t *testing.T, lcfg limiter.Config) *env {
	t.Helper()
	ctx := context.Background()
	e := &env{st: store.New(testdb.New(t), []byte("test-pepper-test-pepper-test-pep")), apps: map[string]store.App{}, toks: map[string]string{}, fake: &fakeSES{}}
	for _, slug := range []string{"sso", "acme", "globex"} {
		a, err := e.st.CreateApp(ctx, store.App{Slug: slug, Name: slug, MaxPriority: 1, DefaultPriority: 2})
		if err != nil {
			t.Fatal(err)
		}
		id, _, err := e.st.CreateToken(ctx, a.ID, token.Live, nil, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		e.apps[slug], e.toks[slug] = a, id
	}
	if lcfg.MaxRate == 0 {
		lcfg = limiter.Config{MaxRate: 1000, WarmupStart: 1000, WarmupStep: time.Second, CooldownBase: 300 * time.Millisecond, CooldownMax: time.Second}
	}
	e.lim = limiter.New(lcfg, time.Now())
	e.d = New(Config{Holder: "test", Poll: 10 * time.Millisecond, Backoff: []time.Duration{50 * time.Millisecond}},
		e.st, e.lim, sched.New(sched.Config{Starve: time.Hour, StarveEvery: time.Second}), e.fake,
		slog.New(slog.NewJSONHandler(io.Discard, nil)))
	return e
}

func (e *env) enqueue(t *testing.T, app string, prio int, subject string) {
	t.Helper()
	e.count++
	key := subject + "-" + strings.Repeat("k", e.count)
	_, err := e.st.Enqueue(context.Background(), store.NewMessage{
		AppID: e.apps[app].ID, ForAppID: e.apps[app].ID, TokenID: e.toks[app], Mode: "live", IdempotencyKey: key,
		RequestHash: store.HashRequest([]byte(key)), Priority: prio, FromAddr: "no-reply@" + app + ".com",
		Recipients: []string{"r@example.com"}, Subject: subject, Text: "t",
	})
	if err != nil {
		t.Fatal(err)
	}
}

// drain steps until nothing is left to do or the deadline passes.
func (e *env) drain(t *testing.T, until func() bool, deadline time.Duration) {
	t.Helper()
	ctx := context.Background()
	end := time.Now().Add(deadline)
	for time.Now().Before(end) {
		if until() {
			return
		}
		w, err := e.d.Step(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if w > 0 {
			time.Sleep(min(w, 20*time.Millisecond))
		}
	}
	if !until() {
		t.Fatal("condition not reached before the deadline")
	}
}

func TestPriorityOrder(t *testing.T) {
	e := newEnv(t, limiter.Config{})
	e.enqueue(t, "globex", 3, "bulk1")
	e.enqueue(t, "acme", 2, "receipt1")
	e.enqueue(t, "sso", 1, "reset1")
	e.enqueue(t, "acme", 2, "receipt2")
	e.drain(t, func() bool { return len(e.fake.subjects()) == 4 }, 5*time.Second)
	got := strings.Join(e.fake.subjects(), ",")
	if got != "reset1,receipt1,receipt2,bulk1" {
		t.Fatalf("order = %s", got)
	}
	heads, _ := e.st.Heads(context.Background(), store.AnySize, store.AnySize)
	if len(heads) != 0 {
		t.Fatalf("queue not empty: %+v", heads)
	}
}

func TestThrottlePausesThenResumes(t *testing.T) {
	e := newEnv(t, limiter.Config{})
	throttle := &smithy.GenericAPIError{Code: "TooManyRequestsException", Message: "Maximum sending rate exceeded.", Fault: smithy.FaultClient}
	e.fake.errs = []error{throttle}
	e.enqueue(t, "sso", 1, "a")
	e.enqueue(t, "acme", 2, "b")

	// First step: throttled. The message goes back to the queue and the limiter pauses.
	if _, err := e.d.Step(context.Background()); err != nil {
		t.Fatal(err)
	}
	if s := e.lim.Snapshot(time.Now()); s.State != limiter.Paused {
		t.Fatalf("state = %s, want paused", s.State)
	}
	// While paused nothing is handed to SES, critical included.
	for i := 0; i < 5; i++ {
		if _, err := e.d.Step(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if e.fake.calls != 1 {
		t.Fatalf("SES called %d times during the pause", e.fake.calls)
	}
	// After the 300 ms cooldown both go out, critical first.
	e.drain(t, func() bool { return len(e.fake.subjects()) == 2 }, 5*time.Second)
	if got := strings.Join(e.fake.subjects(), ","); got != "a,b" {
		t.Fatalf("after resume: %s", got)
	}
}

func TestRejectedAndRetry(t *testing.T) {
	e := newEnv(t, limiter.Config{})
	rejected := &smithy.GenericAPIError{Code: "MessageRejected", Message: "nope", Fault: smithy.FaultClient}
	transient := &smithy.GenericAPIError{Code: "InternalFailure", Fault: smithy.FaultServer}
	e.fake.errs = []error{rejected, transient}
	e.enqueue(t, "acme", 2, "r1")
	e.enqueue(t, "acme", 2, "r2")
	e.drain(t, func() bool { return len(e.fake.subjects()) == 1 }, 5*time.Second)
	if got := e.fake.subjects(); got[0] != "r2" {
		t.Fatalf("sent %v, want r2 after one retry", got)
	}
	evs, err := e.st.ListEvents(context.Background(), e.apps["acme"].ID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var types []string
	for _, ev := range evs {
		types = append(types, ev.Type)
	}
	if strings.Join(types, ",") != "queued,queued,rejected,sent" {
		t.Fatalf("events = %v", types)
	}
}

func TestOnlyLeaderSends(t *testing.T) {
	e := newEnv(t, limiter.Config{})
	ok, err := e.st.TryLease(context.Background(), leaseName, "other-replica", time.Minute)
	if err != nil || !ok {
		t.Fatal("could not plant the other replica's lease")
	}
	e.enqueue(t, "acme", 2, "x")
	for i := 0; i < 3; i++ {
		if _, err := e.d.Step(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if e.d.Leader() || e.fake.calls != 0 {
		t.Fatalf("follower sent: leader=%v calls=%d", e.d.Leader(), e.fake.calls)
	}
}

func TestManualPause(t *testing.T) {
	e := newEnv(t, limiter.Config{})
	e.lim.Pause(time.Now())
	e.enqueue(t, "sso", 1, "x")
	for i := 0; i < 3; i++ {
		if _, err := e.d.Step(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if e.fake.calls != 0 {
		t.Fatal("sent while manually paused")
	}
	e.lim.Resume(time.Now())
	e.drain(t, func() bool { return len(e.fake.subjects()) == 1 }, 5*time.Second)
}

func TestDailyQuotaShare(t *testing.T) {
	e := newEnv(t, limiter.Config{})
	e.d.cfg.DailyQuota = 1
	e.enqueue(t, "acme", 2, "first")
	e.enqueue(t, "acme", 2, "second")
	e.drain(t, func() bool { return len(e.fake.subjects()) == 1 }, 5*time.Second)
	if _, err := e.d.Step(context.Background()); err != nil {
		t.Fatal(err)
	}
	if s := e.lim.Snapshot(time.Now()); s.State != limiter.PausedQuota {
		t.Fatalf("state = %s, want paused_quota", s.State)
	}
	if len(e.fake.subjects()) != 1 {
		t.Fatal("sent past the daily share")
	}
}
