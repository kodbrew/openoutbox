package obs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// ── transport ─────────────────────────────────────────────────────────────────────────────────────

func TestTransport(t *testing.T) {
	h := setup(t)
	var gotTraceparent string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotTraceparent = r.Header.Get("Traceparent")
		if r.URL.Path == "/bad" {
			w.WriteHeader(http.StatusBadGateway)
		}
		_, _ = io.WriteString(w, "body")
	}))
	defer up.Close()
	client := &http.Client{Transport: Transport(nil)}
	upURL, _ := url.Parse(up.URL)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /call", func(w http.ResponseWriter, r *http.Request) {
		for _, p := range []string{"/ok?token=s3cr3t", "/bad"} {
			req, _ := http.NewRequestWithContext(r.Context(), http.MethodGet, up.URL+p, nil)
			res, err := client.Do(req)
			if err != nil {
				t.Error(err)
				return
			}
			_, _ = io.Copy(io.Discard, res.Body)
			res.Body.Close()
		}
		w.WriteHeader(http.StatusNoContent)
	})
	Middleware(mux, MiddlewareOptions{}).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/call", nil))

	var server, clients []string
	var clientSpan trace.SpanContext
	for _, s := range h.spans.GetSpans() {
		switch s.SpanKind {
		case trace.SpanKindServer:
			server = append(server, s.SpanContext.SpanID().String())
		case trace.SpanKindClient:
			clients = append(clients, s.Parent.SpanID().String())
			clientSpan = s.SpanContext
			// Origin only; the exported span has the test server's IP address scrubbed like any other.
			if v, _ := spanAttr(s, "url.full"); v.AsString() != "http://[ip]:"+upURL.Port() {
				t.Errorf("url.full %q", v.AsString())
			}
		}
	}
	if len(server) != 1 || len(clients) != 2 || clients[0] != server[0] {
		t.Fatalf("server %v clients' parents %v", server, clients)
	}
	if !strings.Contains(gotTraceparent, clientSpan.SpanID().String()) {
		t.Errorf("traceparent %q does not carry the client span %s", gotTraceparent, clientSpan.SpanID())
	}
	sum := h.event("http.request")[0]
	if sum["out_count"] != 2.0 || sum["out_ms"].(float64) <= 0 {
		t.Errorf("summary out_*: %v", sum)
	}
	outcomes := map[string]string{}
	for _, s := range h.metricPoints()["kb.outgoing.calls"] {
		m := attrMap(s)
		if len(m) != 2 || m["server.address"] != strings.ToLower(upURL.Hostname()) {
			t.Errorf("attributes %v", m)
		}
		outcomes[m["kb.outcome"]] = m["server.address"]
	}
	if len(outcomes) != 2 || outcomes["ok"] == "" || outcomes["error"] == "" {
		t.Errorf("outcomes %v", outcomes)
	}

	// Outside a request or job: no span, no counter.
	h2 := setup(t)
	res, err := client.Get(up.URL)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if len(h2.spans.GetSpans()) != 0 || len(h2.metricPoints()["kb.outgoing.calls"]) != 0 {
		t.Error("telemetry outside a request")
	}
}

// ── DB tracer ─────────────────────────────────────────────────────────────────────────────────────

