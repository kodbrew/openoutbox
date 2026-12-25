package dispatch

import (
	"context"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/smithy-go"

	"github.com/kodbrew/openoutbox/internal/limiter"
	"github.com/kodbrew/openoutbox/internal/sched"
	"github.com/kodbrew/openoutbox/internal/sendctl"
	"github.com/kodbrew/openoutbox/internal/ses"
	"github.com/kodbrew/openoutbox/internal/store"
	"github.com/kodbrew/openoutbox/internal/testdb"
)

// used plants sent messages to n recipients in all, handed to SES age ago. The store starts afresh: what it knows of the
// past does not change in real life.
func (e *env) used(t *testing.T, kind string, prio, n int, age time.Duration) {
	t.Helper()
	at := time.Now().Add(-age)
	for ; n > 0; n -= 50 { // the most one message may have
		e.enqueue(t, "globex", prio, "used")
		if _, err := e.st.Pool().Exec(context.Background(), `UPDATE messages SET status = 'sent', kind = $1, recipient_count = $2,
			sent_at = $3 WHERE subject = 'used' AND status = 'queued'`, kind, min(n, 50), at); err != nil {
			t.Fatal(err)
		}
	}
	*e.st = *store.New(e.st.Pool(), []byte("test-pepper-test-pepper-test-pep"))
}

func (e *env) steps(t *testing.T, n int) {
	t.Helper()
	for range n {
		if _, err := e.d.Step(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
}

func thousand(relay bool) sendctl.Settings {
	return sendctl.Settings{MaxRate: 1000, AccountDaily: 1000, Relay: relay, RelayRate: 2, RelayDaily: 200}
}

// Bulk waits once the queue has used 80% of its daily share; the other classes go on to the full share.
func TestBulkWaitsFirst(t *testing.T) {
	for name, tc := range map[string]struct {
		used int
		want string
	}{
		"just under": {799, "critical,receipt,bulk"},
		"reached":    {800, "critical,receipt"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, limiter.Config{})
			withControl(t, e, thousand(false))
			e.used(t, "app", 2, tc.used-3, 23*time.Hour)
			e.used(t, "app", 2, 3, 24*time.Hour-1500*time.Millisecond) // leaves the window soon
			// The bulk message has waited past the starvation limit: that must not let it through either.
			e.d.picker = sched.New(sched.Config{Starve: time.Nanosecond, StarveEvery: time.Hour})
			e.enqueue(t, "acme", 3, "bulk")
			e.enqueue(t, "acme", 2, "receipt")
			e.enqueue(t, "sso", 1, "critical")
			e.steps(t, 4)
			got := e.fake.subjects()
			slices.Sort(got)
			want := strings.Split(tc.want, ",")
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Fatalf("sent %v, want %v", got, want)
			}
			// The window frees three recipients, the other two were used since: 799, and bulk goes on by itself.
			e.drain(t, func() bool { return slices.Contains(e.fake.subjects(), "bulk") }, 5*time.Second)
		})
	}
}

// Relay mail counts against the account's total also for a leader that runs without the relay.
func TestRelayUseCountsWithoutTheRelay(t *testing.T) {
	e := newEnv(t, limiter.Config{})
	withControl(t, e, thousand(false))
	e.used(t, "relay", 2, 600, time.Hour)
	e.used(t, "app", 2, 400, time.Hour)
	e.enqueue(t, "sso", 1, "critical")
	e.steps(t, 3)
	if e.fake.calls != 0 {
		t.Fatal("sent past the account's daily limit")
	}
}

// A message that does not fit in what is left of the day waits, and only that one: smaller and critical ones go on
// until the limit is used. Then the large one follows as soon as the window frees enough.
func TestOnlyWhatDoesNotFitWaits(t *testing.T) {
	e := newEnv(t, limiter.Config{})
	withControl(t, e, thousand(false))
	e.used(t, "app", 2, 987, time.Hour)
	e.used(t, "app", 2, 10, 24*time.Hour-3*time.Second) // three recipients are left, ten more in three seconds
	e.enqueue(t, "acme", 2, "ten")
	e.recipients(t, "ten", 10)
	e.enqueue(t, "acme", 2, "small")
	e.enqueue(t, "sso", 1, "critical")
	e.steps(t, 4)
	if got := e.fake.subjects(); !slices.Equal(got, []string{"critical", "small"}) {
		t.Fatalf("sent %v next to a message that does not fit", got)
	}
	if s := e.lim.Snapshot(time.Now()); s.State != limiter.Normal {
		t.Fatalf("state = %+v, with room left", s)
	}
	e.drain(t, func() bool { return slices.Contains(e.fake.subjects(), "ten") }, 8*time.Second)
}

