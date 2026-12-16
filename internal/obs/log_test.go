package obs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/otel/trace"
)

var (
	tsRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z$`)
	fpRe = regexp.MustCompile(`^[0-9a-f]{16}$`)
)

func TestLogLineFormat(t *testing.T) {
	var buf syncBuffer
	log := newLogger(&buf, slog.LevelDebug, "abc1234")
	tid, _ := trace.TraceIDFromHex("4bf92f3577b34da6a3ce929d0e0e4736")
	sid, _ := trace.SpanIDFromHex("00f067aa0ba902b7")
	ctx := trace.ContextWithSpanContext(context.Background(), trace.NewSpanContext(trace.SpanContextConfig{TraceID: tid, SpanID: sid}))

	log.DebugContext(ctx, "d", slog.String("event", "x.debug"), slog.Duration("retry_in", 1500*time.Millisecond),
		slog.Time("at", time.Date(2026, 12, 15, 10, 0, 0, 0, time.FixedZone("x", 3600))))
	log.Info("i\nwith\tbreak \"q\"", slog.String("msg", "dropped"), slog.String("level", "dropped"), slog.Float64("f", 0.5))
	log.Warn("w")
	log.Error("e")
	log.Log(context.Background(), slog.Level(12), "custom")
	log.Info("   ")

	out := buf.String()
	if n := strings.Count(out, "\n"); n != 6 {
		t.Fatalf("want 6 lines, got %d: %s", n, out)
	}
	if !strings.HasPrefix(out, `{"ts":"`) {
		t.Fatalf("ts is not first: %s", out)
	}
	ls := parseLines(t, out)
	for i, want := range []string{"debug", "info", "warn", "error", "error", "info"} {
		if ls[i]["level"] != want {
			t.Errorf("line %d level %v, want %s", i, ls[i]["level"], want)
		}
		if !tsRe.MatchString(ls[i]["ts"].(string)) {
			t.Errorf("ts %v", ls[i]["ts"])
		}
		if ls[i]["service_version"] != "abc1234" {
			t.Errorf("service_version %v", ls[i]["service_version"])
		}
	}
	if ls[0]["trace_id"] != "4bf92f3577b34da6a3ce929d0e0e4736" || ls[0]["span_id"] != "00f067aa0ba902b7" {
		t.Errorf("trace ids: %v", ls[0])
	}
	if _, ok := ls[1]["trace_id"]; ok {
		t.Errorf("trace_id without a span: %v", ls[1])
	}
	if ls[0]["retry_in"] != 1500.0 || ls[0]["at"] != "2026-12-15T09:00:00.000Z" {
		t.Errorf("duration / time: %v", ls[0])
	}
	if ls[1]["msg"] != "i\nwith\tbreak \"q\"" || ls[1]["f"] != 0.5 {
		t.Errorf("line 1: %v", ls[1])
	}
	if ls[5]["msg"] != "log" {
		t.Errorf("empty msg: %v", ls[5]["msg"])
	}
	for k := range ls[1] {
		if k == "kb_telemetry" {
			t.Error("kb_telemetry field written")
		}
	}

	buf = syncBuffer{}
	NewLogger(&buf, nil).Debug("hidden")
	if buf.String() != "" {
		t.Fatalf("debug written at info: %s", buf.String())
	}
}

func TestParseLevel(t *testing.T) {
	for in, want := range map[string]slog.Level{"": slog.LevelInfo, "DEBUG": slog.LevelDebug, " warn ": slog.LevelWarn,
		"warning": slog.LevelWarn, "error": slog.LevelError, "verbose": slog.LevelInfo} {
		if got := ParseLevel(in); got != want {
			t.Errorf("ParseLevel(%q) = %v", in, got)
		}
	}
}

func TestErrObject(t *testing.T) {
	var buf syncBuffer
	log := NewLogger(&buf, nil)
	opErr := &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
	log.Error("a", Err(fmt.Errorf("send: %w", opErr)))
	log.Error("b", Err(fmt.Errorf("query: %w", &pgconn.PgError{Code: "23505", Message: "duplicate key value"})))
	log.Error("c", Err(errors.Join(context.DeadlineExceeded, errors.New("x"))))
	log.Error("d", Err(newPanicError("boom\nsecond line ayse@example.com")))
	log.Error("e", slog.String("err", "plain text"))
	ls := parseLines(t, buf.String())

	for i, want := range []string{"*net.OpError", "*pgconn.PgError", "context.deadlineExceededError", "panic", "String"} {
		e := ls[i]["err"].(map[string]any)
		if e["type"] != want {
			t.Errorf("line %d err.type %v, want %s", i, e["type"], want)
		}
		if !fpRe.MatchString(e["fingerprint"].(string)) {
			t.Errorf("line %d fingerprint %v", i, e["fingerprint"])
		}
	}
	if e := ls[1]["err"].(map[string]any); e["code"] != "23505" {
		t.Errorf("code: %v", e)
	}
	e := ls[3]["err"].(map[string]any)
	stack, _ := e["stack"].(string)
	if !strings.Contains(stack, "goroutine ") || !strings.Contains(stack, "\n") || e["message"] != "boom\nsecond line [email]" {
		t.Errorf("panic err: %v", e)
	}
	if strings.Count(buf.String(), "\n") != 5 {
		t.Errorf("a stack broke a line: %s", buf.String())
	}
}

func TestFingerprintStable(t *testing.T) {
	a := fingerprint("*errors.errorString", "message 0b8f2c9e-6a1d-4f7e-9c3b-2d5e8a1f7b60 attempt 3 id 7f3a9c0e11", "")
	b := fingerprint("*errors.errorString", "message 1c9f3d0f-7b2e-4a8f-8d4c-3e6f9b2a8c71 attempt 12  id 0a1b2c3d4e5f", "")
	if a != b {
		t.Errorf("ids and numbers change the fingerprint: %s %s", a, b)
	}
	if a == fingerprint("*errors.errorString", "other message", "") || a == fingerprint("*other", "message x attempt 3", "") {
		t.Error("different errors share a fingerprint")
	}
	if fingerprint("panic", "x", "dispatch.(*Dispatcher).deliver") == fingerprint("panic", "x", "api.(*Server).Send") {
		t.Error("frame ignored")
	}
}

func TestAppFrame(t *testing.T) {
	stack := "goroutine 7 [running]:\nruntime/debug.Stack()\n\t/go/src/runtime/debug/stack.go:26 +0x5e\n" +
		"github.com/kodbrew/openoutbox/internal/obs.newPanicError({0x1, 0x2})\n\t/x/log.go:1 +0x1\npanic({0x10, 0x20})\n\t/go/src/runtime/panic.go:1\n" +
		"github.com/kodbrew/openoutbox/internal/dispatch.(*Dispatcher).deliver(0xc000)\n\t/x/dispatch.go:9 +0x2\n"
	if got := appFrame(stack); got != "dispatch.(*Dispatcher).deliver" {
		t.Fatalf("appFrame = %q", got)
	}
}
