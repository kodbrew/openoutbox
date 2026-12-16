package obs

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptrace"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/go-logr/logr"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

// ── exporters ─────────────────────────────────────────────────────────────────────────────────────

// spanExporter scrubs every span before it leaves the process and reports a failed export as one rate-limited
// telemetry.export_failed line. It returns nil after a failure so the SDK's error handler does not log it again.
type spanExporter struct {
	next   sdktrace.SpanExporter
	report *exportReporter
}

func (e *spanExporter) ExportSpans(ctx context.Context, spans []sdktrace.ReadOnlySpan) error {
	out := make([]sdktrace.ReadOnlySpan, len(spans))
	for i, s := range spans {
		out[i] = scrubSpan(s)
	}
	if err := e.next.ExportSpans(ctx, out); err != nil {
		e.report.report(err)
	}
	return nil
}

func (e *spanExporter) Shutdown(ctx context.Context) error { return e.next.Shutdown(ctx) }

// metricExporter reports a failed metric export like spanExporter.
type metricExporter struct {
	sdkmetric.Exporter
	report *exportReporter
}

func (e *metricExporter) Export(ctx context.Context, rm *metricdata.ResourceMetrics) error {
	if err := e.Exporter.Export(ctx, rm); err != nil {
		e.report.report(err)
	}
	return nil
}

// scrubbedSpan is a span with scrubbed attributes, events, links and status description.
type scrubbedSpan struct {
	sdktrace.ReadOnlySpan
	attrs  []attribute.KeyValue
	events []sdktrace.Event
	links  []sdktrace.Link
	status sdktrace.Status
}

func (s scrubbedSpan) Attributes() []attribute.KeyValue { return s.attrs }
func (s scrubbedSpan) Events() []sdktrace.Event         { return s.events }
func (s scrubbedSpan) Links() []sdktrace.Link           { return s.links }
func (s scrubbedSpan) Status() sdktrace.Status          { return s.status }

func scrubSpan(s sdktrace.ReadOnlySpan) sdktrace.ReadOnlySpan {
	out := scrubbedSpan{ReadOnlySpan: s, attrs: scrubAttrs(s.Attributes()), status: s.Status()}
	out.status.Description = scrubString(out.status.Description)
	if ev := s.Events(); len(ev) > 0 {
		out.events = make([]sdktrace.Event, len(ev))
		for i, e := range ev {
			e.Attributes = scrubAttrs(e.Attributes)
			e.Name = scrubString(e.Name)
			out.events[i] = e
		}
	}
	if ls := s.Links(); len(ls) > 0 {
		out.links = make([]sdktrace.Link, len(ls))
		for i, l := range ls {
			l.Attributes = scrubAttrs(l.Attributes)
			out.links[i] = l
		}
	}
	return out
}

// scrubAttrs applies the log rules to span attributes: a value under a secret key becomes [Filtered], strings (and
// string slices) are scrubbed.
func scrubAttrs(in []attribute.KeyValue) []attribute.KeyValue {
	if len(in) == 0 {
		return in
	}
	out := make([]attribute.KeyValue, len(in))
	for i, kv := range in {
		out[i] = attribute.KeyValue{Key: attribute.Key(scrubKey(string(kv.Key))), Value: scrubAttrValue(string(kv.Key), kv.Value, 0)}
	}
	return out
}

// scrubAttrValue: under a secret key only booleans, empty strings and numbers under a counter-like key (token_count)
// stay, as in log lines; strings are scrubbed; slices and maps are walked; bytes are never exported.
func scrubAttrValue(key string, v attribute.Value, d int) attribute.Value {
	if d > maxDepth {
		return attribute.StringValue("[too deep]")
	}
	if secretKey(key) && !keptAttr(key, v) {
		return attribute.StringValue(filtered)
	}
	switch v.Type() {
	case attribute.STRING:
		return attribute.StringValue(scrubString(v.AsString()))
	case attribute.STRINGSLICE:
		ss := v.AsStringSlice()
		for j := range ss {
			ss[j] = scrubString(ss[j])
		}
		return attribute.StringSliceValue(ss)
	case attribute.BYTESLICE:
		return attribute.StringValue(filtered)
	case attribute.SLICE:
		vs := v.AsSlice()
		out := make([]attribute.Value, len(vs))
		for j, e := range vs {
			out[j] = scrubAttrValue(key, e, d+1)
		}
		return attribute.SliceValue(out...)
	case attribute.MAP:
		kvs := v.AsMap()
		out := make([]attribute.KeyValue, len(kvs))
		for j, kv := range kvs {
			out[j] = attribute.KeyValue{Key: attribute.Key(scrubKey(string(kv.Key))), Value: scrubAttrValue(string(kv.Key), kv.Value, d+1)}
		}
		return attribute.MapValue(out...)
	}
	return v
}

