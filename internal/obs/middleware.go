package obs

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

// StatusClientClosedRequest is the http_status of a request whose client went away before a response (nginx's 499;
// never sent to anyone).
const StatusClientClosedRequest = 499

// unmatchedRoute is the route of a request no ServeMux pattern matched (scanners must not create route cardinality).
const unmatchedRoute = "unmatched"

// Metric outcomes (kb.outcome).
const (
	outcomeOK          = "ok"
	outcomeError       = "error"
	outcomeFailure     = "failure"
	outcomeClientAbort = "client_abort"
)

// MiddlewareOptions configure Middleware.
type MiddlewareOptions struct {
	// Exclude are paths (path.Match patterns) that get no span, no line and no metric. nil: /healthz.
	Exclude []string
}

// Middleware wraps next with the request lifecycle: an incoming W3C traceparent is continued, one SERVER span
// "<METHOD> <route>" per request, one http.request summary line (error level for a 5xx), the
// http.server.request.duration histogram, and a recovered handler panic answered with 500 and logged as one
// http.panic line. Put it outermost with the http.ServeMux directly inside: the matched pattern is the route.
func Middleware(next http.Handler, opts MiddlewareOptions) http.Handler {
	exclude := opts.Exclude
	if exclude == nil {
		exclude = []string{"/healthz"}
	}
	return &middleware{next: next, exclude: exclude}
}

type middleware struct {
	next    http.Handler
	exclude []string
}

func (m *middleware) excluded(p string) bool {
	for _, pat := range m.exclude {
		if ok, _ := path.Match(pat, p); ok {
			return true
		}
	}
	return false
}

func methodName(m string) string {
	switch m {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch,
		http.MethodDelete, http.MethodOptions, http.MethodConnect, http.MethodTrace:
		return m
	}
	return "_OTHER"
}

// serverAddress is r.Host without the port, lower case.
func serverAddress(hostport string) string {
	h := hostport
	if host, _, err := net.SplitHostPort(hostport); err == nil {
		h = host
	}
	return strings.ToLower(strings.Trim(h, "[]"))
}

// routeOf is the path part of a ServeMux pattern ("POST example.com/a/{id}" → "/a/{id}").
func routeOf(pattern string) string {
	p := strings.TrimSpace(pattern)
	if i := strings.IndexAny(p, " \t"); i >= 0 {
		p = strings.TrimSpace(p[i+1:])
	}
	if p != "" && p[0] != '/' {
		if j := strings.IndexByte(p, '/'); j >= 0 {
			p = p[j:]
		}
	}
	return p
}

func statusClass(status int) string {
	if status < 100 || status > 599 {
		return "other"
	}
	return strconv.Itoa(status/100) + "xx"
}

func spanName(method, route string) string {
	if method == "_OTHER" {
		return "HTTP " + route
	}
	return method + " " + route
}

func (m *middleware) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if m.excluded(r.URL.Path) {
		m.next.ServeHTTP(w, r)
		return
	}
	rt := cur()
	start := time.Now()
	method := methodName(r.Method)
	host := serverAddress(r.Host)
	a := &acc{}
	ctx := withAcc(r.Context(), a)
	// Only the trace context is taken from the caller; its baggage is not trusted.
	ctx = propagation.TraceContext{}.Extract(ctx, propagation.HeaderCarrier(r.Header))
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	attrs := []attribute.KeyValue{
		attribute.String("http.request.method", method),
		attribute.String("url.scheme", scheme),
	}
	if host != "" {
		attrs = append(attrs, attribute.String("server.address", host))
	}
	ctx, span := rt.tracer.Start(ctx, spanName(method, "/"), trace.WithSpanKind(trace.SpanKindServer),
		trace.WithAttributes(attrs...))
	r2 := r.WithContext(ctx)
	rw := &respWriter{ResponseWriter: w}

	defer func() {
		v := recover()
		abortPanic := v == http.ErrAbortHandler
		panicked := v != nil && !abortPanic
		status := rw.status
		// Client abort: the client went away before the handler wrote a status (499, not a failure); also when the
		// handler aborted with http.ErrAbortHandler for that reason.
		aborted := status == 0 && !panicked && errors.Is(r.Context().Err(), context.Canceled)
		switch {
		case aborted:
			status = StatusClientClosedRequest
		case status == 0 && v != nil: // a panic, or ErrAbortHandler with the client still there: a failure
			status = http.StatusInternalServerError
			if panicked {
				rw.WriteHeader(status)
			}
		case status == 0:
			status = http.StatusOK
		}
		route := unmatchedRoute
		if r2.Pattern != "" {
			route = routeOf(r2.Pattern)
		}
		span.SetName(spanName(method, route))
		span.SetAttributes(attribute.String("http.route", route), attribute.Int("http.response.status_code", status))

		failed := (status >= 500 || panicked) && !aborted
		errType := ""
		if panicked {
			a.setErrType("panic")
		}
		if failed {
			errType = a.failureType()
			span.SetStatus(codes.Error, "")
			span.SetAttributes(attribute.String("error.type", firstNonEmpty(errType, strconv.Itoa(status))))
		}
		if panicked {
			rt.log.LogAttrs(ctx, slog.LevelError, "request panic", slog.String("event", "http.panic"), Err(newPanicError(v)))
		}
		d := time.Since(start)
		la := []slog.Attr{
			slog.String("event", "http.request"),
			slog.String("http_method", method),
			slog.String("http_route", route),
			slog.Int("http_status", status),
			slog.Float64("duration_ms", ms(d)),
			slog.Int64("db_count", a.dbCount.Load()),
			slog.Float64("db_ms", ms(time.Duration(a.dbNanos.Load()))),
			slog.Int64("out_count", a.outCount.Load()),
			slog.Float64("out_ms", ms(time.Duration(a.outNanos.Load()))),
			slog.Int64("jobs_count", a.jobsCount.Load()),
		}
		if host != "" {
			la = append(la, slog.String("server_address", host))
		}
		if errType != "" {
			la = append(la, slog.String("err_type", errType))
		}
		level := slog.LevelInfo
		if status >= 500 {
			level = slog.LevelError
		}
		rt.log.LogAttrs(ctx, level, "http request", la...)

		outcome := outcomeOK
		switch {
		case aborted:
			outcome = outcomeClientAbort
		case failed:
			outcome = outcomeFailure
		}
		rt.httpDur.Record(ctx, d.Seconds(), metric.WithAttributes(
			attribute.String("http.request.method", method),
			attribute.String("http.route", route),
			attribute.String("http.response.status_code", statusClass(status)),
			attribute.String("kb.outcome", outcome),
		))
		span.End()
		if abortPanic {
			panic(v) // net/http's signal to abort the response; it is not logged
		}
	}()
	m.next.ServeHTTP(rw, r2)
}

func firstNonEmpty(vs ...string) string {
	for _, v := range vs {
		if v != "" {
			return v
		}
	}
	return ""
}

// respWriter records the status. Flush and Unwrap keep streaming (gRPC / Connect) and http.ResponseController working.
type respWriter struct {
	http.ResponseWriter
	status int
}

func (w *respWriter) WriteHeader(code int) {
	if w.status == 0 && code >= 200 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *respWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

func (w *respWriter) Flush() {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *respWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
