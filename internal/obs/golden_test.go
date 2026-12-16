package obs

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestGoldenFields drives the logger, the middleware, the job runner, the export reporter and Recover through the
// lines the service writes in production and compares each line's top-level keys with the production baseline (the
// fields log queries and dashboards rely on).
func TestGoldenFields(t *testing.T) {
	h := setup(t)
	base := []string{"ts", "level", "msg", "service_version"}
	traced := append(slices.Clone(base), "trace_id", "span_id")
	golden := map[string][]string{
		"http.request": append(slices.Clone(traced), "event", "http_method", "http_route", "http_status", "duration_ms",
			"db_count", "db_ms", "out_count", "out_ms", "jobs_count", "server_address"),
		"message.queued": append(slices.Clone(traced), "event", "message_id", "app", "caller", "priority", "rcpt_domain",
			"rcpt_count", "token"),
		"message.sent": append(slices.Clone(traced), "message_id", "app", "priority", "rcpt_domain", "rcpt_count",
			"duration_ms", "attempt", "event", "ses_message_id", "job", "job_id"),
		"job.finished": append(slices.Clone(traced), "event", "job", "job_id", "duration_ms", "outcome", "db_count", "db_ms",
			"out_count", "out_ms", "jobs_count"),
		"retention.run": append(slices.Clone(base), "event", "mode", "content_purged", "addresses_reduced",
			"messages_deleted", "suppressions_expired", "suppressions_aged", "suppressions_dated", "transient_cleared",
			"duration_ms"),
		"telemetry.export_failed": append(slices.Clone(base), "err", "event"),
		"process.crashed":         append(slices.Clone(base), "err", "event", "origin", "goroutine"),
	}
	const msgID = "0b8f2c9e-6a1d-4f7e-9c3b-2d5e8a1f7b60"

	// API request: message.queued inside it, the carrier stored with the message (api.Send).
	var carrier map[string]string
	mux := http.NewServeMux()
	mux.HandleFunc("POST /openoutbox.v1.MailService/Send", func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		carrier = Inject(ctx)
		h.log.InfoContext(ctx, "message queued", slog.String("event", "message.queued"), slog.String("message_id", msgID),
			slog.String("app", "shop"), slog.String("caller", "shop"), slog.Int("priority", 2),
			slog.String("rcpt_domain", "gmail.com"), slog.Int("rcpt_count", 1), slog.String("token", "oobk_live_9f…"))
		w.WriteHeader(http.StatusOK)
	})
	req := httptest.NewRequest(http.MethodPost, "http://openoutbox:8080/openoutbox.v1.MailService/Send", nil)
	req.Header.Set("Traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	Middleware(mux, MiddlewareOptions{}).ServeHTTP(httptest.NewRecorder(), req)

	// The sender: one send job, message.sent inside it (dispatch.deliver).
	err := Run(context.Background(), JobSend, carrier, func(ctx context.Context) error {
		h.log.InfoContext(ctx, "message sent", slog.String("message_id", msgID), slog.String("app", "shop"),
			slog.Int("priority", 2), slog.String("rcpt_domain", "gmail.com"), slog.Int("rcpt_count", 1),
			slog.Int64("duration_ms", 84), slog.Int("attempt", 1), slog.String("event", "message.sent"),
			slog.String("ses_message_id", "0107019b2c3d4e5f-1a2b3c4d-5e6f-7a8b-9c0d-1e2f3a4b5c6d-000000"))
		return nil
	}, WithJobID(msgID))
	if err != nil {
		t.Fatal(err)
	}

	// The retention job's line (retention.Job.RunOnce, no span).
	h.log.InfoContext(context.Background(), "retention run", slog.String("event", "retention.run"), slog.String("mode", "dry-run"),
		slog.Int64("content_purged", 0), slog.Int64("addresses_reduced", 0), slog.Int64("messages_deleted", 0),
		slog.Int64("suppressions_expired", 0), slog.Int64("suppressions_aged", 0), slog.Int64("suppressions_dated", 0),
		slog.Int64("transient_cleared", 0), slog.Int64("duration_ms", 12))

	// A failed OTLP export.
	(&exportReporter{log: h.log}).report(&url.Error{Op: "Post", URL: "http://collector:4318/v1/traces", Err: &net.OpError{
		Op: "dial", Net: "tcp", Addr: &net.TCPAddr{IP: net.ParseIP("203.0.113.4"), Port: 4318}, Err: errors.New("connect: connection refused")}})

	// A crashed background goroutine.
	exited := make(chan int, 1)
	prev := exitProcess
	exitProcess = func(c int) { exited <- c }
	defer func() { exitProcess = prev }()
	Go(context.Background(), "retention", func(context.Context) { panic("boom") })
	select {
	case <-exited:
	case <-time.After(5 * time.Second):
		t.Fatal("no exit")
	}

	for ev, want := range golden {
		ls := h.event(ev)
		if len(ls) != 1 {
			t.Errorf("%s: %d lines", ev, len(ls))
			continue
		}
		slices.Sort(want)
		if got := keys(ls[0]); !slices.Equal(got, want) {
			t.Errorf("%s keys\n got %v\nwant %v", ev, got, want)
		}
	}

	// Masking and values the queries depend on.
	queued := h.event("message.queued")[0]
	if queued["token"] != "[Filtered]" || queued["rcpt_domain"] != "gmail.com" || queued["message_id"] != msgID {
		t.Errorf("message.queued values: %v", queued)
	}
	sent := h.event("message.sent")[0]
	if sent["job"] != "send" || sent["job_id"] != msgID || !strings.HasPrefix(sent["ses_message_id"].(string), "0107019b") ||
		sent["level"] != "info" {
		t.Errorf("message.sent values: %v", sent)
	}
	if fin := h.event("job.finished")[0]; fin["level"] != "debug" || fin["outcome"] != "ok" {
		t.Errorf("job.finished: %v", fin)
	}
	req0 := h.event("http.request")[0]
	if req0["jobs_count"] != 1.0 || req0["trace_id"] != "4bf92f3577b34da6a3ce929d0e0e4736" || req0["server_address"] != "openoutbox" {
		t.Errorf("http.request values: %v", req0)
	}
	exp := h.event("telemetry.export_failed")[0]
	e := exp["err"].(map[string]any)
	if exp["level"] != "warn" || keysOf(e) != "fingerprint,message,type" || e["type"] != "*net.OpError" ||
		strings.Contains(e["message"].(string), "203.0.113.4") {
		t.Errorf("telemetry.export_failed: %v", exp)
	}
	crash := h.event("process.crashed")[0]
	if ce := crash["err"].(map[string]any); keysOf(ce) != "fingerprint,message,stack,type" || crash["level"] != "error" {
		t.Errorf("process.crashed: %v", crash)
	}
	if strings.Contains(h.logs.String(), "kb_telemetry") {
		t.Error("kb_telemetry written")
	}
}

func keysOf(m map[string]any) string { return strings.Join(keys(m), ",") }