func keptAttr(key string, v attribute.Value) bool {
	switch v.Type() {
	case attribute.BOOL, attribute.BOOLSLICE:
		return true
	case attribute.STRING:
		return v.AsString() == ""
	case attribute.INT64, attribute.FLOAT64, attribute.INT64SLICE, attribute.FLOAT64SLICE:
		return counterKey(key)
	}
	return false
}

// ── the exporters' HTTP client ────────────────────────────────────────────────────────────────────

// exportIdleTimeout is shorter than the idle timeouts of the collector and of a load balancer / Swarm VIP in front of
// it (commonly 60 s or more), so the client closes an idle connection before the server does.
const exportIdleTimeout = 30 * time.Second

// exportTimeout bounds one export request unless OTEL_EXPORTER_OTLP_TIMEOUT / OTEL_EXPORTER_OTLP_<SIGNAL>_TIMEOUT
// (milliseconds) say otherwise; the exporters' own default.
const exportTimeout = 10 * time.Second

// exportHTTPClient is the client of the OTLP exporter for signal ("TRACES" or "METRICS"): the proxy from the
// environment as the exporters' own transport, a 30 s idle timeout, one retry of a request that failed on a reused
// keep-alive connection, and the OTEL_EXPORTER_OTLP_[<SIGNAL>_]{TIMEOUT,CERTIFICATE,CLIENT_CERTIFICATE,CLIENT_KEY}
// settings (a client passed with WithHTTPClient replaces the exporter's own handling of them). A setting that can not
// be applied is returned as an error next to a usable client (the caller reports it and exports without it).
func exportHTTPClient(signal string, lookup func(string) (string, bool)) (*http.Client, error) {
	env := func(name string) string {
		if v, _ := lookup("OTEL_EXPORTER_OTLP_" + signal + "_" + name); strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
		v, _ := lookup("OTEL_EXPORTER_OTLP_" + name)
		return strings.TrimSpace(v)
	}
	var errs []error
	timeout := exportTimeout
	if v := env("TIMEOUT"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			timeout = time.Duration(n) * time.Millisecond
		} else {
			errs = append(errs, fmt.Errorf("OTEL_EXPORTER_OTLP_TIMEOUT %q is not a positive number of milliseconds", v))
		}
	}
	base := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       exportIdleTimeout,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
	var tlsCfg *tls.Config
	if f := env("CERTIFICATE"); f != "" {
		pem, err := os.ReadFile(f)
		pool := x509.NewCertPool()
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf("OTLP CA certificate: %w", err))
		case !pool.AppendCertsFromPEM(pem):
			errs = append(errs, fmt.Errorf("OTLP CA certificate %s: no PEM certificate", f))
		default:
			tlsCfg = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool}
		}
	}
	if cf, kf := env("CLIENT_CERTIFICATE"), env("CLIENT_KEY"); cf != "" || kf != "" {
		cert, err := tls.LoadX509KeyPair(cf, kf)
		if err != nil {
			errs = append(errs, fmt.Errorf("OTLP client certificate: %w", err))
		} else {
			if tlsCfg == nil {
				tlsCfg = &tls.Config{MinVersion: tls.VersionTLS12}
			}
			tlsCfg.Certificates = []tls.Certificate{cert}
		}
	}
	base.TLSClientConfig = tlsCfg
	return &http.Client{Transport: &staleConnRetry{base: base}, Timeout: timeout}, errors.Join(errs...)
}

