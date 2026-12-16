package obs

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

func testMux(t *testing.T, h *harness) http.Handler {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /openoutbox.v1.MailService/Send", func(w http.ResponseWriter, r *http.Request) {
		h.log.InfoContext(r.Context(), "in handler", slog.String("event", "test.handler"))
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("GET /items/{id}", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })
	mux.HandleFunc("GET /fail", func(w http.ResponseWriter, r *http.Request) {
		SetErrorType(r.Context(), "store.unavailable")
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	mux.HandleFunc("GET /panic", func(http.ResponseWriter, *http.Request) { panic("handler exploded") })
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	return Middleware(mux, MiddlewareOptions{})
}

func TestMiddlewareContinuesTraceparent(t *testing.T) {
	h := setup(t)
	srv := testMux(t, h)
	req := httptest.NewRequest(http.MethodPost, "http://openoutbox.internal:8080/openoutbox.v1.MailService/Send", nil)
	req.Header.Set("Traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	spans := h.spans.GetSpans()
	if len(spans) != 1 {
		t.Fatalf("spans: %d", len(spans))
	}
	s := spans[0]
	if s.Name != "POST /openoutbox.v1.MailService/Send" || s.SpanKind != trace.SpanKindServer {
		t.Errorf("span %q kind %v", s.Name, s.SpanKind)
	}
	if s.SpanContext.TraceID().String() != "4bf92f3577b34da6a3ce929d0e0e4736" || s.Parent.SpanID().String() != "00f067aa0ba902b7" {
		t.Errorf("trace not continued: %v parent %v", s.SpanContext.TraceID(), s.Parent.SpanID())
	}
	if v, _ := spanAttr(s, "http.route"); v.AsString() != "/openoutbox.v1.MailService/Send" {
		t.Errorf("http.route %v", v.String())
	}
	in := h.event("test.handler")[0]
	sum := h.event("http.request")
	if len(sum) != 1 {
		t.Fatalf("summary lines: %d", len(sum))
	}
	if in["trace_id"] != "4bf92f3577b34da6a3ce929d0e0e4736" || in["span_id"] != s.SpanContext.SpanID().String() ||
		sum[0]["trace_id"] != in["trace_id"] {
		t.Errorf("log trace ids: %v / %v", in, sum[0])
	}
	l := sum[0]
	if l["level"] != "info" || l["http_method"] != "POST" || l["http_route"] != "/openoutbox.v1.MailService/Send" ||
		l["http_status"] != 200.0 || l["server_address"] != "openoutbox.internal" || l["msg"] != "http request" {
		t.Errorf("summary: %v", l)
	}
	pts := h.metricPoints()["http.server.request.duration"]
	if len(pts) != 1 {
		t.Fatalf("histogram points: %v", pts)
	}
	got := attrMap(pts[0])
	want := map[string]string{"http.request.method": "POST", "http.route": "/openoutbox.v1.MailService/Send",
		"http.response.status_code": "2xx", "kb.outcome": "ok"}
	if len(got) != len(want) {
		t.Errorf("attributes %v", got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
}

func TestMiddlewareHealthzExcluded(t *testing.T) {
	h := setup(t)
	rec := httptest.NewRecorder()
	testMux(t, h).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status %d", rec.Code)
	}
	if len(h.spans.GetSpans()) != 0 || h.logs.String() != "" || len(h.metricPoints()) != 0 {
		t.Fatalf("healthz produced telemetry: spans %d, logs %q, metrics %v", len(h.spans.GetSpans()), h.logs.String(), h.metricPoints())
	}
}

func TestMiddlewareStatusesAndRoutes(t *testing.T) {
	h := setup(t)
	srv := testMux(t, h)
	for _, p := range []string{"/items/42", "/fail", "/nope?q=ayse@example.com"} {
		srv.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, p, nil))
	}
	ls := h.event("http.request")
	if len(ls) != 3 {
		t.Fatalf("lines %d", len(ls))
	}
	if ls[0]["http_route"] != "/items/{id}" || ls[0]["http_status"] != 418.0 || ls[0]["level"] != "info" {
		t.Errorf("4xx: %v", ls[0])
	}
	if ls[1]["level"] != "error" || ls[1]["http_status"] != 503.0 || ls[1]["err_type"] != "store.unavailable" {
		t.Errorf("5xx: %v", ls[1])
	}
	if ls[2]["http_route"] != "unmatched" || ls[2]["http_status"] != 404.0 {
		t.Errorf("unmatched: %v", ls[2])
	}
	byRoute := map[string]map[string]string{}
	for _, s := range h.metricPoints()["http.server.request.duration"] {
		m := attrMap(s)
		byRoute[m["http.route"]] = m
	}
	if m := byRoute["/items/{id}"]; m["http.response.status_code"] != "4xx" || m["kb.outcome"] != "ok" {
		t.Errorf("4xx metric: %v", m)
	}
	if m := byRoute["/fail"]; m["http.response.status_code"] != "5xx" || m["kb.outcome"] != "failure" {
		t.Errorf("5xx metric: %v", m)
	}
	if m := byRoute["unmatched"]; m["http.response.status_code"] != "4xx" {
		t.Errorf("unmatched metric: %v", m)
	}
	for _, s := range h.spans.GetSpans() {
		if s.Name == "GET /fail" {
			if v, _ := spanAttr(s, "error.type"); s.Status.Code != codes.Error || v.AsString() != "store.unavailable" {
				t.Errorf("5xx span: %v %v", s.Status, v.String())
			}
		}
	}
}

func TestMiddlewarePanic(t *testing.T) {
	h := setup(t)
	rec := httptest.NewRecorder()
	testMux(t, h).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/panic", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status %d", rec.Code)
	}
	p := h.event("http.panic")
	if len(p) != 1 || p[0]["level"] != "error" {
		t.Fatalf("panic lines: %v", p)
	}
	e := p[0]["err"].(map[string]any)
	if e["type"] != "panic" || e["message"] != "handler exploded" || e["stack"] == nil {
		t.Errorf("err: %v", e)
	}
	sum := h.event("http.request")[0]
	if sum["http_status"] != 500.0 || sum["level"] != "error" || sum["err_type"] != "panic" {
		t.Errorf("summary: %v", sum)
	}
	if m := attrMap(h.metricPoints()["http.server.request.duration"][0]); m["kb.outcome"] != "failure" {
		t.Errorf("metric: %v", m)
	}
}