func TestDBTracer(t *testing.T) {
	h := setup(t)
	var tr pgx.QueryTracer = DBTracer()
	a := &acc{}
	ctx, span := h.tp.Tracer("t").Start(withAcc(context.Background(), a), "parent")
	q := tr.TraceQueryStart(ctx, nil, pgx.TraceQueryStartData{SQL: "SELECT id FROM messages WHERE id = $1", Args: []any{"ayse@example.com"}})
	tr.TraceQueryEnd(q, nil, pgx.TraceQueryEndData{})
	q = tr.TraceQueryStart(ctx, nil, pgx.TraceQueryStartData{SQL: "INSERT INTO x VALUES ($1)"})
	tr.TraceQueryEnd(q, nil, pgx.TraceQueryEndData{Err: &pgconn.PgError{Code: "23505", Message: "dup ayse@example.com"}})
	q = tr.TraceQueryStart(ctx, nil, pgx.TraceQueryStartData{SQL: "SELECT 1"})
	tr.TraceQueryEnd(q, nil, pgx.TraceQueryEndData{Err: pgx.ErrNoRows})
	bt := DBTracer()
	b := bt.TraceBatchStart(ctx, nil, pgx.TraceBatchStartData{Batch: &pgx.Batch{}})
	bt.TraceBatchQuery(b, nil, pgx.TraceBatchQueryData{SQL: "SELECT 1"})
	bt.TraceBatchQuery(b, nil, pgx.TraceBatchQueryData{SQL: "SELECT 2"})
	bt.TraceBatchEnd(b, nil, pgx.TraceBatchEndData{})
	span.End()

	if a.dbCount.Load() != 5 || a.dbNanos.Load() <= 0 || a.failureType() != "23505" {
		t.Errorf("acc: count %d nanos %d type %q", a.dbCount.Load(), a.dbNanos.Load(), a.failureType())
	}
	var db []string
	for _, s := range h.spans.GetSpans() {
		if s.SpanKind != trace.SpanKindClient {
			continue
		}
		db = append(db, s.Name)
		if v, _ := spanAttr(s, "db.system.name"); v.AsString() != "postgresql" {
			t.Errorf("%s db.system.name %q", s.Name, v.AsString())
		}
		for _, kv := range s.Attributes {
			if strings.Contains(kv.Value.String(), "ayse") {
				t.Errorf("argument leaked: %v", kv)
			}
		}
		text, _ := spanAttr(s, "db.query.text")
		switch text.AsString() {
		case "SELECT id FROM messages WHERE id = $1":
			if s.Status.Code == codes.Error {
				t.Error("ok query marked as error")
			}
		case "INSERT INTO x VALUES ($1)":
			if v, _ := spanAttr(s, "error.type"); s.Status.Code != codes.Error || v.AsString() != "23505" || strings.Contains(s.Status.Description, "dup") {
				t.Errorf("failed query: %v %v", s.Status, v.String())
			}
		case "SELECT 1":
			if s.Status.Code == codes.Error {
				t.Error("ErrNoRows marked as error")
			}
		}
	}
	if strings.Join(db, ",") != "SELECT,INSERT,SELECT,BATCH" {
		t.Errorf("db spans %v", db)
	}
	counts := map[string]int{}
	for _, s := range h.metricPoints()["kb.db.calls"] {
		m := attrMap(s)
		if len(m) != 1 {
			t.Errorf("attributes %v", m)
		}
		counts[m["kb.outcome"]]++
	}
	if counts["ok"] != 1 || counts["error"] != 1 {
		t.Errorf("kb.db.calls outcomes %v", counts)
	}

	// No request, no span: nothing is recorded.
	h2 := setup(t)
	q = tr.TraceQueryStart(context.Background(), nil, pgx.TraceQueryStartData{SQL: "SELECT 1"})
	tr.TraceQueryEnd(q, nil, pgx.TraceQueryEndData{})
	if len(h2.spans.GetSpans()) != 0 || len(h2.metricPoints()) != 0 {
		t.Error("telemetry outside a request")
	}
}

// ── jobs ──────────────────────────────────────────────────────────────────────────────────────────

func TestRunSendLinkModeAndQuietLevel(t *testing.T) {
	h := setup(t)
	reqCtx, reqSpan := h.tp.Tracer("t").Start(withAcc(context.Background(), &acc{}), "POST /send")
	carrier := Inject(reqCtx)
	if accFrom(reqCtx).jobsCount.Load() != 1 || carrier["traceparent"] == "" {
		t.Fatalf("inject: %v", carrier)
	}
	reqSpan.End()

	err := Run(context.Background(), JobSend, carrier, func(ctx context.Context) error {
		h.log.InfoContext(ctx, "message sent", slog.String("event", "message.sent"))
		return nil
	}, WithJobID("0b8f2c9e-6a1d-4f7e-9c3b-2d5e8a1f7b60"))
	if err != nil {
		t.Fatal(err)
	}
	var job trace.SpanContext
	for _, s := range h.spans.GetSpans() {
		if s.Name != "process send" {
			continue
		}
		job = s.SpanContext
		if s.Parent.IsValid() {
			t.Error("link-mode job has a parent")
		}
		if len(s.Links) != 1 || s.Links[0].SpanContext.SpanID() != reqSpan.SpanContext().SpanID() {
			t.Errorf("links %v", s.Links)
		}
		if s.SpanKind != trace.SpanKindConsumer || job.TraceID() == reqSpan.SpanContext().TraceID() {
			t.Errorf("kind %v / same trace", s.SpanKind)
		}
	}
	sent := h.event("message.sent")[0]
	if sent["job"] != "send" || sent["job_id"] != "0b8f2c9e-6a1d-4f7e-9c3b-2d5e8a1f7b60" || sent["trace_id"] != job.TraceID().String() {
		t.Errorf("message.sent: %v", sent)
	}
	fin := h.event("job.finished")[0]
	if fin["level"] != "debug" || fin["outcome"] != "ok" || fin["job"] != "send" {
		t.Errorf("job.finished: %v", fin)
	}
	m := attrMap(h.metricPoints()["kb.job.duration"][0])
	if len(m) != 2 || m["kb.job.name"] != "send" || m["kb.outcome"] != "ok" {
		t.Errorf("kb.job.duration %v", m)
	}
}