// The daily limit is set to 40 by hand for a while, so the queue may send to 20: messages to 25 recipients stay queued
// and hold nobody up, and go out when the limit is automatic again.
func TestMessageLargerThanTheDailyShareWaits(t *testing.T) {
	e := newEnv(t, limiter.Config{})
	admin, _ := withControl(t, e, bigShares)
	daily := func(v *float64) {
		t.Helper()
		if _, _, err := admin.SetManual(context.Background(), time.Now(), sendctl.LimitDaily, v, nil); err != nil {
			t.Fatal(err)
		}
	}
	forty := 40.0
	daily(&forty)
	large := []string{"large1", "large2", "large3", "large4"}
	for _, subject := range large {
		e.enqueue(t, "acme", 1, subject)
		e.recipients(t, subject, 25)
	}
	e.enqueue(t, "acme", 1, "critical") // the same application and class, behind them
	e.enqueue(t, "acme", 2, "receipt")
	e.enqueue(t, "acme", 3, "bulk")
	e.steps(t, 6)
	if got := e.fake.subjects(); !slices.Equal(got, []string{"critical", "receipt", "bulk"}) {
		t.Fatalf("sent %v next to messages larger than the daily share", got)
	}
	for _, subject := range large {
		if got := e.statusOf(t, subject); got != store.StatusQueued {
			t.Fatalf("%s is %q", subject, got)
		}
	}
	daily(nil)
	e.drain(t, func() bool { return len(e.fake.subjects()) == 7 }, 5*time.Second)
	if got := e.fake.subjects()[3:]; !slices.Equal(got, large) {
		t.Fatalf("sent %v after the limit was raised", got)
	}
}

// A message that waited for a limit longer than the time retries may take still gets its retries.
func TestRetriesAfterALongWait(t *testing.T) {
	e := newEnv(t, limiter.Config{})
	withControl(t, e, bigShares)
	e.fake.errs = []error{&smithy.GenericAPIError{Code: "InternalFailure", Fault: smithy.FaultServer}}
	e.enqueue(t, "acme", 2, "m")
	if _, err := e.st.Pool().Exec(context.Background(), `UPDATE messages SET created_at = now() - interval '30 hours'`); err != nil {
		t.Fatal(err)
	}
	e.steps(t, 1)
	if got := e.statusOf(t, "m"); got != store.StatusQueued {
		t.Fatalf("%q after the first transient error", got)
	}
	e.drain(t, func() bool { return len(e.fake.subjects()) == 1 }, 5*time.Second)
}

// A leader is frozen past its lease while a message waits for its turn, and another one takes the message over. When the
// first wakes up, it must leave the message alone.
func TestFrozenLeaderLeavesTheMessageAlone(t *testing.T) {
	e := newEnv(t, limiter.Config{})
	withControl(t, e, sendctl.Settings{MaxRate: 1, AccountDaily: 50000})
	e.d.cfg.LeaseTTL = 300 * time.Millisecond
	e.enqueue(t, "acme", 2, "first")
	e.steps(t, 1)
	e.enqueue(t, "acme", 2, "second")
	took := make(chan error, 1)
	time.AfterFunc(600*time.Millisecond, func() { // the lease is over: the new leader has claimed it and is calling SES
		_, err := testdb.ClaimNext(context.Background(), e.st, 2, e.apps["acme"].ID)
		took <- err
	})
	_, _ = e.d.Step(context.Background()) // waits a second for its turn
	if err := <-took; err != nil {
		t.Fatal(err)
	}
	if got := e.statusOf(t, "second"); got != store.StatusSending {
		t.Fatalf("the message another leader is sending is %q again", got)
	}
	e.steps(t, 2)
	if got := e.fake.subjects(); !slices.Equal(got, []string{"first"}) {
		t.Fatalf("SES got %v from the leader that lost the message", got)
	}
}

func (e *env) statusOf(t *testing.T, subject string) (status string) {
	t.Helper()
	if err := e.st.Pool().QueryRow(context.Background(), `SELECT status FROM messages WHERE subject = $1`, subject).Scan(&status); err != nil {
		t.Fatal(err)
	}
	return status
}

