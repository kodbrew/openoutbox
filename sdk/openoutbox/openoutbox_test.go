package openoutbox_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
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
	ua       []string
	last     *mailv1.SendRequest
	resp     *mailv1.SendResponse // answer to Send instead of the default
	badTime  bool                 // GetMessage answers with a time that does not parse
	err      error
	block    chan struct{} // when set, Send waits for it (or the request's end) before answering
}

func (f *fake) Send(ctx context.Context, r *connect.Request[mailv1.SendRequest]) (*connect.Response[mailv1.SendResponse], error) {
	f.mu.Lock()
	f.keys = append(f.keys, r.Msg.IdempotencyKey)
	f.auth = append(f.auth, r.Header().Get("Authorization"))
	f.ua = append(f.ua, r.Header().Get("User-Agent"))
	f.last = r.Msg
	block := f.block
	f.mu.Unlock()
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	if f.failures > 0 {
		f.failures--
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("store unavailable"))
	}
	if f.resp != nil {
		return connect.NewResponse(f.resp), nil
	}
	return connect.NewResponse(&mailv1.SendResponse{
		MessageId: "m1",
		Status:    mailv1.Status_STATUS_QUEUED,
		Priority:  mailv1.Priority_PRIORITY_CRITICAL,
	}), nil
}

func (f *fake) attempts() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.keys)
}

func serve(t *testing.T, h mailv1connect.MailServiceHandler) string {
	t.Helper()
	mux := http.NewServeMux()
	mux.Handle(mailv1connect.NewMailServiceHandler(h))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.URL
}

