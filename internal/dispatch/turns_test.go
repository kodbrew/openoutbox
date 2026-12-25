package dispatch

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kodbrew/openoutbox/internal/limiter"
	"github.com/kodbrew/openoutbox/internal/sched"
	"github.com/kodbrew/openoutbox/internal/sendctl"
	"github.com/kodbrew/openoutbox/internal/ses"
)

// recipients gives the queued message with this subject n recipients.
func (e *env) recipients(t *testing.T, subject string, n int) {
	t.Helper()
	to := make([]string, n)
	for i := range to {
		to[i] = strings.Repeat("r", i+1) + "@example.com"
	}
	if _, err := e.st.Pool().Exec(context.Background(), `UPDATE messages SET recipients = $1, recipient_count = $2 WHERE subject = $3`,
		to, n, subject); err != nil {
		t.Fatal(err)
	}
}

type sizedSend struct {
	at time.Time
	n  int
}

type sizedSES struct {
	mu   sync.Mutex
	sent []sizedSend
}

func (f *sizedSES) add(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, sizedSend{time.Now(), n})
}

func (f *sizedSES) Send(_ context.Context, m ses.Raw) (string, error) {
	f.add(len(m.To))
	return "x", nil
}

// worst is the most recipients in any one second when it is more than rate, a message alone in its second aside. The
// database gives the turns; the call follows a little later, so a second is counted a little shorter.
func (f *sizedSES) worst(rate int) (w int) {
	const jitter = 100 * time.Millisecond
	for i, a := range f.sent {
		sum := 0
		for _, b := range f.sent[i:] {
			if b.at.Sub(a.at) < time.Second-jitter {
				sum += b.n
			}
		}
		if sum > rate && sum != a.n {
			w = max(w, sum)
		}
	}
	return w
}

// turns runs the queue on two replicas (one leads) and gives back a third view of the shared state, for the relay.
func (e *env) turns(t *testing.T, ctx context.Context, wg *sync.WaitGroup, fake ses.Sender) *sendctl.Shared {
	t.Helper()
	log := slog.New(slog.NewJSONHandler(io.Discard, nil))
	mk := func() *sendctl.Shared {
		return &sendctl.Shared{Store: e.st, Limits: testLimits, Log: log,
			Settings: sendctl.Settings{MaxRate: 14, AccountDaily: 50000, Relay: true, RelayRate: 2, RelayDaily: 5000}}
	}
	for _, holder := range []string{"one", "two"} {
		d := New(Config{Holder: holder, Control: mk(), Poll: 5 * time.Millisecond}, e.st, limiter.New(limiter.Config{MaxRate: 14}, time.Now()),
			sched.New(sched.Config{Starve: time.Hour}), fake, log)
		wg.Go(func() { _ = d.Run(ctx) })
	}
	return mk()
}

// A busy queue of single-recipient mail: a relay message to several recipients still gets its turn.
func TestRelayGetsItsTurnNextToABusyQueue(t *testing.T) {
	e := newEnv(t, limiter.Config{})
	for range 500 {
		e.enqueue(t, "acme", 2, "m")
	}
	fake := &sizedSES{}
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	relay := e.turns(t, ctx, &wg, fake)
	time.Sleep(1500 * time.Millisecond) // the queue is at full speed, the relay's bucket is full
	for i := range 3 {
		start := time.Now()
		ok, err := relay.TakeRelay(ctx, 5, 5*time.Second)
		if err != nil || !ok {
			t.Errorf("message %d: relay mail to 5 recipients refused after %s (%v)", i, time.Since(start).Round(time.Millisecond), err)
		} else {
			fake.add(5)
			t.Logf("relay message %d waited %s", i, time.Since(start).Round(time.Millisecond))
		}
		time.Sleep(2600 * time.Millisecond) // 5 recipients at the relay's 2/s
	}
	cancel()
	wg.Wait()
	if w := fake.worst(14); w > 0 {
		t.Errorf("%d recipients in one second, 14 allowed", w)
	}
	if n := len(fake.sent); n < 80 {
		t.Errorf("%d messages sent: the queue lost its share", n)
	}
}

// The oldest queued message goes to more recipients than one second allows, and the relay keeps sending: the message
// goes out after a bounded wait, alone, and the ones behind it follow.
func TestLargeMessageGetsItsTurnNextToTheRelay(t *testing.T) {
	e := newEnv(t, limiter.Config{})
	e.enqueue(t, "acme", 2, "large")
	e.recipients(t, "large", 20)
	for range 100 {
		e.enqueue(t, "acme", 2, "m")
	}
	fake := &sizedSES{}
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	relay := e.turns(t, ctx, &wg, fake)
	wg.Go(func() {
		for ctx.Err() == nil {
			if ok, _ := relay.TakeRelay(ctx, 1, 5*time.Second); ok {
				fake.add(1)
			}
			time.Sleep(10 * time.Millisecond)
		}
	})
	time.Sleep(8 * time.Second)
	cancel()
	wg.Wait()
	large, singles := time.Time{}, 0
	for _, s := range fake.sent {
		if s.n == 20 {
			large = s.at
		} else {
			singles++
		}
	}
	if large.IsZero() {
		t.Fatalf("the message to 20 recipients was not sent in 8 s (%d relay singles were)", singles)
	}
	if singles < 50 {
		t.Errorf("%d singles: the messages behind the large one must follow", singles)
	}
	if w := fake.worst(14); w > 0 {
		t.Errorf("%d recipients in one second, 14 allowed", w)
	}
}
