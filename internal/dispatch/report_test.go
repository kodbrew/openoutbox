package dispatch

import (
	"context"
	"fmt"
	"maps"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/kodbrew/openoutbox/internal/limiter"
	"github.com/kodbrew/openoutbox/internal/obs"
)

// gauges collects what a replica would export.
type gauges struct {
	obs.Metrics
	reader *sdkmetric.ManualReader
}

func newGauges(t *testing.T) gauges {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })
	return gauges{obs.NewMetrics(mp, "m"), reader}
}

// read returns the exported gauges as "name attribute-value"; the sender's states that are 0 are left out.
func (g gauges) read(t *testing.T) map[string]float64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := g.reader.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	out := map[string]float64{}
	for _, sm := range rm.ScopeMetrics {
		for _, md := range sm.Metrics {
			data, ok := md.Data.(metricdata.Gauge[float64])
			if !ok {
				continue
			}
			for _, p := range data.DataPoints {
				name := md.Name[len("m."):]
				for _, a := range p.Attributes.ToSlice() {
					name += " " + a.Value.AsString()
				}
				if md.Name != "m.sender.state" || p.Value != 0 {
					out[name] = p.Value
				}
			}
		}
	}
	return out
}

func (g gauges) want(t *testing.T, when string, want map[string]float64) {
	t.Helper()
	got := g.read(t)
	same := maps.EqualFunc(got, want, func(a, b float64) bool { return a >= b && a < b+30 })
	if !same || len(got) != len(want) {
		t.Errorf("%s: %v, want %v", when, got, want)
	}
}

func TestQueueGauges(t *testing.T) {
	e := newEnv(t, limiter.Config{})
	other, _ := withControl(t, e, bigShares)
	g := newGauges(t)
	e.d.cfg.Metrics = g.Metrics
	ctx := context.Background()
	values := func(state string, oldest1, oldest2, oldest3, depth1, depth2, depth3 float64) map[string]float64 {
		return map[string]float64{"sender.state " + state: 1,
			"queue.oldest_age critical": oldest1, "queue.oldest_age transactional": oldest2, "queue.oldest_age bulk": oldest3,
			"queue.depth critical": depth1, "queue.depth transactional": depth2, "queue.depth bulk": depth3}
	}
	// This replica never leads and never makes a step.
	e.d.report(ctx)
	g.want(t, "empty queue", values("normal", 0, 0, 0, 0, 0, 0))

	// A retry that is planned for later does not count; from its time on it does.
	e.enqueue(t, "acme", 2, "retry")
	e.exec(t, `UPDATE messages SET attempts = 3, created_at = now() - interval '3 hours', next_attempt_at = now() + interval '1 hour'`)
	e.d.report(ctx)
	g.want(t, "planned retry", values("normal", 0, 0, 0, 0, 1, 0))
	e.exec(t, `UPDATE messages SET next_attempt_at = now() - interval '100 seconds'`)
	e.d.report(ctx)
	g.want(t, "due retry", values("normal", 0, 100, 0, 0, 1, 0))

	// Behind a message that waits for its retry, one that was never tried; of another application, an older one.
	e.exec(t, `UPDATE messages SET next_attempt_at = now() + interval '1 hour'`)
	e.enqueue(t, "acme", 2, "new")
	e.enqueue(t, "globex", 2, "older")
	e.exec(t, `UPDATE messages SET created_at = now() - interval '200 seconds', next_attempt_at = now() - interval '200 seconds' WHERE subject = 'new'`)
	e.exec(t, `UPDATE messages SET created_at = now() - interval '300 seconds', next_attempt_at = now() - interval '300 seconds' WHERE subject = 'older'`)
	e.d.report(ctx)
	g.want(t, "waiting mail", values("normal", 0, 300, 0, 0, 3, 0))

	// Two retries of one application are due, the newer message for longer.
	e.exec(t, `UPDATE messages SET next_attempt_at = now() - interval '10 seconds' WHERE subject = 'retry'`)
	e.exec(t, `UPDATE messages SET attempts = 1, next_attempt_at = now() - interval '400 seconds' WHERE subject = 'new'`)
	e.d.report(ctx)
	g.want(t, "due in another order", values("normal", 0, 400, 0, 0, 3, 0))

	// A message stuck in "sending" counts, also while someone holds its row and the whole queue is stopped.
	e.enqueue(t, "sso", 1, "stuck")
	e.exec(t, `UPDATE messages SET status = 'sending', attempts = 1, next_attempt_at = now() - interval '900 seconds' WHERE subject = 'stuck'`)
	release := e.hold(t, `UPDATE messages SET last_error = 'x'`)
	if _, err := other.Pause(ctx, time.Now(), "operator", "test"); err != nil {
		t.Fatal(err)
	}
	e.d.report(ctx)
	g.want(t, "stuck and paused by hand", values("manual", 900, 400, 0, 0, 3, 0))
	release()

	// The table cannot be read in time, then the database is gone: no series rather than an old value.
	release = e.hold(t, `LOCK TABLE messages IN ACCESS EXCLUSIVE MODE`)
	start := time.Now()
	e.d.report(ctx)
	if d := time.Since(start); d > 25*time.Second {
		t.Errorf("the report took %s", d)
	}
	g.want(t, "unreadable queue", map[string]float64{"sender.state manual": 1})
	release()
	e.d.report(ctx)
	if n := len(g.read(t)); n != 7 {
		t.Errorf("%d values after the table came back, want 7", n)
	}
	e.st.Pool().Close()
	e.d.report(ctx)
	g.want(t, "no database", map[string]float64{})
}

// The leader used up the queue's part of the daily limit: only it knows, and says so.
func TestStateGaugeOfTheLeader(t *testing.T) {
	e := newEnv(t, limiter.Config{})
	withControl(t, e, bigShares)
	g := newGauges(t)
	e.d.cfg.Metrics = g.Metrics
	e.lim.OnQuotaExceeded(time.Now(), time.Now().Add(time.Hour))
	for leads, want := range map[bool]string{false: "normal", true: "paused_quota"} {
		e.d.leader.Store(leads)
		e.d.report(context.Background())
		if got := g.read(t); got["sender.state "+want] != 1 {
			t.Error(fmt.Sprintf("leader %v:", leads), got)
		}
	}
}
