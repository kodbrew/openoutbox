package obs

import (
	"context"
	"slices"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func metricNames(t *testing.T, prefix string) []string {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })
	m := NewMetrics(mp, prefix)
	ctx := context.Background()
	m.Message(ctx, "shop", 2, "queued")
	m.QueueDepth(map[int]int{1: 3})
	m.QueueOldestAge(map[int]time.Duration{1: time.Second})
	m.State("normal")
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, sm := range rm.ScopeMetrics {
		for _, md := range sm.Metrics {
			names = append(names, md.Name)
		}
	}
	slices.Sort(names)
	return names
}

func TestMetricsPrefix(t *testing.T) {
	if got := metricNames(t, ""); !slices.Equal(got, []string{"openoutbox.messages", "openoutbox.queue.depth", "openoutbox.queue.oldest_age", "openoutbox.sender.state"}) {
		t.Fatalf("default names = %v", got)
	}
	// An existing deployment keeps its series (kbmail_messages_total in Prometheus).
	if got := metricNames(t, "kbmail"); !slices.Equal(got, []string{"kbmail.messages", "kbmail.queue.depth", "kbmail.queue.oldest_age", "kbmail.sender.state"}) {
		t.Fatalf("kbmail names = %v", got)
	}
	for _, bad := range []string{"1x", "a.b", "a-b", "a b", "ä"} {
		if _, err := MetricsPrefix(bad); err == nil {
			t.Errorf("MetricsPrefix(%q) accepted", bad)
		}
	}
	if p, err := MetricsPrefix("my_mail2"); err != nil || p != "my_mail2" {
		t.Fatalf("MetricsPrefix = %q, %v", p, err)
	}
}

// The daily use is reported only while a leader refreshes it: no value before the first one, none after NoDailyUse.
func TestDailyUse(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })
	m := NewMetrics(mp, "")
	collect := func() map[string]float64 {
		t.Helper()
		var rm metricdata.ResourceMetrics
		if err := reader.Collect(context.Background(), &rm); err != nil {
			t.Fatal(err)
		}
		out := map[string]float64{}
		for _, sm := range rm.ScopeMetrics {
			for _, md := range sm.Metrics {
				if g, ok := md.Data.(metricdata.Gauge[float64]); ok && len(g.DataPoints) == 1 {
					out[md.Name] = g.DataPoints[0].Value
				}
			}
		}
		return out
	}
	if got := collect(); len(got) != 0 {
		t.Fatalf("before the first value: %v", got)
	}
	m.DailyUse(800, 1000)
	if got := collect(); got["openoutbox.sender.daily_usage"] != 0.8 || got["openoutbox.sender.daily_used"] != 800 || got["openoutbox.sender.daily_limit"] != 1000 {
		t.Fatalf("values = %v", got)
	}
	m.NoDailyUse()
	if got := collect(); len(got) != 0 {
		t.Fatalf("not the leader any more: %v", got)
	}
	Metrics{}.DailyUse(1, 2) // the zero value is a no-op
	Metrics{}.NoDailyUse()
}