func newClient(t *testing.T, cfg openoutbox.Config) *openoutbox.Client {
	t.Helper()
	if cfg.APIKey == "" {
		cfg.APIKey = "oobs_test_x"
	}
	if cfg.RetryBase == 0 {
		cfg.RetryBase = time.Millisecond
	}
	c, err := openoutbox.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func client(t *testing.T, f *fake) *openoutbox.Client {
	return newClient(t, openoutbox.Config{BaseURL: serve(t, f)})
}

func msg() openoutbox.Message {
	return openoutbox.Message{
		From:    openoutbox.Address{Email: "noreply@example.org"},
		To:      []openoutbox.Address{{Email: "a@example.com"}},
		Subject: "s",
		Text:    "t",
	}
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
	if !errors.As(err, &e) || !e.Unavailable || e.Code != "unavailable" || e.Reason != "store unavailable" {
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
	c := newClient(t, openoutbox.Config{BaseURL: srv.URL})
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
	want0 := openoutbox.Suppression{
		SenderDomain: "acme.example",
		Reason:       "bounce",
		CreatedAt:    time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC),
	}
	if !got[0].CreatedAt.Equal(want0.CreatedAt) || got[0].SenderDomain != want0.SenderDomain ||
		got[0].Reason != want0.Reason || !got[0].ExpiresAt.IsZero() {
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

func (f *fake) GetIdentity(_ context.Context, r *connect.Request[mailv1.GetIdentityRequest]) (*connect.Response[mailv1.GetIdentityResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.auth = append(f.auth, r.Header().Get("Authorization"))
	if f.err != nil {
		return nil, f.err
	}
	return connect.NewResponse(&mailv1.GetIdentityResponse{
		App: &mailv1.App{Slug: "acme", Name: "Acme"}, Mode: "test", Scopes: []string{"read", "send"},
		DefaultFrom: &mailv1.DefaultFrom{Address: "no-reply@acme.example", Name: "Acme"},
		Senders: []*mailv1.IdentitySender{
			{Pattern: "*@acme.example", Domain: "acme.example", Status: mailv1.DomainStatus_DOMAIN_STATUS_READY, Sendable: true},
			{Pattern: "news@mail.acme.example", Domain: "mail.acme.example", Status: mailv1.DomainStatus_DOMAIN_STATUS_VERIFYING, Detail: "dkim_pending"},
			{Pattern: "x@new.example", Domain: "new.example", Detail: "domain_not_registered"},
		},
	}), nil
}

func TestGetIdentity(t *testing.T) {
	f := &fake{}
	got, err := client(t, f).GetIdentity(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if f.auth[0] != "Bearer oobs_test_x" {
		t.Fatalf("auth header = %q", f.auth[0])
	}
	want := openoutbox.Identity{
		App: openoutbox.App{Slug: "acme", Name: "Acme"}, Mode: "test", Scopes: []string{"read", "send"},
		DefaultFrom: &openoutbox.Address{Email: "no-reply@acme.example", Name: "Acme"},
		Senders: []openoutbox.IdentitySender{
			{Pattern: "*@acme.example", Domain: "acme.example", Status: "ready", Sendable: true},
			{Pattern: "news@mail.acme.example", Domain: "mail.acme.example", Status: "verifying", Detail: "dkim_pending"},
			{Pattern: "x@new.example", Domain: "new.example", Status: "", Detail: "domain_not_registered"},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("identity = %+v\nwant %+v", got, want)
	}

	f = &fake{err: connect.NewError(connect.CodePermissionDenied, errors.New("missing_scope_read"))}
	_, err = client(t, f).GetIdentity(context.Background())
	var e *openoutbox.Error
	if !errors.As(err, &e) || e.Reason != "missing_scope_read" || e.Unavailable || len(f.auth) != 1 {
		t.Fatalf("err = %#v, attempts %d", err, len(f.auth))
	}
}

// An application without a default From gets a nil DefaultFrom, and no senders is an empty list.
type bareIdentity struct{ fake }

func (b *bareIdentity) GetIdentity(context.Context, *connect.Request[mailv1.GetIdentityRequest]) (*connect.Response[mailv1.GetIdentityResponse], error) {
	return connect.NewResponse(&mailv1.GetIdentityResponse{App: &mailv1.App{Slug: "acme"}, Mode: "live", Scopes: []string{"read"}}), nil
}

func TestGetIdentityWithoutDefaultFrom(t *testing.T) {
	c := newClient(t, openoutbox.Config{APIKey: "oobs_live_x", BaseURL: serve(t, &bareIdentity{})})
	got, err := c.GetIdentity(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got.DefaultFrom != nil || got.Senders == nil || len(got.Senders) != 0 || got.Mode != "live" {
		t.Fatalf("identity = %+v", got)
	}
}

func TestHeadersBypassSuppressionAndUserAgent(t *testing.T) {
	f := &fake{}
	m := msg()
	m.Priority = openoutbox.Critical
	m.BypassSuppression = true
	m.Headers = map[string]string{
		"List-Unsubscribe":      "<https://globex.example/u/1>",
		"List-Unsubscribe-Post": "List-Unsubscribe=One-Click",
	}
	if _, err := client(t, f).Send(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	if !f.last.BypassSuppression || !reflect.DeepEqual(f.last.Headers, m.Headers) {
		t.Fatalf("request = %+v", f.last)
	}
	if f.ua[0] != "openoutbox-go/"+openoutbox.Version {
		t.Fatalf("User-Agent = %q", f.ua[0])
	}
}

func (f *fake) GetMessage(_ context.Context, r *connect.Request[mailv1.GetMessageRequest]) (*connect.Response[mailv1.GetMessageResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keys = append(f.keys, r.Msg.MessageId)
	if f.err != nil {
		return nil, f.err
	}
	if f.badTime {
		return connect.NewResponse(&mailv1.GetMessageResponse{Message: &mailv1.Message{MessageId: "m1", CreatedAt: "yesterday"}}), nil
	}
	return connect.NewResponse(&mailv1.GetMessageResponse{Message: &mailv1.Message{
		MessageId:       r.Msg.MessageId,
		Status:          mailv1.Status_STATUS_DELIVERED,
		Priority:        mailv1.Priority_PRIORITY_CRITICAL,
		From:            "no-reply@acme.example",
		RecipientDomain: "example.com",
		Tags:            map[string]string{"kind": "reset"},
		CreatedAt:       "2026-12-01T10:00:00Z",
		SentAt:          "2026-12-01T10:00:01Z",
		SesMessageId:    "ses-1",
		Events: []*mailv1.Event{
			{EventId: "7", MessageId: r.Msg.MessageId, Type: "delivered", OccurredAt: "2026-12-01T10:00:02Z"},
		},
	}}), nil
}

func TestGetMessage(t *testing.T) {
	f := &fake{}
	got, err := client(t, f).GetMessage(context.Background(), "m1")
	if err != nil {
		t.Fatal(err)
	}
	want := openoutbox.MessageInfo{
		MessageID:       "m1",
		Status:          "delivered",
		Priority:        openoutbox.Critical,
		From:            "no-reply@acme.example",
		RecipientDomain: "example.com",
		Tags:            map[string]string{"kind": "reset"},
		CreatedAt:       time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC),
		SentAt:          time.Date(2026, 12, 1, 10, 0, 1, 0, time.UTC),
		SESMessageID:    "ses-1",
		Events: []openoutbox.Event{{
			EventID:    "7",
			MessageID:  "m1",
			Type:       "delivered",
			OccurredAt: time.Date(2026, 12, 1, 10, 0, 2, 0, time.UTC),
		}},
	}
	if !reflect.DeepEqual(got, want) || f.keys[0] != "m1" {
		t.Fatalf("message = %+v\nwant %+v", got, want)
	}

	f = &fake{err: connect.NewError(connect.CodeNotFound, errors.New("message_not_found"))}
	_, err = client(t, f).GetMessage(context.Background(), "nope")
	var e *openoutbox.Error
	if !errors.As(err, &e) || e.Code != "not_found" || e.Reason != "message_not_found" || e.Unavailable || len(f.keys) != 1 {
		t.Fatalf("err = %#v, attempts %d", err, len(f.keys))
	}
}

func (f *fake) ListEvents(_ context.Context, r *connect.Request[mailv1.ListEventsRequest]) (*connect.Response[mailv1.ListEventsResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keys = append(f.keys, fmt.Sprintf("%s/%d", r.Msg.After, r.Msg.Limit))
	if f.err != nil {
		return nil, f.err
	}
	if r.Msg.After == "43" {
		return connect.NewResponse(&mailv1.ListEventsResponse{}), nil // nothing new
	}
	return connect.NewResponse(&mailv1.ListEventsResponse{
		Events: []*mailv1.Event{
			{EventId: "42", MessageId: "m", Type: "bounced", Detail: "bounce_type=Permanent", OccurredAt: "2026-12-01T10:00:00Z"},
			{EventId: "43", MessageId: "m", Type: "delivered", OccurredAt: "2026-12-01T10:00:00.5Z"},
		},
		NextCursor: "43",
	}), nil
}

func TestListEvents(t *testing.T) {
	f := &fake{}
	c := client(t, f)
	page, err := c.ListEvents(context.Background(), "41", 100)
	if err != nil {
		t.Fatal(err)
	}
	want := openoutbox.EventPage{
		Events: []openoutbox.Event{
			{EventID: "42", MessageID: "m", Type: "bounced", Detail: "bounce_type=Permanent",
				OccurredAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)},
			{EventID: "43", MessageID: "m", Type: "delivered", OccurredAt: time.Date(2026, 12, 1, 10, 0, 0, 5e8, time.UTC)},
		},
		NextCursor: "43",
	}
	if !reflect.DeepEqual(page, want) || f.keys[0] != "41/100" {
		t.Fatalf("page = %+v\nwant %+v (sent %v)", page, want, f.keys)
	}
	page, err = c.ListEvents(context.Background(), "43", 10)
	if err != nil || len(page.Events) != 0 || page.Events == nil || page.NextCursor != "43" {
		t.Fatalf("empty page = %+v, %v", page, err)
	}
}

func TestConfigNeverPrintsTheAPIKey(t *testing.T) {
	const secret = "oobs_live_s3cr3t" // short: not a real secret, and gitleaks leaves it alone
	cfg := openoutbox.Config{APIKey: secret, BaseURL: "https://mail.example.com"}
	c, err := openoutbox.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, verb := range []string{"%v", "%+v", "%#v", "%s"} {
		for name, v := range map[string]any{"Config": cfg, "*Config": &cfg, "*Client": c, "Client": *c} {
			out := fmt.Sprintf(verb, v)
			if strings.Contains(out, "s3cr3t") {
				t.Errorf("%s of %s prints the key: %s", verb, name, out)
			}
		}
	}
	if out := fmt.Sprintf("%+v", cfg); !strings.Contains(out, "[redacted]") || !strings.Contains(out, "mail.example.com") {
		t.Errorf("%%+v = %s", out)
	}
}

func TestNewChecksTheAPIKey(t *testing.T) {
	for _, key := range []string{"", "kbs_live_nope", "oobk_live_0000"} {
		_, err := openoutbox.New(openoutbox.Config{APIKey: key, BaseURL: "https://mail.example.com"})
		var e *openoutbox.Error
		if !errors.As(err, &e) || e.Code != "invalid_argument" || e.Reason != "api_key_format" {
			t.Errorf("key %q: err = %v", key, err)
		}
	}
	for _, key := range []string{"oobs_live_x", "oobs_test_x", "kbms_live_x", "kbms_test_x"} {
		if _, err := openoutbox.New(openoutbox.Config{APIKey: key, BaseURL: "https://mail.example.com"}); err != nil {
			t.Errorf("key %q: %v", key, err)
		}
	}
}

func TestBaseURLMustUseHTTPS(t *testing.T) {
	cases := []struct {
		url    string
		allow  bool
		reason string // "" when accepted
	}{
		{"https://mail.example.com", false, ""},
		{"http://localhost:8080", false, ""},
		{"http://127.0.0.1:8080", false, ""},
		{"http://[::1]:8080", false, ""},
		{"http://openoutbox:8080", true, ""},
		{"http://openoutbox:8080", false, "insecure_base_url"},
		{"http://mail.example.com", false, "insecure_base_url"},
		{"", false, "base_url_format"},
		{"mail.example.com", false, "base_url_format"},
		{"ftp://mail.example.com", false, "base_url_format"},
	}
	for _, tc := range cases {
		_, err := openoutbox.New(openoutbox.Config{APIKey: "oobs_test_x", BaseURL: tc.url, AllowInsecureHTTP: tc.allow})
		if tc.reason == "" {
			if err != nil {
				t.Errorf("%q (allow %v): %v", tc.url, tc.allow, err)
			}
			continue
		}
		var e *openoutbox.Error
		if !errors.As(err, &e) || e.Code != "invalid_argument" || e.Reason != tc.reason {
			t.Errorf("%q (allow %v): err = %v", tc.url, tc.allow, err)
			continue
		}
		if tc.reason == "insecure_base_url" && !strings.Contains(err.Error(), "AllowInsecureHTTP: true") {
			t.Errorf("the message does not say how to opt in: %v", err)
		}
	}
}

func TestRetriesConfig(t *testing.T) {
	f := &fake{failures: 10}
	_, err := newClient(t, openoutbox.Config{BaseURL: serve(t, f), DisableRetries: true}).Send(context.Background(), msg())
	var e *openoutbox.Error
	if !errors.As(err, &e) || !e.Unavailable || f.attempts() != 1 {
		t.Fatalf("DisableRetries: err = %v, attempts %d", err, f.attempts())
	}

	f = &fake{failures: 10}
	_, _ = newClient(t, openoutbox.Config{BaseURL: serve(t, f), Retries: 1}).Send(context.Background(), msg())
	if f.attempts() != 2 {
		t.Fatalf("Retries 1: attempts %d", f.attempts())
	}

	_, err = openoutbox.New(openoutbox.Config{APIKey: "oobs_test_x", BaseURL: "https://mail.example.com", Retries: -1})
	if !errors.As(err, &e) || e.Reason != "invalid_config" {
		t.Fatalf("Retries -1: err = %v", err)
	}
}

func TestNetworkErrorIsUnreachable(t *testing.T) {
	c := newClient(t, openoutbox.Config{BaseURL: "http://127.0.0.1:1", Retries: 1})
	_, err := c.Send(context.Background(), msg())
	var e *openoutbox.Error
	if !errors.As(err, &e) || e.Code != "unavailable" || e.Reason != "unreachable" || !e.Unavailable {
		t.Fatalf("err = %#v", err)
	}
}

func TestHTTPClientTimeoutIsTimeout(t *testing.T) {
	f := &fake{block: make(chan struct{})}
	defer close(f.block)
	c := newClient(t, openoutbox.Config{
		BaseURL:    serve(t, f),
		HTTPClient: &http.Client{Timeout: 50 * time.Millisecond},
		Retries:    1,
	})
	_, err := c.Send(context.Background(), msg())
	var e *openoutbox.Error
	if !errors.As(err, &e) || e.Code != "deadline_exceeded" || e.Reason != "timeout" || !e.Unavailable {
		t.Fatalf("err = %#v", err)
	}
	if f.attempts() != 2 {
		t.Fatalf("attempts = %d", f.attempts())
	}
}

func TestCallerCancelIsCanceledAndNotRetried(t *testing.T) {
	// Canceled while the request is in flight.
	f := &fake{block: make(chan struct{})}
	defer close(f.block)
	c := client(t, f)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for f.attempts() == 0 {
			time.Sleep(time.Millisecond)
		}
		cancel()
	}()
	_, err := c.Send(ctx, msg())
	var e *openoutbox.Error
	if !errors.As(err, &e) || e.Code != "canceled" || e.Reason != "canceled" || e.Unavailable ||
		!errors.Is(err, context.Canceled) {
		t.Fatalf("in flight: err = %#v", err)
	}
	if f.attempts() != 1 {
		t.Fatalf("in flight: attempts = %d", f.attempts())
	}

	// The caller's deadline passes during the backoff before a retry.
	f2 := &fake{failures: 10}
	c2 := newClient(t, openoutbox.Config{BaseURL: serve(t, f2), RetryBase: time.Hour})
	ctx2, cancel2 := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel2()
	_, err = c2.Send(ctx2, msg())
	if !errors.As(err, &e) || e.Code != "canceled" || e.Reason != "deadline_exceeded" || e.Unavailable ||
		!errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("backoff: err = %#v", err)
	}
	if f2.attempts() != 1 {
		t.Fatalf("backoff: attempts = %d", f2.attempts())
	}
}

func TestListEventsKeepsTheCursorOnError(t *testing.T) {
	f := &fake{err: connect.NewError(connect.CodePermissionDenied, errors.New("missing_scope_read"))}
	page, err := client(t, f).ListEvents(context.Background(), "41", 100)
	if err == nil || page.NextCursor != "41" || len(page.Events) != 0 {
		t.Fatalf("page = %+v, err = %v", page, err)
	}
}

func TestSendWithoutMessageIDIsInvalidResponse(t *testing.T) {
	f := &fake{resp: &mailv1.SendResponse{Status: mailv1.Status_STATUS_QUEUED}}
	_, err := client(t, f).Send(context.Background(), msg())
	var e *openoutbox.Error
	if !errors.As(err, &e) || e.Code != "internal" || e.Reason != "invalid_response" || e.Unavailable || f.attempts() != 1 {
		t.Fatalf("err = %#v, attempts %d", err, f.attempts())
	}
}

func TestStatusZeroIsQueuedAndUnknownIsUnknown(t *testing.T) {
	f := &fake{resp: &mailv1.SendResponse{MessageId: "m1"}}
	res, err := client(t, f).Send(context.Background(), msg())
	if err != nil || res.Status != "queued" {
		t.Fatalf("zero status: %+v, %v", res, err)
	}
	f = &fake{resp: &mailv1.SendResponse{MessageId: "m1", Status: mailv1.Status(99)}}
	res, err = client(t, f).Send(context.Background(), msg())
	if err != nil || res.Status != "unknown" {
		t.Fatalf("unknown status: %+v, %v", res, err)
	}
}

func TestATimeThatDoesNotParseIsInvalidResponse(t *testing.T) {
	f := &fake{badTime: true}
	_, err := client(t, f).GetMessage(context.Background(), "m1")
	var e *openoutbox.Error
	if !errors.As(err, &e) || e.Code != "internal" || e.Reason != "invalid_response" || f.attempts() != 1 {
		t.Fatalf("err = %#v, attempts %d", err, f.attempts())
	}
}

func TestConfigKeepsTheAPIKeyOutOfJSONAndSlog(t *testing.T) {
	cfg := openoutbox.Config{APIKey: "oobs_live_s3cr3t", BaseURL: "https://mail.example.com"}
	b, err := json.Marshal(cfg)
	if err != nil || bytes.Contains(b, []byte("s3cr3t")) {
		t.Errorf("json = %s, %v", b, err)
	}
	var buf bytes.Buffer
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("config", "cfg", cfg)
	slog.New(slog.NewTextHandler(&buf, nil)).Info("config", "cfg", cfg)
	if out := buf.String(); strings.Contains(out, "s3cr3t") || !strings.Contains(out, "[redacted]") {
		t.Errorf("slog = %s", out)
	}
	// An exported field of another struct is formatted with Config's own methods. (fmt cannot call methods on an
	// unexported field, so a Config in an unexported field is printed raw; the APIKey doc says so.)
	wrapper := struct{ Mail openoutbox.Config }{cfg}
	for _, verb := range []string{"%v", "%+v", "%#v"} {
		if out := fmt.Sprintf(verb, wrapper); strings.Contains(out, "s3cr3t") {
			t.Errorf("%s of a struct holding Config prints the key: %s", verb, out)
		}
	}
}

func TestErrorsDoNotEchoUserinfo(t *testing.T) {
	for _, u := range []string{"http://user:pa55@openoutbox:8080", "ftp://user:pa55@mail.example.com"} {
		_, err := openoutbox.New(openoutbox.Config{APIKey: "oobs_test_x", BaseURL: u})
		if err == nil || strings.Contains(err.Error(), "pa55") || strings.Contains(err.Error(), "user") {
			t.Errorf("%s: err = %v", u, err)
		}
	}
}

// redirector answers every request with status and Location, and counts the requests.
func redirector(t *testing.T, status int, location string, tlsServer bool) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	n := new(atomic.Int32)
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		http.Redirect(w, r, location+r.URL.Path, status)
	})
	var srv *httptest.Server
	if tlsServer {
		srv = httptest.NewTLSServer(h)
	} else {
		srv = httptest.NewServer(h)
	}
	t.Cleanup(srv.Close)
	return srv, n
}

func TestRedirectsAreNeverFollowed(t *testing.T) {
	f := &fake{}
	target := serve(t, f) // a working service: it must never be called
	cases := []struct {
		name     string
		status   int
		location string
		tls      bool
	}{
		{"https to http, 307", http.StatusTemporaryRedirect, target, true},
		{"302", http.StatusFound, target, false},
		{"subdomain, 308", http.StatusPermanentRedirect, "http://api.localhost:1", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, hits := redirector(t, tc.status, tc.location, tc.tls)
			cfg := openoutbox.Config{BaseURL: srv.URL}
			if tc.tls {
				cfg.HTTPClient = srv.Client()
			}
			_, err := newClient(t, cfg).Send(context.Background(), msg())
			want := fmt.Sprintf("http_%d", tc.status)
			var e *openoutbox.Error
			if !errors.As(err, &e) || e.Code != want || e.Reason != want || e.Unavailable {
				t.Fatalf("err = %#v", err)
			}
			if hits.Load() != 1 || f.attempts() != 0 {
				t.Fatalf("redirector hits %d, target hits %d", hits.Load(), f.attempts())
			}
			if tc.tls && srv.Client().CheckRedirect != nil {
				t.Fatal("New changed the caller's http.Client")
			}
		})
	}
}
