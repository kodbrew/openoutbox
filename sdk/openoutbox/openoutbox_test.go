package openoutbox_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/kodbrew/openoutbox/sdk/openoutbox"
	mailv1 "github.com/kodbrew/openoutbox/sdk/openoutbox/internal/gen/openoutbox/v1"
	"github.com/kodbrew/openoutbox/sdk/openoutbox/internal/gen/openoutbox/v1/mailv1connect"
)

type fake struct {
	mailv1connect.UnimplementedMailServiceHandler
	mu       sync.Mutex
	failures int // Unavailable answers before success
	keys     []string
	auth     []string
	err      error
}

func (f *fake) Send(_ context.Context, r *connect.Request[mailv1.SendRequest]) (*connect.Response[mailv1.SendResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keys = append(f.keys, r.Msg.IdempotencyKey)
	f.auth = append(f.auth, r.Header().Get("Authorization"))
	if f.err != nil {
		return nil, f.err
	}
	if f.failures > 0 {
		f.failures--
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("store unavailable"))
	}
	return connect.NewResponse(&mailv1.SendResponse{MessageId: "m1", Status: mailv1.Status_STATUS_QUEUED, Priority: mailv1.Priority_PRIORITY_CRITICAL}), nil
}

func client(t *testing.T, f *fake) *openoutbox.Client {
	mux := http.NewServeMux()
	mux.Handle(mailv1connect.NewMailServiceHandler(f))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return openoutbox.New(openoutbox.Config{APIKey: "oobs_test_x", BaseURL: srv.URL, RetryBase: time.Millisecond})
}

func msg() openoutbox.Message {
	return openoutbox.Message{From: openoutbox.Address{Email: "noreply@example.org"}, To: []openoutbox.Address{{Email: "a@example.com"}}, Subject: "s", Text: "t"}
}

func TestRetriesReuseKey(t *testing.T) {
	f := &fake{failures: 2}
	res, err := client(t, f).Send(context.Background(), msg())
	if err != nil || res.MessageID != "m1" || res.Status != "queued" || res.Priority != openoutbox.Critical {
		t.Fatalf("Send = %+v, %v", res, err)
	}
	if len(f.keys) != 3 || f.keys[0] == "" || f.keys[0] != f.keys[1] || f.keys[1] != f.keys[2] {
		t.Fatalf("keys = %v", f.keys)
	}
	if f.auth[0] != "Bearer oobs_test_x" {
		t.Fatalf("auth header = %q", f.auth[0])
	}
}

func TestGivesUpUnavailable(t *testing.T) {
	f := &fake{failures: 10}
	_, err := client(t, f).Send(context.Background(), msg())
	var e *openoutbox.Error
	if !errors.As(err, &e) || !e.Unavailable {
		t.Fatalf("err = %#v", err)
	}
	if len(f.keys) != 4 { // first + 3 retries
		t.Fatalf("attempts = %d", len(f.keys))
	}
}

func TestNoRetryOnRejection(t *testing.T) {
	f := &fake{err: connect.NewError(connect.CodePermissionDenied, errors.New("sender_not_allowed"))}
	_, err := client(t, f).Send(context.Background(), msg())
	var e *openoutbox.Error
	if !errors.As(err, &e) || e.Reason != "sender_not_allowed" || e.Unavailable {
		t.Fatalf("err = %#v", err)
	}
	if len(f.keys) != 1 {
		t.Fatalf("retried a rejection: %d attempts", len(f.keys))
	}
}

func TestOwnKeyKept(t *testing.T) {
	f := &fake{}
	m := msg()
	m.IdempotencyKey = "platform-evt-42"
	if _, err := client(t, f).Send(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	if f.keys[0] != "platform-evt-42" {
		t.Fatalf("key = %q", f.keys[0])
	}
}

func TestCallsTheCurrentServiceName(t *testing.T) {
	var path string
	mux := http.NewServeMux()
	p, h := mailv1connect.NewMailServiceHandler(&fake{})
	mux.Handle(p, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { path = r.URL.Path; h.ServeHTTP(w, r) }))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	c := openoutbox.New(openoutbox.Config{APIKey: "oobs_test_x", BaseURL: srv.URL, RetryBase: time.Millisecond})
	if _, err := c.Send(context.Background(), msg()); err != nil {
		t.Fatal(err)
	}
	if path != "/openoutbox.v1.MailService/Send" {
		t.Fatalf("path = %q", path)
	}
}

func (f *fake) GetSuppression(_ context.Context, r *connect.Request[mailv1.GetSuppressionRequest]) (*connect.Response[mailv1.GetSuppressionResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keys = append(f.keys, r.Msg.Address)
	if f.err != nil {
		return nil, f.err
	}
	return connect.NewResponse(&mailv1.GetSuppressionResponse{Suppressions: []*mailv1.Suppression{
		{SenderDomain: "acme.example", Reason: "bounce", CreatedAt: "2026-12-01T10:00:00Z"},
		{SenderDomain: "mail.acme.example", Reason: "transient", CreatedAt: "2026-12-10T10:00:00Z", ExpiresAt: "2026-12-17T10:00:00.5Z"},
	}}), nil
}

func TestGetSuppression(t *testing.T) {
	f := &fake{}
	got, err := client(t, f).GetSuppression(context.Background(), "veli@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if f.keys[0] != "veli@example.com" || len(got) != 2 {
		t.Fatalf("sent %v, got %+v", f.keys, got)
	}
	want0 := openoutbox.Suppression{SenderDomain: "acme.example", Reason: "bounce", CreatedAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)}
	if !got[0].CreatedAt.Equal(want0.CreatedAt) || got[0].SenderDomain != want0.SenderDomain || got[0].Reason != want0.Reason || !got[0].ExpiresAt.IsZero() {
		t.Fatalf("permanent = %+v", got[0])
	}
	if got[1].Reason != "transient" || !got[1].ExpiresAt.Equal(time.Date(2026, 12, 17, 10, 0, 0, 5e8, time.UTC)) {
		t.Fatalf("transient = %+v", got[1])
	}

	f = &fake{err: connect.NewError(connect.CodeInvalidArgument, errors.New("invalid_address"))}
	_, err = client(t, f).GetSuppression(context.Background(), "x")
	var e *openoutbox.Error
	if !errors.As(err, &e) || e.Reason != "invalid_address" || len(f.keys) != 1 {
		t.Fatalf("err = %#v, attempts %d", err, len(f.keys))
	}
}

func (f *fake) RemoveSuppression(_ context.Context, r *connect.Request[mailv1.RemoveSuppressionRequest]) (*connect.Response[mailv1.RemoveSuppressionResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keys = append(f.keys, r.Msg.Address)
	if f.err != nil {
		return nil, f.err
	}
	return connect.NewResponse(&mailv1.RemoveSuppressionResponse{Removed: 2}), nil
}

func TestRemoveSuppression(t *testing.T) {
	f := &fake{}
	n, err := client(t, f).RemoveSuppression(context.Background(), "veli@example.com")
	if err != nil || n != 2 || f.keys[0] != "veli@example.com" {
		t.Fatalf("n = %d, err = %v, sent %v", n, err, f.keys)
	}

	f = &fake{err: connect.NewError(connect.CodePermissionDenied, errors.New("live_token_required"))}
	_, err = client(t, f).RemoveSuppression(context.Background(), "veli@example.com")
	var e *openoutbox.Error
	if !errors.As(err, &e) || e.Reason != "live_token_required" || len(f.keys) != 1 {
		t.Fatalf("err = %#v, attempts %d", err, len(f.keys))
	}
}
