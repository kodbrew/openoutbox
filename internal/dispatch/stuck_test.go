package dispatch

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kodbrew/openoutbox/internal/api"
	"github.com/kodbrew/openoutbox/internal/db"
	"github.com/kodbrew/openoutbox/internal/limiter"
	"github.com/kodbrew/openoutbox/internal/sched"
	"github.com/kodbrew/openoutbox/internal/sendctl"
	"github.com/kodbrew/openoutbox/internal/sesevents"
	"github.com/kodbrew/openoutbox/internal/store"
	"github.com/kodbrew/openoutbox/internal/testdb"
	"github.com/kodbrew/openoutbox/internal/token"
)

// hold opens a transaction that runs sql and stays open, as a replica that stopped in the middle of it leaves behind.
func (e *env) hold(t *testing.T, sql string, args ...any) (release func()) {
	t.Helper()
	ctx := context.Background()
	tx, err := e.st.Pool().Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	release = sync.OnceFunc(func() { _ = tx.Rollback(ctx) })
	t.Cleanup(release)
	if _, err := tx.Exec(ctx, sql, args...); err != nil {
		t.Fatal(err)
	}
	return release
}

func (e *env) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := e.st.Pool().Exec(context.Background(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

// run steps in the background until the test ends, so that a step that hangs fails the test and does not hang it.
func (e *env) run(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = e.d.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
}

func eventually(t *testing.T, within time.Duration, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(within); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("not within %s: %s", within, what)
		}
	}
}

// Someone holds the row of a message that was left in "sending": the sweep passes it by, the queue goes on, and a
// later sweep takes it up.
func TestHeldRowDoesNotStopTheQueue(t *testing.T) {
	e := newEnv(t, limiter.Config{})
	e.enqueue(t, "acme", 2, "stuck")
	e.exec(t, `UPDATE messages SET status = 'sending', updated_at = now() - interval '10 minutes'`)
	for range 40 {
		e.enqueue(t, "acme", 2, "m")
	}
	release := e.hold(t, `UPDATE messages SET status = 'sent' WHERE subject = 'stuck'`)
	e.run(t)
	eventually(t, 20*time.Second, "all 40 sent", func() bool { return len(e.fake.subjects()) == 40 })
	if got := e.statusOf(t, "stuck"); got != store.StatusSending {
		t.Fatalf("the held message is %q", got)
	}
	release()
	if n, err := e.st.SweepStuck(context.Background(), 5*time.Minute); n != 1 || err != nil {
		t.Fatalf("the next sweep: %d, %v", n, err)
	}
	if got := e.statusOf(t, "stuck"); got != store.StatusFailed {
		t.Fatalf("after the next sweep it is %q", got)
	}
}

// Someone holds the row of the message that is next: the ones behind it go out, and it follows once it is free.
func TestHeldNextMessageDoesNotStopTheQueue(t *testing.T) {
	e := newEnv(t, limiter.Config{})
	e.enqueue(t, "acme", 2, "next")
	for range 5 {
		e.enqueue(t, "acme", 2, "m")
	}
	release := e.hold(t, `UPDATE messages SET idempotency_key = NULL WHERE subject = 'next'`)
	e.run(t)
	eventually(t, 20*time.Second, "the 5 behind it sent", func() bool { return len(e.fake.subjects()) == 5 })
	release()
	eventually(t, 20*time.Second, "the held one sent", func() bool { return len(e.fake.subjects()) == 6 })
}

// No call of a step waits without a limit, whatever is locked: the step fails, and works again afterwards.
func TestStepIsBounded(t *testing.T) {
	for _, table := range []string{"leases", "messages", "apps", "send_control", "send_pace"} {
		t.Run(table, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, limiter.Config{})
			withControl(t, e, bigShares)
			e.enqueue(t, "acme", 2, "m")
			release := e.hold(t, `LOCK TABLE `+table+` IN ACCESS EXCLUSIVE MODE`)
			done := make(chan struct{})
			go func() { defer close(done); _, _ = e.d.Step(context.Background()) }()
			select {
			case <-done:
			case <-time.After(45 * time.Second):
				t.Error("the step still waits after 45 s")
			}
			release()
			<-done
			e.d.nextLease = time.Time{}
			e.drain(t, func() bool { return len(e.fake.subjects()) == 1 }, 5*time.Second)
		})
	}
}

