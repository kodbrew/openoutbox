package obs

import (
	"context"
	"fmt"
	"regexp"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// Metrics are the service's own instruments. The zero value is a no-op (tests, metrics off). Attributes are low-
// cardinality constants only: application slug, priority class, status, state.
type Metrics struct{ in *instruments }

type instruments struct {
	messages   metric.Float64Counter
	throttles  metric.Float64Counter
	queueDepth metric.Float64Gauge
	state      metric.Float64Gauge
	smtp       metric.Float64Counter

	feedback      metric.Float64Counter
	bounceRate    metric.Float64Gauge
	complaintRate metric.Float64Gauge
	repPaused     metric.Float64Gauge

	daily atomic.Pointer[dailyUse] // the last DailyUse; nil: nothing to report
}

type dailyUse struct {
	used, limit float64
	at          time.Time
}

// dailyUseTTL: a value the leader stopped refreshing (it does every 15 s) is no longer reported.
const dailyUseTTL = 2 * time.Minute

// DefaultMetricsPrefix is the first part of the service's own metric names (openoutbox.messages, exported to
// Prometheus as openoutbox_messages_total). OPENOUTBOX_METRICS_PREFIX changes it, e.g. to keep the series of an
// existing deployment ("kbmail").
const DefaultMetricsPrefix = "openoutbox"

var metricsPrefixRE = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,62}$`)

// MetricsPrefix checks a configured prefix; empty means DefaultMetricsPrefix.
func MetricsPrefix(p string) (string, error) {
	if p == "" {
		return DefaultMetricsPrefix, nil
	}
	if !metricsPrefixRE.MatchString(p) {
		return "", fmt.Errorf("metrics prefix %q: a letter, then letters, digits or _ (at most 63)", p)
	}
	return p, nil
}

// NewMetrics creates the instruments on mp (Telemetry.MeterProvider), named <prefix>.<name> (see MetricsPrefix; an
// invalid prefix falls back to the default). A nil provider gives the no-op zero value.
func NewMetrics(mp metric.MeterProvider, prefix string) Metrics {
	if mp == nil {
		return Metrics{}
	}
	if p, err := MetricsPrefix(prefix); err == nil {
		prefix = p
	} else {
		prefix = DefaultMetricsPrefix
	}
	m := mp.Meter(scope)
	counter := func(name string) metric.Float64Counter { c, _ := m.Float64Counter(prefix + "." + name); return c }
	gauge := func(name string) metric.Float64Gauge { g, _ := m.Float64Gauge(prefix + "." + name); return g }
	in := &instruments{
		messages:   counter("messages"),
		throttles:  counter("sender.throttles"),
		queueDepth: gauge("queue.depth"),
		state:      gauge("sender.state"),
		smtp:       counter("smtp.submissions"),

		feedback:      counter("feedback.events"),
		bounceRate:    gauge("app.bounce_rate"),
		complaintRate: gauge("app.complaint_rate"),
		repPaused:     gauge("app.reputation_paused"),
	}
	// Observable, so that a replica that is not (or no longer) the leader reports no series rather than its last value.
	usage, _ := m.Float64ObservableGauge(prefix + ".sender.daily_usage")
	used, _ := m.Float64ObservableGauge(prefix + ".sender.daily_used")
	limit, _ := m.Float64ObservableGauge(prefix + ".sender.daily_limit")
	_, _ = m.RegisterCallback(func(_ context.Context, o metric.Observer) error {
		if d := in.daily.Load(); d != nil && time.Since(d.at) < dailyUseTTL {
			o.ObserveFloat64(usage, d.used/d.limit)
			o.ObserveFloat64(used, d.used)
			o.ObserveFloat64(limit, d.limit)
		}
		return nil
	}, usage, used, limit)
	return Metrics{in: in}
}

// DailyUse sets the recipients sent in the rolling 24 hours (queue and relay) and the daily limit they count against.
func (m Metrics) DailyUse(used int, limit float64) {
	if m.in == nil || limit <= 0 {
		return
	}
	m.in.daily.Store(&dailyUse{used: float64(used), limit: limit, at: time.Now()})
}

// NoDailyUse stops reporting the daily use: this replica is not the leader, or the limit is not known.
func (m Metrics) NoDailyUse() {
	if m.in != nil {
		m.in.daily.Store(nil)
	}
}

func priorityName(p int) string {
	switch p {
	case 1:
		return "critical"
	case 2:
		return "transactional"
	case 3:
		return "bulk"
	}
	return "unknown"
}

// Message counts a message reaching status (queued, sent, rejected, failed, suppressed, test …).
func (m Metrics) Message(ctx context.Context, app string, priority int, status string) {
	if m.in == nil {
		return
	}
	m.in.messages.Add(ctx, 1, metric.WithAttributes(attribute.String("app", app),
		attribute.String("priority", priorityName(priority)), attribute.String("status", status)))
}

// Throttle counts an SES rate or quota answer (kind: throttled, quota, account).
func (m Metrics) Throttle(ctx context.Context, kind string) {
	if m.in == nil {
		return
	}
	m.in.throttles.Add(ctx, 1, metric.WithAttributes(attribute.String("kind", kind)))
}

// QueueDepth records the queued (due or not) messages of one class.
func (m Metrics) QueueDepth(ctx context.Context, priority, n int) {
	if m.in == nil {
		return
	}
	m.in.queueDepth.Record(ctx, float64(n), metric.WithAttributes(attribute.String("priority", priorityName(priority))))
}

// State records 1 for the sender's current state and 0 for the others.
func (m Metrics) State(ctx context.Context, current string) {
	if m.in == nil {
		return
	}
	for _, s := range []string{"normal", "paused", "warmup", "paused_quota", "manual"} {
		v := 0.0
		if s == current {
			v = 1
		}
		m.in.state.Record(ctx, v, metric.WithAttributes(attribute.String("state", s)))
	}
}

// SMTP counts an SMTP submission result (accepted or the refusal reason class).
func (m Metrics) SMTP(ctx context.Context, result string) {
	if m.in == nil {
		return
	}
	m.in.smtp.Add(ctx, 1, metric.WithAttributes(attribute.String("result", result)))
}

// Feedback counts an SES event applied (type: Delivery, Bounce, Complaint, ...).
func (m Metrics) Feedback(ctx context.Context, typ, app string) {
	if m.in == nil {
		return
	}
	m.in.feedback.Add(ctx, 1, metric.WithAttributes(attribute.String("type", typ), attribute.String("app", app)))
}

// Reputation records an application's 24-hour bounce and complaint rates and whether it is stopped.
func (m Metrics) Reputation(ctx context.Context, app string, bounce, complaint float64, paused bool) {
	if m.in == nil {
		return
	}
	a := metric.WithAttributes(attribute.String("app", app))
	m.in.bounceRate.Record(ctx, bounce, a)
	m.in.complaintRate.Record(ctx, complaint, a)
	v := 0.0
	if paused {
		v = 1
	}
	m.in.repPaused.Record(ctx, v, a)
}