// away makes the database's tables fail for d.
func (e *env) away(t *testing.T, d time.Duration) (back <-chan struct{}) {
	const gone, here = `ALTER TABLE messages RENAME TO messages_gone; ALTER TABLE send_pace RENAME TO send_pace_gone`,
		`ALTER TABLE messages_gone RENAME TO messages; ALTER TABLE send_pace_gone RENAME TO send_pace`
	if _, err := e.st.Pool().Exec(context.Background(), gone); err != nil {
		t.Error(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		time.Sleep(d)
		if _, err := e.st.Pool().Exec(context.Background(), here); err != nil {
			t.Error(err)
		}
	}()
	return done
}

// The database goes away for more than two seconds while a message waits for its turn: it is still sent, once.
func TestDatabaseAwayWhileAMessageWaits(t *testing.T) {
	e := newEnv(t, limiter.Config{})
	withControl(t, e, sendctl.Settings{MaxRate: 0.7, AccountDaily: 50000})
	e.enqueue(t, "acme", 2, "first")
	e.steps(t, 1)
	e.enqueue(t, "acme", 2, "second")
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Go(func() { _ = e.d.Run(ctx) })
	time.Sleep(700 * time.Millisecond) // it waits for 1.43 s
	back := e.away(t, 2500*time.Millisecond)
	<-back
	time.Sleep(3500 * time.Millisecond)
	cancel()
	wg.Wait()
	if got := e.fake.subjects(); !slices.Equal(got, []string{"first", "second"}) || e.statusOf(t, "second") != store.StatusSent {
		t.Fatalf("sent %v, the second message is %q", got, e.statusOf(t, "second"))
	}
}

type awaySES struct {
	*fakeSES
	during func()
}

func (a *awaySES) Send(ctx context.Context, m ses.Raw) (string, error) {
	if a.during != nil {
		a.during()
		a.during = nil
	}
	return a.fakeSES.Send(ctx, m)
}

// SES refuses a message for now, and the database is away when it should go back to the queue.
func TestDatabaseAwayAfterARefusal(t *testing.T) {
	for name, err := range map[string]error{
		"throttled": &smithy.GenericAPIError{Code: "TooManyRequestsException", Fault: smithy.FaultClient},
		"transient": &smithy.GenericAPIError{Code: "InternalFailure", Fault: smithy.FaultServer},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, limiter.Config{})
			withControl(t, e, bigShares)
			e.fake.errs = []error{err}
			e.d.sender = &awaySES{e.fake, func() { e.away(t, time.Second) }}
			e.enqueue(t, "acme", 2, "m")
			e.steps(t, 1)
			if got := e.statusOf(t, "m"); got != store.StatusQueued {
				t.Fatalf("the message is %q after the database came back", got)
			}
			e.drain(t, func() bool { return len(e.fake.subjects()) == 1 }, 5*time.Second)
		})
	}
}

