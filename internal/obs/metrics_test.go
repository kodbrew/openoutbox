package obs

import (
	"context"
	"slices"
	"testing"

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
	m.QueueDepth(ctx, 1, 3)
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
	if got := metricNames(t, ""); !slices.Equal(got, []string{"openoutbox.messages", "openoutbox.queue.depth"}) {
		t.Fatalf("default names = %v", got)
	}
	// An existing deployment keeps its series (kbmail_messages_total in Prometheus).
	if got := metricNames(t, "kbmail"); !slices.Equal(got, []string{"kbmail.messages", "kbmail.queue.depth"}) {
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
