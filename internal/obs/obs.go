// Package obs is the service's observability: one-line JSON logs on stdout (log/slog), OpenTelemetry spans and metrics
// exported over OTLP/HTTP, and scrubbing of e-mail addresses, IP addresses, tokens and secrets in every log value and
// exported span attribute.
//
// Configuration is the standard OpenTelemetry environment only. Nothing is exported unless an OTLP endpoint is set
// (OTEL_EXPORTER_OTLP_ENDPOINT, or OTEL_EXPORTER_OTLP_TRACES_ENDPOINT / OTEL_EXPORTER_OTLP_METRICS_ENDPOINT);
// OTEL_TRACES_EXPORTER=none, OTEL_METRICS_EXPORTER=none and OTEL_SDK_DISABLED=true turn a signal off. The resource
// honours OTEL_SERVICE_NAME and OTEL_RESOURCE_ATTRIBUTES. LOG_LEVEL sets the log level (default info).
//
// Without Init every helper still works: logs go nowhere, spans are not recorded, metrics are no-ops and Run simply
// calls its function.
package obs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/metric"
	metricnoop "go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/propagation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"
)

// App is the service namespace (service.namespace) and the default service.name.
const App = "openoutbox"

// JobSend is the job name of one SES hand-off. It runs in link mode (a root span linked to the API request that
// queued the message; sends can be minutes later) and its "ok" job.finished line is debug: message.sent already logs.
const JobSend = "send"

// scope is the instrumentation scope of the service's own spans and metrics.
const scope = "github.com/kodbrew/openoutbox/internal/obs"

// linkJobs run in link mode; quietJobs write their successful job.finished line at debug.
var (
	linkJobs  = map[string]bool{JobSend: true}
	quietJobs = map[string]bool{JobSend: true}
)

// rt is what the package-level helpers (Middleware, Transport, DBTracer, Run, Go) use: the logger, tracer and
// automatic instruments installed by Init (or by a test).
type rt struct {
	log      *slog.Logger
	tracer   trace.Tracer
	flush    func(context.Context) error
	httpDur  metric.Float64Histogram
	jobDur   metric.Float64Histogram
	dbCalls  metric.Int64Counter
	outCalls metric.Int64Counter
	ready    bool // false: the fallback (Init not called)
}

var current atomic.Pointer[rt]

// fallback: nothing logged, spans not recorded, metrics no-ops.
var fallback = func() *rt {
	r := newRT(slog.New(slog.DiscardHandler), tracenoop.NewTracerProvider(), metricnoop.NewMeterProvider(), nil)
	r.ready = false
	return r
}()

func cur() *rt {
	if r := current.Load(); r != nil {
		return r
	}
	return fallback
}

// durationBuckets are the OpenTelemetry semantic-convention boundaries for request durations (seconds).
var durationBuckets = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}

func newRT(log *slog.Logger, tp trace.TracerProvider, mp metric.MeterProvider, flush func(context.Context) error) *rt {
	m := mp.Meter(scope)
	r := &rt{log: log, tracer: tp.Tracer(scope), flush: flush, ready: true}
	// Instrument creation only fails on an invalid name; the names below are constants.
	r.httpDur, _ = m.Float64Histogram("http.server.request.duration", metric.WithUnit("s"),
		metric.WithDescription("Duration of HTTP server requests"), metric.WithExplicitBucketBoundaries(durationBuckets...))
	r.jobDur, _ = m.Float64Histogram("kb.job.duration", metric.WithUnit("s"),
		metric.WithDescription("Duration of background jobs"), metric.WithExplicitBucketBoundaries(durationBuckets...))
	r.dbCalls, _ = m.Int64Counter("kb.db.calls", metric.WithUnit("{call}"),
		metric.WithDescription("SQL statements run inside requests and jobs"))
	r.outCalls, _ = m.Int64Counter("kb.outgoing.calls", metric.WithUnit("{call}"),
		metric.WithDescription("Outgoing calls made inside requests and jobs"))
	return r
}

// install makes r the package's runtime and returns a function restoring the previous one (tests).
func install(r *rt) (restore func()) {
	prev := current.Swap(r)
	return func() { current.Store(prev) }
}

// Telemetry is the process's telemetry pipeline (Init).
type Telemetry struct {
	log *slog.Logger
	tp  *sdktrace.TracerProvider
	mp  *sdkmetric.MeterProvider // nil: metrics not exported

	tracesExported bool
}

// Exporting reports whether spans and metrics are exported (an OTLP endpoint is configured and the signal is on).
func (t *Telemetry) Exporting() (traces, metrics bool) { return t.tracesExported, t.mp != nil }

// Logger is the process logger (also slog.Default after Init).
func (t *Telemetry) Logger() *slog.Logger { return t.log }

// MeterProvider is the provider for the service's own instruments (NewMetrics); a no-op one when metrics are not exported.
func (t *Telemetry) MeterProvider() metric.MeterProvider {
	if t.mp == nil {
		return metricnoop.NewMeterProvider()
	}
	return t.mp
}

// ForceFlush exports the buffered spans and metrics.
func (t *Telemetry) ForceFlush(ctx context.Context) error {
	var merr error
	if t.mp != nil {
		merr = t.mp.ForceFlush(ctx)
	}
	return errors.Join(t.tp.ForceFlush(ctx), merr)
}

// Shutdown flushes and stops the exporters.
func (t *Telemetry) Shutdown(ctx context.Context) error {
	var merr error
	if t.mp != nil {
		merr = t.mp.Shutdown(ctx)
	}
	return errors.Join(t.tp.Shutdown(ctx), merr)
}