func TestRunChildModeErrorRetryAndPanic(t *testing.T) {
	h := setup(t)
	parentCtx, parent := h.tp.Tracer("t").Start(context.Background(), "enqueue")
	carrier := Inject(parentCtx)
	parent.End()

	err := Run(context.Background(), "cleanup", carrier, func(ctx context.Context) error {
		SetErrorType(ctx, "ses.throttled")
		return errors.New("store down for ayse@example.com")
	})
	if err == nil {
		t.Fatal("error lost")
	}
	retry := Run(context.Background(), "cleanup", nil, func(context.Context) error { return fmt.Errorf("%w: later", ErrRetry) })
	if !errors.Is(retry, ErrRetry) {
		t.Fatal(retry)
	}
	// A panic is reported (job.finished, outcome error, with the stack) and then re-raised, so the goroutine's
	// obs.Recover writes process.crashed and the process exits.
	repanic := func() (p any) {
		defer func() { p = recover() }()
		_ = Run(context.Background(), "cleanup", nil, func(context.Context) error { panic("job exploded") })
		return nil
	}()
	if repanic != "job exploded" {
		t.Fatalf("panic not re-raised: %v", repanic)
	}
	if err := Run(context.Background(), "cleanup", nil, func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}

	fins := h.event("job.finished")
	if len(fins) != 4 {
		t.Fatalf("job.finished lines %d", len(fins))
	}
	for i, want := range [][2]string{{"error", "error"}, {"warn", "retry"}, {"error", "error"}, {"info", "ok"}} {
		if fins[i]["level"] != want[0] || fins[i]["outcome"] != want[1] {
			t.Errorf("line %d: %v", i, fins[i])
		}
	}
	if e := fins[0]["err"].(map[string]any); e["message"] != "store down for [email]" {
		t.Errorf("err %v", e)
	}
	if e := fins[2]["err"].(map[string]any); e["type"] != "panic" || e["stack"] == nil {
		t.Errorf("panic err %v", e)
	}
	var children int
	for _, s := range h.spans.GetSpans() {
		if s.Name != "process cleanup" {
			continue
		}
		if s.Parent.SpanID() == parent.SpanContext().SpanID() {
			children++
			v, _ := spanAttr(s, "error.type")
			if s.Status.Code != codes.Error || v.AsString() != "ses.throttled" {
				t.Errorf("failed job span %v %v", s.Status, v.String())
			}
		}
	}
	if children != 1 {
		t.Errorf("child-mode spans %d", children)
	}
	outcomes := map[string]bool{}
	for _, s := range h.metricPoints()["kb.job.duration"] {
		outcomes[attrMap(s)["kb.outcome"]] = true
	}
	if !outcomes["ok"] || !outcomes["error"] || len(outcomes) != 2 {
		t.Errorf("outcomes %v", outcomes)
	}
}

func TestRunCountsInRequestAndWithoutInit(t *testing.T) {
	h := setup(t)
	a := &acc{}
	_ = Run(withAcc(context.Background(), a), "inline", nil, func(context.Context) error { return nil })
	if a.jobsCount.Load() != 1 {
		t.Errorf("jobs_count %d", a.jobsCount.Load())
	}
	_ = h

	restore := install(nil) // the fallback: Run only calls fn
	defer restore()
	called := false
	if err := Run(context.Background(), JobSend, nil, func(context.Context) error { called = true; return nil }); err != nil || !called {
		t.Fatal("fn not called")
	}
}

func TestRecoverWritesOneCrashLineAndExits(t *testing.T) {
	h := setup(t)
	exited := make(chan int, 1)
	prev := exitProcess
	exitProcess = func(c int) { exited <- c }
	defer func() { exitProcess = prev }()
	Go(context.Background(), "sender", func(context.Context) { panic(fmt.Errorf("nil map in %s", "deliver")) })
	select {
	case code := <-exited:
		if code != 2 {
			t.Fatalf("exit code %d", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no exit")
	}
	ls := h.lines()
	if len(ls) != 1 || strings.Count(h.logs.String(), "\n") != 1 {
		t.Fatalf("want one line: %s", h.logs.String())
	}
	l := ls[0]
	e := l["err"].(map[string]any)
	if l["event"] != "process.crashed" || l["level"] != "error" || l["goroutine"] != "sender" || l["origin"] != "panic" ||
		e["type"] != "panic" || !strings.Contains(e["stack"].(string), "goroutine ") {
		t.Errorf("crash line: %v", l)
	}
}