func TestMiddlewareClientAbort(t *testing.T) {
	h := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	mw := Middleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { cancel() }), MiddlewareOptions{})
	mw.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/x", nil).WithContext(ctx))
	if l := h.event("http.request")[0]; l["http_status"] != 499.0 || l["level"] != "info" {
		t.Errorf("abort line: %v", l)
	}
	if m := attrMap(h.metricPoints()["http.server.request.duration"][0]); m["kb.outcome"] != "client_abort" {
		t.Errorf("metric: %v", m)
	}
}

// TestMiddlewareErrAbortHandler: http.ErrAbortHandler is re-raised for net/http (it silences it), logged as 499 when
// the client went away and as a 500 failure otherwise; it is never an http.panic line.
func TestMiddlewareErrAbortHandler(t *testing.T) {
	for _, tc := range []struct {
		name          string
		clientGone    bool
		status        float64
		level, result string
	}{
		{"client gone", true, 499, "info", "client_abort"},
		{"client still there", false, 500, "error", "failure"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := setup(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			mw := Middleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
				if tc.clientGone {
					cancel()
				}
				panic(http.ErrAbortHandler)
			}), MiddlewareOptions{})
			func() {
				defer func() {
					if v := recover(); v != http.ErrAbortHandler {
						t.Errorf("recovered %v, want http.ErrAbortHandler", v)
					}
				}()
				mw.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/x", nil).WithContext(ctx))
			}()
			if p := h.event("http.panic"); len(p) != 0 {
				t.Errorf("http.panic lines: %v", p)
			}
			l := h.event("http.request")[0]
			if l["http_status"] != tc.status || l["level"] != tc.level {
				t.Errorf("summary: %v", l)
			}
			if m := attrMap(h.metricPoints()["http.server.request.duration"][0]); m["kb.outcome"] != tc.result {
				t.Errorf("metric: %v", m)
			}
		})
	}
}

func TestMiddlewareStreamingWriter(t *testing.T) {
	setup(t)
	mw := Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if _, ok := w.(http.Flusher); !ok {
			t.Error("writer is not a Flusher")
		}
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Error(err)
		}
		_, _ = io.WriteString(w, "x")
	}), MiddlewareOptions{})
	rec := httptest.NewRecorder()
	mw.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/s", nil))
	if !rec.Flushed || rec.Body.String() != "x" {
		t.Errorf("flushed %v body %q", rec.Flushed, rec.Body.String())
	}
}