// Init builds the logger, the tracer provider and (when exported) the meter provider from the environment, sets them
// as the OpenTelemetry and slog globals and installs them for the package helpers. version is the build version
// ("dev" is treated as unknown: no service_version field and no service.version attribute).
func Init(ctx context.Context, version string) (*Telemetry, error) {
	return initWith(ctx, version, os.LookupEnv, os.Stdout)
}

func initWith(ctx context.Context, version string, lookup func(string) (string, bool), w interface {
	Write([]byte) (int, error)
}) (*Telemetry, error) {
	if version == "dev" {
		version = ""
	}
	env := func(k string) string { v, _ := lookup(k); return strings.TrimSpace(v) }
	log := newLogger(w, ParseLevel(env("LOG_LEVEL")), version)

	res, err := newResource(ctx, version)
	if err != nil {
		return nil, err
	}
	reporter := &exportReporter{log: log}

	disabled := strings.EqualFold(env("OTEL_SDK_DISABLED"), "true")
	endpoint := env("OTEL_EXPORTER_OTLP_ENDPOINT")
	tracesOn := !disabled && !strings.EqualFold(env("OTEL_TRACES_EXPORTER"), "none") &&
		(endpoint != "" || env("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT") != "")
	metricsOn := !disabled && !strings.EqualFold(env("OTEL_METRICS_EXPORTER"), "none") &&
		(endpoint != "" || env("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT") != "")

	exportClient := func(signal string) *http.Client {
		c, err := exportHTTPClient(signal, lookup)
		if err != nil {
			log.LogAttrs(ctx, slog.LevelWarn, "telemetry exporter setting ignored", Err(err), slog.String("event", "telemetry.diag"))
		}
		return c
	}
	tpOpts := []sdktrace.TracerProviderOption{sdktrace.WithResource(res)}
	if env("OTEL_TRACES_SAMPLER") == "" {
		// Every span is recorded (trace ids on every request line); the SDK reads OTEL_TRACES_SAMPLER when it is set.
		tpOpts = append(tpOpts, sdktrace.WithSampler(sdktrace.AlwaysSample()))
	}
	if tracesOn {
		// Endpoint, headers, protocol and compression: the exporter reads OTEL_EXPORTER_OTLP_*. Timeout and certificates:
		// exportHTTPClient (the exporter ignores them once it is given a client).
		exp, err := otlptracehttp.New(ctx, otlptracehttp.WithHTTPClient(exportClient("TRACES")))
		if err != nil {
			return nil, fmt.Errorf("obs: OTLP trace exporter: %w", err)
		}
		tpOpts = append(tpOpts, sdktrace.WithBatcher(&spanExporter{next: exp, report: reporter}))
	}
	tp := sdktrace.NewTracerProvider(tpOpts...)

	t := &Telemetry{log: log, tp: tp, tracesExported: tracesOn}
	var mp metric.MeterProvider = metricnoop.NewMeterProvider()
	if metricsOn {
		exp, err := otlpmetrichttp.New(ctx, otlpmetrichttp.WithHTTPClient(exportClient("METRICS")))
		if err != nil {
			_ = tp.Shutdown(ctx)
			return nil, fmt.Errorf("obs: OTLP metric exporter: %w", err)
		}
		// The export interval is OTEL_METRIC_EXPORT_INTERVAL (default 60 s); cumulative temporality (the default).
		t.mp = sdkmetric.NewMeterProvider(sdkmetric.WithResource(res),
			sdkmetric.WithReader(sdkmetric.NewPeriodicReader(&metricExporter{Exporter: exp, report: reporter})))
		mp = t.mp
	}

	diag := &diagReporter{log: log}
	otel.SetTracerProvider(tp)
	otel.SetMeterProvider(mp)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{}))
	otel.SetErrorHandler(diag)
	otel.SetLogger(diag.logr())
	slog.SetDefault(log)
	slog.SetLogLoggerLevel(slog.LevelWarn) // the standard log package writes through the JSON logger at warn

	install(newRT(log, tp, mp, t.ForceFlush))
	return t, nil
}

// newResource: service.name / service.namespace openoutbox and service.version (when known), then OTEL_SERVICE_NAME and
// OTEL_RESOURCE_ATTRIBUTES (the environment wins).
func newResource(ctx context.Context, version string) (*resource.Resource, error) {
	attrs := []attribute.KeyValue{
		attribute.String("service.name", App),
		attribute.String("service.namespace", App),
	}
	if version != "" {
		attrs = append(attrs, attribute.String("service.version", version))
	}
	res, err := resource.New(ctx, resource.WithTelemetrySDK(), resource.WithAttributes(attrs...), resource.WithFromEnv())
	if err != nil && res == nil {
		return nil, fmt.Errorf("obs: resource: %w", err)
	}
	return res, nil
}

// exportReporter writes one telemetry.export_failed warning per minute at most (traces and metrics together).
type exportReporter struct {
	log  *slog.Logger
	last atomic.Int64 // unix nanos of the last line
	now  func() time.Time
}

func (r *exportReporter) report(err error) {
	if err == nil {
		return
	}
	now := time.Now
	if r.now != nil {
		now = r.now
	}
	n := now().UnixNano()
	last := r.last.Load()
	if last != 0 && n-last < int64(time.Minute) {
		return
	}
	if !r.last.CompareAndSwap(last, n) {
		return
	}
	r.log.LogAttrs(context.Background(), slog.LevelWarn, "telemetry export failed",
		Err(err), slog.String("event", "telemetry.export_failed"))
}