// The account's daily limit goes up while the queue waits for room: it sends again without a restart. A pause that SES
// itself caused stays.
func TestRaisedDailyLimitEndsTheQueuesPause(t *testing.T) {
	e := newEnv(t, limiter.Config{})
	other, logs := withControl(t, e, thousand(false))
	ctx := context.Background()
	e.used(t, "app", 2, 1000, time.Hour)
	e.enqueue(t, "acme", 2, "waits")
	e.steps(t, 2)
	if s := e.lim.Snapshot(time.Now()); s.State != limiter.PausedQuota {
		t.Fatalf("state = %+v", s)
	}
	raise := func(daily float64) {
		t.Helper()
		if _, err := e.st.UpdateSendControl(ctx, time.Second, func(r *store.SendControl) error { r.AccountMax24h = daily; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	raise(5000)
	e.drain(t, func() bool { return len(e.fake.subjects()) == 1 }, 5*time.Second)
	if _, err := other.AccountQuota(ctx, time.Now(), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	e.steps(t, 1)
	raise(9000)
	before := strings.Count(logs.String(), "sending state changed")
	e.enqueue(t, "acme", 2, "held")
	e.steps(t, 5)
	if s := e.lim.Snapshot(time.Now()); s.State != limiter.PausedQuota || len(e.fake.subjects()) != 1 {
		t.Fatalf("a pause SES caused ended with a new limit: %+v", s)
	}
	if n := strings.Count(logs.String(), "sending state changed") - before; n > 0 {
		t.Fatalf("the state flapped %d times", n)
	}
}

// An admin changes a limit through another replica: the sender follows without a restart, down, up and back to automatic.
func TestManualLimitsReachTheSender(t *testing.T) {
	e := newEnv(t, limiter.Config{})
	other, _ := withControl(t, e, thousand(false))
	ctx := context.Background()
	set := func(name sendctl.LimitName, v float64) {
		t.Helper()
		value := &v
		if v == 0 {
			value = nil
		}
		if _, _, err := other.SetManual(ctx, time.Now(), name, value, nil); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ manual, want float64 }{{3, 3}, {200, 200}, {0, 1000}} {
		set(sendctl.LimitRate, tc.manual)
		e.steps(t, 1)
		if got := e.lim.Snapshot(time.Now()).Rate; got != tc.want {
			t.Fatalf("manual rate %v: sending at %v, want %v", tc.manual, got, tc.want)
		}
	}
	e.used(t, "app", 2, 100, time.Hour)
	e.enqueue(t, "acme", 2, "waits")
	set(sendctl.LimitDaily, 100)
	e.steps(t, 3)
	if n := len(e.fake.subjects()); n != 0 {
		t.Fatalf("%d sent past the manual daily limit", n)
	}
	set(sendctl.LimitDaily, 0)
	e.drain(t, func() bool { return len(e.fake.subjects()) == 1 }, 5*time.Second)
}

type timedSES struct {
	mu   sync.Mutex
	at   []time.Time
	from map[string]int
}

func (f *timedSES) take(who string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.at = append(f.at, time.Now())
	f.from[who]++
}

func (f *timedSES) Send(context.Context, ses.Raw) (string, error) { f.take("queue"); return "x", nil }

// Two replicas with a busy queue, a leader change in the middle, and the relay on both: in real time and through the
// database, all of them together stay within the account's rate in every second, and follow a change of it.
func TestReplicasAndRelayStayWithinTheRate(t *testing.T) {
	e := newEnv(t, limiter.Config{})
	const before, after = 20, 8
	setRate := func(v float64) {
		if _, err := e.st.UpdateSendControl(context.Background(), time.Second, func(r *store.SendControl) error { r.AccountMaxRate = v; return nil }); err != nil {
			t.Error(err)
		}
	}
	setRate(before)
	for range 150 {
		e.enqueue(t, "acme", 2, "m")
	}
	fake := &timedSES{from: map[string]int{}}
	settings := sendctl.Settings{SES: true, AccountDaily: 50000, Relay: true, RelayRate: 5, RelayDaily: 5000}
	log := slog.New(slog.NewJSONHandler(io.Discard, nil))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var wg sync.WaitGroup
	start := func(ctx context.Context, holder string) {
		ctl := &sendctl.Shared{Store: e.st, Limits: testLimits, Settings: settings, CacheFor: 50 * time.Millisecond, Log: log}
		d := New(Config{Holder: holder, Control: ctl, Poll: 5 * time.Millisecond, LeaseTTL: 3 * time.Second}, e.st, limiter.New(limiter.Config{MaxRate: 1}, time.Now()),
			sched.New(sched.Config{Starve: time.Hour}), fake, log)
		wg.Go(func() { _ = d.Run(ctx) })
		wg.Go(func() { // the relay on this replica
			for ctx.Err() == nil {
				if ok, _ := ctl.TakeRelay(ctx, 1, time.Second); ok {
					fake.take("relay")
				}
				time.Sleep(5 * time.Millisecond)
			}
		})
	}
	first, stopFirst := context.WithCancel(ctx)
	start(first, "one")
	start(ctx, "two")
	time.Sleep(2 * time.Second)
	stopFirst() // the lease moves on
	time.Sleep(3 * time.Second)
	setRate(after)
	time.Sleep(300 * time.Millisecond) // the replicas' caches
	changed := time.Now()
	time.Sleep(3 * time.Second)
	cancel()
	wg.Wait()

	// The database decides when a message may go; the call to SES follows a little later, so allow one message of jitter.
	worst := func(from, to time.Time) (w int) {
		for i, a := range fake.at {
			n := 0
			for _, b := range fake.at[i:] {
				if !a.Before(from) && b.Before(to) && b.Sub(a) < time.Second {
					n++
				}
			}
			w = max(w, n)
		}
		return w
	}
	end := time.Now()
	if w := worst(time.Time{}, changed); w > before+1 {
		t.Errorf("%d in one second, SES allows %d", w, before)
	}
	if w := worst(changed.Add(time.Second), end); w > after+1 {
		t.Errorf("%d in one second after the rate went down to %d", w, after)
	}
	if fake.from["queue"] < 35 || fake.from["relay"] < 10 {
		t.Errorf("sent %v: both must make progress", fake.from)
	}
	t.Logf("sent %v", fake.from)
}

// The sender rests while it waits for room, instead of claiming and requeueing the same message in a loop.
func TestLongWaitDoesNotSpin(t *testing.T) {
	e := newEnv(t, limiter.Config{})
	withControl(t, e, sendctl.Settings{MaxRate: 0.1, AccountDaily: 50000})
	e.enqueue(t, "acme", 2, "first")
	e.enqueue(t, "acme", 2, "second")
	e.steps(t, 1)
	w, err := e.d.Step(context.Background())
	if err != nil || w < time.Second {
		t.Fatalf("wait after a requeue = %s, %v", w, err)
	}
}
