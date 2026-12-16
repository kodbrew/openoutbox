package obs

import (
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

// Transport wraps base (nil: http.DefaultTransport, which honours HTTPS_PROXY) with outgoing-call telemetry: a CLIENT
// span under a recording parent (origin-only url.full: credentials live in paths and queries), the W3C traceparent
// header, and inside a request or job out_count / out_ms on its line plus the kb.outgoing.calls counter
// (server.address, kb.outcome error for a transport error or a status >= 400). A call ends when its response body is
// read to the end or closed. The caller's request is never modified.
func Transport(base http.RoundTripper) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	return &transport{base: base}
}

type transport struct{ base http.RoundTripper }

func (t *transport) RoundTrip(req *http.Request) (*http.Response, error) {
	rt := cur()
	ctx := req.Context()
	a := accFrom(ctx)
	host := strings.ToLower(req.URL.Hostname())
	out := req.Clone(ctx)

	var span trace.Span
	if trace.SpanFromContext(ctx).IsRecording() {
		method := methodName(req.Method)
		attrs := []attribute.KeyValue{
			attribute.String("http.request.method", method),
			attribute.String("url.full", req.URL.Scheme+"://"+req.URL.Host),
			attribute.String("server.address", host),
		}
		if p := req.URL.Port(); p != "" {
			if n, err := strconv.Atoi(p); err == nil {
				attrs = append(attrs, attribute.Int("server.port", n))
			}
		}
		name := method
		if method == "_OTHER" {
			name = "HTTP"
		}
		ctx, span = rt.tracer.Start(ctx, name, trace.WithSpanKind(trace.SpanKindClient), trace.WithAttributes(attrs...))
		out = out.WithContext(ctx)
	}
	propagation.TraceContext{}.Inject(ctx, propagation.HeaderCarrier(out.Header))

	start := time.Now()
	resp, err := t.base.RoundTrip(out)
	failed := err != nil || resp == nil || resp.StatusCode >= 400
	if a != nil {
		a.outCount.Add(1)
		outcome := outcomeOK
		if failed {
			outcome = outcomeError
		}
		rt.outCalls.Add(ctx, 1, metric.WithAttributes(attribute.String("server.address", host), attribute.String("kb.outcome", outcome)))
	}
	finish := func(readErr error) {
		if a != nil {
			a.outNanos.Add(int64(time.Since(start)))
		}
		if span != nil {
			if readErr != nil && readErr != io.EOF {
				span.SetAttributes(attribute.String("error.type", netErrorType(readErr)))
				span.SetStatus(codes.Error, "response body read failed")
			}
			span.End()
		}
	}
	if span != nil {
		switch {
		case err != nil:
			span.SetAttributes(attribute.String("error.type", netErrorType(err)))
			span.SetStatus(codes.Error, "request failed")
		case resp != nil:
			span.SetAttributes(attribute.Int("http.response.status_code", resp.StatusCode))
			if resp.StatusCode >= 400 {
				span.SetAttributes(attribute.String("error.type", strconv.Itoa(resp.StatusCode)))
				span.SetStatus(codes.Error, "")
			}
		}
	}
	if err != nil || resp == nil || resp.Body == nil || resp.Body == http.NoBody || resp.StatusCode == http.StatusSwitchingProtocols {
		finish(nil)
		return resp, err
	}
	resp.Body = &bodyEnd{rc: resp.Body, done: finish}
	return resp, nil
}

func netErrorType(err error) string {
	if te, ok := err.(interface{ Timeout() bool }); ok && te.Timeout() {
		return "timeout"
	}
	return "_OTHER"
}

// bodyEnd calls done once: when the body is read to the end (or fails) or is closed.
type bodyEnd struct {
	rc   io.ReadCloser
	once sync.Once
	done func(readErr error)
}

func (b *bodyEnd) Read(p []byte) (int, error) {
	n, err := b.rc.Read(p)
	if err != nil {
		b.once.Do(func() { b.done(err) })
	}
	return n, err
}

func (b *bodyEnd) Close() error {
	err := b.rc.Close()
	b.once.Do(func() { b.done(nil) })
	return err
}