// staleConnRetry retries a request once on a new connection when it failed on a reused keep-alive connection that the
// server (or a VIP) had closed in the meantime (EOF, connection reset, broken pipe, "server closed idle connection").
// net/http retries only replayable requests itself, and the exporters' retry covers only HTTP 429/502/503/504 and
// temporary network errors, so without this such an export would be lost.
type staleConnRetry struct{ base http.RoundTripper }

func (s *staleConnRetry) RoundTrip(req *http.Request) (*http.Response, error) {
	var reused bool
	trace := &httptrace.ClientTrace{GotConn: func(i httptrace.GotConnInfo) { reused = i.Reused }}
	resp, err := s.base.RoundTrip(req.WithContext(httptrace.WithClientTrace(req.Context(), trace)))
	if err == nil || !reused || !staleConnError(err) || req.Context().Err() != nil {
		return resp, err
	}
	if req.Body != nil && req.Body != http.NoBody {
		if req.GetBody == nil {
			return resp, err
		}
		body, gerr := req.GetBody()
		if gerr != nil {
			return resp, err
		}
		req = req.Clone(req.Context())
		req.Body = body
	}
	return s.base.RoundTrip(req)
}

func staleConnError(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.EPIPE) || strings.Contains(err.Error(), "server closed idle connection")
}

// ── SDK diagnostics ───────────────────────────────────────────────────────────────────────────────

// diagReporter receives the OpenTelemetry SDK's errors (otel.SetErrorHandler) and its internal error / warning logs
// (otel.SetLogger) and writes them as telemetry.diag warnings, at most once a minute per distinct message. Only the
// message and the error are written, never the SDK's key/value pairs (they can hold configuration values such as an
// OTLP header).
type diagReporter struct {
	log  *slog.Logger
	mu   sync.Mutex
	seen map[string]time.Time
}

func (d *diagReporter) allow(key string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := time.Now()
	if d.seen == nil || len(d.seen) > 256 {
		d.seen = map[string]time.Time{}
	}
	if t, ok := d.seen[key]; ok && now.Sub(t) < time.Minute {
		return false
	}
	d.seen[key] = now
	return true
}

// Handle implements otel.ErrorHandler.
func (d *diagReporter) Handle(err error) {
	if err == nil || !d.allow(normalizeDigits(err.Error())) {
		return
	}
	d.log.LogAttrs(context.Background(), slog.LevelWarn, "telemetry diagnostic", Err(err), slog.String("event", "telemetry.diag"))
}

func (d *diagReporter) logr() logr.Logger { return logr.New(diagSink{d: d}) }

// diagSink is a logr.LogSink: errors and verbosity ≤ 1 (warnings) are written, info and debug dropped.
type diagSink struct {
	d *diagReporter
}

func (diagSink) Init(logr.RuntimeInfo)            {}
func (diagSink) Enabled(level int) bool           { return level <= 1 }
func (s diagSink) WithValues(...any) logr.LogSink { return s }
func (s diagSink) WithName(string) logr.LogSink   { return s }

func (s diagSink) Info(_ int, msg string, _ ...any) {
	if !s.d.allow(normalizeDigits(msg)) {
		return
	}
	s.d.log.LogAttrs(context.Background(), slog.LevelWarn, "telemetry diagnostic",
		slog.String("event", "telemetry.diag"), slog.String("detail", msg))
}

func (s diagSink) Error(err error, msg string, _ ...any) {
	key := msg
	if err != nil {
		key += "|" + err.Error()
	}
	if !s.d.allow(normalizeDigits(key)) {
		return
	}
	attrs := []slog.Attr{slog.String("event", "telemetry.diag"), slog.String("detail", msg)}
	if err != nil {
		attrs = append([]slog.Attr{Err(err)}, attrs...)
	}
	s.d.log.LogAttrs(context.Background(), slog.LevelWarn, "telemetry diagnostic", attrs...)
}

// normalizeDigits folds digit runs so "dropped 37 spans" and "dropped 41 spans" share a rate-limit key.
func normalizeDigits(s string) string {
	var b strings.Builder
	digit := false
	for _, r := range s {
		if r >= '0' && r <= '9' {
			if !digit {
				b.WriteByte('N')
			}
			digit = true
			continue
		}
		digit = false
		b.WriteRune(r)
	}
	return b.String()
}