// SES took the message, but its claim was over before that could be recorded: one line names both ids, and no address.
func TestAcceptedButNotRecorded(t *testing.T) {
	const event = `"event":"message.sent_not_recorded"`
	e := newEnv(t, limiter.Config{})
	_, logs := withControl(t, e, bigShares)
	e.enqueue(t, "acme", 2, "recorded")
	e.steps(t, 1)
	if strings.Contains(logs.String(), event) {
		t.Fatalf("logged for a recorded message: %s", logs)
	}
	e.d.sender = &awaySES{e.fake, func() {
		e.exec(t, `UPDATE messages SET updated_at = now() - interval '1 hour' WHERE status = 'sending'`)
		if _, err := e.st.SweepStuck(context.Background(), 5*time.Minute); err != nil {
			t.Error(err)
		}
	}}
	e.enqueue(t, "acme", 2, "late")
	e.steps(t, 1)
	if got := e.statusOf(t, "late"); got != store.StatusFailed {
		t.Fatalf("status = %q", got)
	}
	var id string
	if err := e.st.Pool().QueryRow(context.Background(), `SELECT id FROM messages WHERE subject = 'late'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	var line string
	for l := range strings.SplitSeq(logs.String(), "\n") {
		if strings.Contains(l, event) {
			line = l
		}
	}
	if !strings.Contains(line, `"WARN"`) || !strings.Contains(line, id) || !strings.Contains(line, `"ses-xx"`) || strings.Contains(line, "@") {
		t.Fatalf("line = %q", line)
	}
}

// SES's event is applied before the sender records that SES took the message: the event is that record, the message
// counts in the daily use, and nothing is logged.
func TestEventBeforeTheRecord(t *testing.T) {
	ctx := context.Background()
	for status, ev := range map[string]sesevents.Event{
		store.StatusDelivered:  {Type: sesevents.Delivery},
		store.StatusBounced:    {Type: sesevents.Bounce, BounceType: "Permanent"},
		store.StatusComplained: {Type: sesevents.Complaint},
	} {
		t.Run(status, func(t *testing.T) {
			e := newEnv(t, limiter.Config{})
			_, logs := withControl(t, e, bigShares)
			e.enqueue(t, "acme", 2, "m")
			e.d.sender = &awaySES{e.fake, func() {
				if err := e.st.Pool().QueryRow(ctx, `SELECT id::text FROM messages`).Scan(&ev.TaggedID); err != nil {
					t.Error(err)
				}
				ev.ID, ev.SESMessageID, ev.Recipients = "e", "ses-x", []string{"r@example.com"}
				if _, err := e.st.ApplySESEvent(ctx, ev); err != nil {
					t.Error(err)
				}
			}}
			e.steps(t, 1)
			if got := e.statusOf(t, "m"); got != status {
				t.Errorf("status = %q", got)
			}
			if u, err := e.st.SentUsage(ctx, time.Now()); err != nil || u.App != 1 {
				t.Errorf("daily use = %+v, %v", u, err)
			}
			if strings.Contains(logs.String(), "sent_not_recorded") {
				t.Errorf("logged: %s", logs)
			}
		})
	}
}

// Looking up the waiting mail takes too long, for all classes together and for bulk alone: the others go out, and bulk
// follows once it can be read.
func TestSlowLookupDoesNotStopTheQueue(t *testing.T) {
	e := newEnv(t, limiter.Config{})
	_, logs := withControl(t, e, bigShares)
	e.d.cfg.DBTimeout = 300 * time.Millisecond
	slow := true
	e.d.headsOf = func(ctx context.Context, classes []int, room int, skip ...uuid.UUID) ([]store.Head, error) {
		if slow && slices.Contains(classes, 3) {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return e.st.HeadsOf(ctx, classes, room, skip...)
	}
	e.enqueue(t, "globex", 3, "bulk")
	for range 5 {
		e.enqueue(t, "acme", 2, "receipt")
	}
	e.enqueue(t, "sso", 1, "critical")
	sent := func(n int) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); len(e.fake.subjects()) < n; {
			if time.Now().After(end) {
				t.Fatalf("sent %v", e.fake.subjects())
			}
			_, _ = e.d.Step(context.Background())
		}
	}
	sent(6)
	if got := e.fake.subjects(); got[0] != "critical" || slices.Contains(got, "bulk") {
		t.Fatalf("sent %v", got)
	}
	if n := strings.Count(logs.String(), `"event":"sender.lookup_slow"`); n == 0 || n > 5 {
		t.Errorf("%d lines for one class at rest", n)
	}
	slow = false
	e.d.resting[3] = time.Now()
	sent(7)

	// A class that takes long and has nothing to send does not keep the ones behind it from their turn.
	e.d.slowUntil = time.Now().Add(time.Minute)
	clear(e.d.resting)
	e.d.headsOf = func(ctx context.Context, classes []int, room int, skip ...uuid.UUID) ([]store.Head, error) {
		if classes[0] != 3 {
			time.Sleep(200 * time.Millisecond)
		}
		return e.st.HeadsOf(ctx, classes, room, skip...)
	}
	e.enqueue(t, "globex", 3, "bulk")
	sent(8)
}

// The database never answers a caller that is not the sender and waits long: the sender does not wait with it, however
// often that caller tries again. (The admin panel, the third such caller, has the same test in its package.)
func TestUnansweredCallerDoesNotStopTheQueue(t *testing.T) {
	for name, call := range map[string]func(ctx context.Context, e *env, ctl *sendctl.Shared) error{
		"bounce report": func(ctx context.Context, _ *env, ctl *sendctl.Shared) error { return ctl.TakeReport(ctx, 1) },
		"relay": func(ctx context.Context, e *env, ctl *sendctl.Shared) error {
			srv := &api.Server{Store: e.st, Log: e.d.log, Sender: e.fake, Control: ctl}
			for ctx.Err() == nil { // a mail server that tries again at once
				if res, _ := srv.Relay(ctx, store.Principal{TokenID: e.toks["acme"], AppID: e.apps["acme"].ID, AppSlug: "acme", Mode: token.Live,
					Scopes: []string{"relay"}, MaxPriority: 1}, api.RelayMessage{HeaderFrom: "a@acme.com", Rcpts: []string{"r@example.com"}}); res != api.RelayDeferred {
					t.Errorf("relay answered %v", res)
				}
			}
			return ctx.Err()
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, limiter.Config{})
			pool, hit := testdb.Unanswered(t, e.st.Pool(), "relay_reports")
			e.st = store.New(pool, []byte("test-pepper-test-pepper-test-pep"))
			e.d.store, e.d.headsOf = e.st, e.st.HeadsOf
			ctl, _ := withControl(t, e, bigShares)
			for range 20 {
				e.enqueue(t, "sso", 1, "critical")
			}
			ctx, cancel := context.WithTimeout(testdb.Drop(context.Background()), 3*time.Minute)
			done := make(chan error, 1)
			go func() { done <- call(ctx, e, ctl) }()
			t.Cleanup(func() { cancel(); <-done })
			<-hit
			e.run(t)
			eventually(t, 4*time.Second, "all 20 sent", func() bool { return len(e.fake.subjects()) == 20 })
			select {
			case <-hit: // it gave up by itself, and its next try gets no answer either
			case <-time.After(20 * time.Second):
				t.Fatal("the caller still waits for its first read")
			}
			e.enqueue(t, "sso", 1, "critical")
			eventually(t, 4*time.Second, "the later one sent", func() bool { return len(e.fake.subjects()) == 21 })
		})
	}
}

// Critical mail whose lookup takes long, but finds some, goes out one after the other. Mail of the other classes is looked
// up meanwhile, and follows.
func TestSlowCriticalMailDoesNotRest(t *testing.T) {
	e := newEnv(t, limiter.Config{})
	withControl(t, e, bigShares)
	e.d.cfg.DBTimeout = 300 * time.Millisecond
	e.d.slowUntil = time.Now().Add(time.Minute)
	critical := 0
	e.d.headsOf = func(ctx context.Context, classes []int, room int, skip ...uuid.UUID) ([]store.Head, error) {
		if classes[0] == 1 {
			critical++
			time.Sleep(100 * time.Millisecond) // more than a quarter of the limit
		}
		return e.st.HeadsOf(ctx, classes, room, skip...)
	}
	e.enqueue(t, "acme", 2, "receipt")
	for range 10 {
		e.enqueue(t, "sso", 1, "critical")
	}
	e.steps(t, 10)
	if got := e.fake.subjects(); len(got) != 10 || slices.Contains(got, "receipt") {
		t.Fatalf("after 10 steps: sent %v", got)
	}
	e.steps(t, 2) // the first finds no critical mail: now it rests, and the others go out at full speed
	if got := e.fake.subjects(); len(got) != 11 || got[10] != "receipt" || critical != 11 {
		t.Fatalf("with %d lookups of critical mail: sent %v", critical, got)
	}
	for range 5 {
		e.enqueue(t, "acme", 2, "receipt")
	}
	e.steps(t, 5)
	if got := e.fake.subjects(); len(got) != 16 || critical != 11 {
		t.Fatalf("with %d lookups of critical mail: sent %v", critical, got)
	}
}

// However slow each class is, the lookups of one step end within twice the limit: 10 s of the lease's 15.
func TestSlowLookupsStayWithinTheLease(t *testing.T) {
	e := newEnv(t, limiter.Config{})
	e.d.cfg.DBTimeout = 300 * time.Millisecond
	for name, found := range map[string][]store.Head{"nothing found": nil, "critical mail found": {{Priority: 1, AppSlug: "sso"}}} {
		e.d.slowUntil = time.Now().Add(time.Minute)
		clear(e.d.resting)
		e.d.headsOf = func(ctx context.Context, classes []int, _ int, _ ...uuid.UUID) ([]store.Head, error) {
			if classes[0] == 1 && found != nil {
				time.Sleep(400 * time.Millisecond)
				return found, nil
			}
			<-ctx.Done()
			return nil, ctx.Err()
		}
		start := time.Now()
		hs, err := e.d.heads(context.Background(), start, 1)
		if took := time.Since(start); err != nil || len(hs) != len(found) || took > 2*e.d.cfg.DBTimeout+100*time.Millisecond {
			t.Errorf("%s: %d heads after %s, %v", name, len(hs), took, err)
		}
	}
}

// The status shows that SES took the message, but from another call: the message went out twice, and that is logged.
func TestSentTwiceIsLogged(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, limiter.Config{})
	_, logs := withControl(t, e, bigShares)
	e.enqueue(t, "acme", 2, "m")
	e.d.sender = &awaySES{e.fake, func() {
		ev := sesevents.Event{ID: "e", Type: sesevents.Delivery, SESMessageID: "ses-first", Recipients: []string{"r@example.com"}}
		if err := e.st.Pool().QueryRow(ctx, `SELECT id::text FROM messages`).Scan(&ev.TaggedID); err != nil {
			t.Error(err)
		}
		if _, err := e.st.ApplySESEvent(ctx, ev); err != nil {
			t.Error(err)
		}
	}}
	e.steps(t, 1)
	if got := e.statusOf(t, "m"); got != store.StatusDelivered {
		t.Errorf("status = %q", got)
	}
	if u, err := e.st.SentUsage(ctx, time.Now()); err != nil || u.App != 1 {
		t.Errorf("daily use = %+v, %v", u, err)
	}
	if n := strings.Count(logs.String(), `"event":"message.sent_not_recorded"`); n != 1 {
		t.Errorf("%d lines: %s", n, logs)
	}
}

// ---- a replica that stops in the middle of the "sent" record ----

const (
	replicaEnv  = "OPENOUTBOX_TEST_REPLICA"       // set in the process that TestReplicaStopsWhileRecordingSent starts
	scaleEnv    = "OPENOUTBOX_TEST_REPLICA_SCALE" // 1: the production times
	markSentSQL = "ses_message_id = $3"
)

// stopTimes are the production times divided by scale, so their ratio stays.
func stopTimes(scale float64, holder string) Config {
	s := func(d time.Duration) time.Duration { return time.Duration(float64(d) / scale) }
	return Config{Holder: holder, LeaseTTL: s(15 * time.Second), SweepEvery: s(time.Minute), StuckAfter: s(5 * time.Minute),
		DBTimeout: s(5 * time.Second), Poll: 20 * time.Millisecond}
}

func testScale(t *testing.T) float64 {
	t.Helper()
	scale := 20.0
	if v := os.Getenv(scaleEnv); v != "" {
		var err error
		if scale, err = strconv.ParseFloat(v, 64); err != nil {
			t.Fatal(err)
		}
	}
	return scale
}

// stopAt says "stopped" once, before or after the statement that records the first message as sent, and then waits for a
// line on standard input.
type stopAt struct {
	when string
	once sync.Once
}

type sqlKey struct{}

func (s *stopAt) at(when, sql string) {
	if when == s.when && strings.Contains(sql, markSentSQL) {
		s.once.Do(func() {
			fmt.Println("stopped")
			_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
		})
	}
}

func (s *stopAt) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	s.at("before", q.SQL)
	return context.WithValue(ctx, sqlKey{}, q.SQL)
}

func (s *stopAt) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryEndData) {
	sql, _ := ctx.Value(sqlKey{}).(string)
	s.at("after", sql)
}

// TestReplicaProcess is not a test of its own: it is the replica that is stopped, in a process of its own.
func TestReplicaProcess(t *testing.T) {
	dsn := os.Getenv(replicaEnv)
	if dsn == "" {
		t.Skip("started by TestReplicaStopsWhileRecordingSent")
	}
	ctx := context.Background()
	pool, err := db.Open(ctx, dsn, db.WithTracer(&stopAt{when: os.Getenv(replicaEnv + "_WHEN")}))
	if err != nil {
		t.Fatal(err)
	}
	d := New(stopTimes(testScale(t), "stopped"), store.New(pool, []byte("test-pepper-test-pepper-test-pep")), limiter.New(limiter.Config{MaxRate: 1000}, time.Now()),
		sched.New(sched.Config{Starve: time.Hour}), &fakeSES{}, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	_ = d.Run(ctx)
}

// cable forwards connections to the database until it is cut: from then on nothing passes, and nobody is told.
type cable struct {
	net.Listener
	cut atomic.Bool
}

func newCable(t *testing.T, to string) *cable {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	c := &cable{Listener: l}
	t.Cleanup(func() { _ = l.Close() })
	pass := func(dst, src net.Conn) {
		buf := make([]byte, 32<<10)
		for {
			n, err := src.Read(buf)
			if c.cut.Load() {
				return // the sockets stay open
			}
			if err != nil {
				_ = dst.Close()
				return
			}
			if _, err := dst.Write(buf[:n]); err != nil {
				_ = src.Close()
				return
			}
		}
	}
	go func() {
		for {
			a, err := l.Accept()
			if err != nil {
				return
			}
			b, err := net.Dial("tcp", to)
			if err != nil {
				_ = a.Close()
				continue
			}
			t.Cleanup(func() { _ = a.Close(); _ = b.Close() })
			go pass(a, b)
			go pass(b, a)
		}
	}()
	return c
}

// One replica stops in the middle of recording a message as sent: its process is frozen, or its connection is cut and
// nobody is told. The other replica takes over and goes on sending, also after the sweep of the message left behind.
// The message is not sent again.
//
// "After the statement" is the case that stopped the queue when the record was a transaction: the row stayed locked, and
// the sweep waited for it. "Before the statement" never did, since nothing is locked yet. It is here for the rest: the
// message left in "sending" ends as failed and is not sent again, and queue.oldest_age shows it until then.
//
// The times are the production ones divided by 20 (all of them:
// OPENOUTBOX_TEST_REPLICA_SCALE=1).
func TestReplicaStopsWhileRecordingSent(t *testing.T) {
	scale := testScale(t)
	for _, how := range []string{"frozen", "cut"} {
		for _, when := range []string{"before", "after"} {
			t.Run(how+" "+when+" the statement", func(t *testing.T) {
				t.Parallel()
				e := newEnv(t, limiter.Config{})
				for range 5 {
					e.enqueue(t, "acme", 2, "waiting")
				}
				u, err := url.Parse(e.st.Pool().Config().ConnString())
				if err != nil {
					t.Fatal(err)
				}
				line := newCable(t, u.Host)
				u.Host = line.Addr().String()

				// The first replica leads, and stops while it records its first message.
				p := exec.Command(os.Args[0], "-test.run=^TestReplicaProcess$", "-test.timeout=20m")
				p.Env = append(os.Environ(), replicaEnv+"="+u.String(), replicaEnv+"_WHEN="+when)
				p.Stderr = os.Stderr
				in, err := p.StdinPipe()
				if err != nil {
					t.Fatal(err)
				}
				out, err := p.StdoutPipe()
				if err != nil {
					t.Fatal(err)
				}
				if err := p.Start(); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = p.Process.Kill(); _ = p.Wait() })
				if l, err := bufio.NewReader(out).ReadString('\n'); l != "stopped\n" {
					t.Fatalf("replica: %q, %v", l, err)
				}
				if how == "frozen" {
					err = p.Process.Signal(syscall.SIGSTOP)
				} else {
					line.cut.Store(true)
					_, err = io.WriteString(in, "\n") // it goes on, and gets no answer any more
				}
				if err != nil {
					t.Fatal(err)
				}
				stopped := time.Now()

				// The other one. New mail keeps coming until well after the message left behind was swept.
				cfg := stopTimes(scale, "healthy")
				gauges := newGauges(t)
				cfg.Metrics = gauges.Metrics
				e.d = New(cfg, e.st, e.lim, e.d.picker, e.fake, e.d.log)
				e.run(t)
				total, longest, oldest := 4, time.Duration(0), 0.0
				for time.Since(stopped) < cfg.StuckAfter+2*cfg.SweepEvery {
					e.enqueue(t, "acme", 2, "later")
					total++
					queued := time.Now()
					eventually(t, cfg.LeaseTTL+3*cfg.DBTimeout+5*time.Second, fmt.Sprintf("%d messages sent, %s after the stop", total, time.Since(stopped)),
						func() bool { return len(e.fake.subjects()) >= total })
					longest = max(longest, time.Since(queued))
					e.d.report(context.Background())
					oldest = max(oldest, gauges.read(t)["queue.oldest_age transactional"])
					time.Sleep(cfg.StuckAfter / 100)
				}
				if got := len(e.fake.subjects()); got != total {
					t.Errorf("%d messages sent, want %d: one was sent again", got, total)
				}
				var sending, unknown int
				if err := e.st.Pool().QueryRow(context.Background(), `SELECT count(*) FILTER (WHERE status = 'sending'), count(*) FILTER (WHERE status = 'failed')
					FROM messages`).Scan(&sending, &unknown); err != nil {
					t.Fatal(err)
				}
				if left := map[string]int{"before": 1, "after": 0}[when]; sending != 0 || unknown != left {
					t.Errorf("%d messages in sending and %d of unknown outcome, want 0 and %d", sending, unknown, left)
				} else if left == 1 && oldest < cfg.StuckAfter.Seconds()/2 {
					t.Errorf("queue.oldest_age rose to %.1f s only, the message was left behind for %s", oldest, cfg.StuckAfter)
				}
				t.Logf("the queue stood still for at most %s, %d messages sent, queue.oldest_age at most %.1f s", longest.Round(time.Millisecond), total, oldest)
			})
		}
	}
}
