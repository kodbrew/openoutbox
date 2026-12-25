package api_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	mailv1 "github.com/kodbrew/openoutbox/gen/openoutbox/v1"
	"github.com/kodbrew/openoutbox/gen/openoutbox/v1/mailv1connect"
	"github.com/kodbrew/openoutbox/internal/api"
	"github.com/kodbrew/openoutbox/internal/obs"
	"github.com/kodbrew/openoutbox/internal/store"
	"github.com/kodbrew/openoutbox/internal/testdb"
	"github.com/kodbrew/openoutbox/internal/token"
)

type env struct {
	st     *store.Store
	url    string
	secret map[string]string // name → secret
}

func discard() *slog.Logger { return slog.New(slog.NewJSONHandler(io.Discard, nil)) }

func newEnv(t *testing.T) *env { return newEnvLog(t, discard()) }

func newEnvLog(t *testing.T, log *slog.Logger) *env {
	t.Helper()
	ctx := context.Background()
	st := store.New(testdb.New(t), []byte("test-pepper-test-pepper-test-pep"))
	e := &env{st: st, secret: map[string]string{}}
	mk := func(name string, a store.App, mode token.Mode, scopes []string, rules ...string) store.App {
		app, err := st.AppBySlug(ctx, a.Slug)
		if err != nil {
			if app, err = st.CreateApp(ctx, a); err != nil {
				t.Fatal(err)
			}
		}
		for _, r := range rules {
			if err := st.AddSenderRule(ctx, app.ID, r); err != nil {
				t.Fatal(err)
			}
		}
		_, sec, err := st.CreateToken(ctx, app.ID, mode, scopes, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		e.secret[name] = sec
		return app
	}
	auth := mk("sso", store.App{Slug: "sso", Name: "SSO", MaxPriority: 1, DefaultPriority: 1}, token.Live, []string{"send", "read"}, "noreply@example.org")
	if err := st.ReserveSender(ctx, auth.ID, "noreply@example.org"); err != nil {
		t.Fatal(err)
	}
	mk("acme", store.App{Slug: "acme", Name: "Acme", HourlyLimit: 3}, token.Live, nil)
	mk("platform", store.App{Slug: "platform", Name: "Platform", ActsFor: []string{"acme"}}, token.Live, []string{"send", "read"}, "*@acme.example")
	mk("platform-test", store.App{Slug: "platform"}, token.Test, nil)
	mk("globex", store.App{Slug: "globex", Name: "Globex", MaxPriority: 2, DefaultPriority: 3}, token.Live, []string{"send"}, "*@globex.example", "noreply@example.org")
	for _, d := range []string{"example.org", "acme.example", "globex.example"} {
		if err := st.SetDomainStatus(ctx, d, "ready", ""); err != nil {
			t.Fatal(err)
		}
	}
	mux := http.NewServeMux()
	api.Mount(mux, &api.Server{Store: st, Log: log, TestAllow: api.TestAllow("mailtest@example.org")})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	e.url = srv.URL
	return e
}

func (e *env) client(name string) mailv1connect.MailServiceClient {
	sec := e.secret[name]
	return mailv1connect.NewMailServiceClient(http.DefaultClient, e.url, connect.WithInterceptors(connect.UnaryInterceptorFunc(
		func(next connect.UnaryFunc) connect.UnaryFunc {
			return func(ctx context.Context, r connect.AnyRequest) (connect.AnyResponse, error) {
				if sec != "" {
					r.Header().Set("Authorization", "Bearer "+sec)
				}
				return next(ctx, r)
			}
		})))
}

func send(key, from string, to ...string) *mailv1.SendRequest {
	var addrs []*mailv1.Address
	for _, a := range to {
		addrs = append(addrs, &mailv1.Address{Email: a})
	}
	return &mailv1.SendRequest{IdempotencyKey: key, From: &mailv1.Address{Email: from, Name: "Acme"}, To: addrs, Subject: "Şifre sıfırlama", Text: "merhaba"}
}

func codeReason(err error) (connect.Code, string) {
	var ce *connect.Error
	if errors.As(err, &ce) {
		return ce.Code(), ce.Message()
	}
	return 0, ""
}

func TestSendAndRead(t *testing.T) {
	e := newEnv(t)
	c := e.client("sso")
	ctx := context.Background()
	res, err := c.Send(ctx, connect.NewRequest(send("k1", "noreply@example.org", "veli@example.com")))
	if err != nil {
		t.Fatal(err)
	}
	if res.Msg.Status != mailv1.Status_STATUS_QUEUED || res.Msg.Priority != mailv1.Priority_PRIORITY_CRITICAL {
		t.Fatalf("send = %+v", res.Msg)
	}
	again, err := c.Send(ctx, connect.NewRequest(send("k1", "noreply@example.org", "veli@example.com")))
	if err != nil || again.Msg.MessageId != res.Msg.MessageId {
		t.Fatalf("idempotent repeat = %v, %v", again, err)
	}
	if _, err := c.Send(ctx, connect.NewRequest(send("k1", "noreply@example.org", "other@example.com"))); err == nil {
		t.Fatal("reused key with another body accepted")
	} else if code, r := codeReason(err); code != connect.CodeAlreadyExists || r != "idempotency_key_reused" {
		t.Fatalf("reused key: %v %s", code, r)
	}

	got, err := c.GetMessage(ctx, connect.NewRequest(&mailv1.GetMessageRequest{MessageId: res.Msg.MessageId}))
	if err != nil {
		t.Fatal(err)
	}
	if got.Msg.Message.RecipientDomain != "example.com" || len(got.Msg.Message.Events) != 1 || got.Msg.Message.OnBehalfOf != "" {
		t.Fatalf("get = %+v", got.Msg.Message)
	}
	evs, err := c.ListEvents(ctx, connect.NewRequest(&mailv1.ListEventsRequest{}))
	if err != nil || len(evs.Msg.Events) != 1 || evs.Msg.NextCursor != evs.Msg.Events[0].EventId {
		t.Fatalf("events = %+v, %v", evs, err)
	}
	// Another application cannot read it.
	if _, err := e.client("platform").GetMessage(ctx, connect.NewRequest(&mailv1.GetMessageRequest{MessageId: res.Msg.MessageId})); err == nil {
		t.Fatal("another application read the message")
	}
}

func TestAuthErrors(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if _, err := e.client("nobody").Send(ctx, connect.NewRequest(send("k", "noreply@example.org", "a@example.com"))); err == nil {
		t.Fatal("no token accepted")
	} else if code, r := codeReason(err); code != connect.CodeUnauthenticated || r != "missing_token" {
		t.Fatalf("%v %s", code, r)
	}
	e.secret["bad"] = "oobs_live_" + strings.Repeat("A", 43)
	if _, err := e.client("bad").Send(ctx, connect.NewRequest(send("k", "noreply@example.org", "a@example.com"))); err == nil {
		t.Fatal("unknown token accepted")
	} else if code, _ := codeReason(err); code != connect.CodeUnauthenticated {
		t.Fatalf("unknown token: %v", code)
	}
	// globex's token has no read scope.
	if _, err := e.client("globex").ListEvents(ctx, connect.NewRequest(&mailv1.ListEventsRequest{})); err == nil {
		t.Fatal("read without scope")
	} else if code, _ := codeReason(err); code != connect.CodePermissionDenied {
		t.Fatalf("missing scope: %v", code)
	}
}

func TestSenderRules(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	cases := []struct {
		client, from, reason string
	}{
		{"globex", "noreply@example.org", "sender_reserved"}, // in its rules, but reserved for sso
		{"acme", "no-reply@acme.example", "sender_not_allowed"},
		{"platform", "billing@globex.example", "sender_not_allowed"},
	}
	for i, c := range cases {
		_, err := e.client(c.client).Send(ctx, connect.NewRequest(send("r"+string(rune('a'+i)), c.from, "a@example.com")))
		if _, r := codeReason(err); r != c.reason {
			t.Errorf("%s from %s: %v, want %s", c.client, c.from, err, c.reason)
		}
	}
	// A rule on a domain that is not ready.
	if err := e.st.SetDomainStatus(ctx, "globex.example", "broken", "dkim missing"); err != nil {
		t.Fatal(err)
	}
	_, err := e.client("globex").Send(ctx, connect.NewRequest(send("nr", "info@globex.example", "a@example.com")))
	if code, r := codeReason(err); code != connect.CodeFailedPrecondition || r != "domain_not_ready" {
		t.Fatalf("not ready: %v %s", code, r)
	}
}

func TestPriorityCeilingAndOnBehalfOf(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	req := send("p1", "info@globex.example", "a@example.com")
	req.Priority = mailv1.Priority_PRIORITY_CRITICAL
	res, err := e.client("globex").Send(ctx, connect.NewRequest(req))
	if err != nil || res.Msg.Priority != mailv1.Priority_PRIORITY_TRANSACTIONAL {
		t.Fatalf("ceiling: %+v %v", res, err)
	}
	req = send("p2", "no-reply@acme.example", "veli@example.com")
	req.OnBehalfOf = "acme"
	res, err = e.client("platform").Send(ctx, connect.NewRequest(req))
	if err != nil {
		t.Fatal(err)
	}
	got, _ := e.client("platform").GetMessage(ctx, connect.NewRequest(&mailv1.GetMessageRequest{MessageId: res.Msg.MessageId}))
	if got.Msg.Message.OnBehalfOf != "acme" {
		t.Fatalf("on_behalf_of = %q", got.Msg.Message.OnBehalfOf)
	}
	req = send("p3", "no-reply@acme.example", "veli@example.com")
	req.OnBehalfOf = "globex"
	if _, err := e.client("platform").Send(ctx, connect.NewRequest(req)); err == nil {
		t.Fatal("on behalf of an application not in acts_for")
	} else if _, r := codeReason(err); r != "on_behalf_of_not_allowed" {
		t.Fatalf("reason %s", r)
	}
}

func TestOwnerHourlyLimitCountsOnBehalf(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		req := send("h"+string(rune('a'+i)), "no-reply@acme.example", "veli@example.com")
		req.OnBehalfOf = "acme"
		if _, err := e.client("platform").Send(ctx, connect.NewRequest(req)); err != nil {
			t.Fatal(err)
		}
	}
	req := send("hz", "no-reply@acme.example", "veli@example.com")
	req.OnBehalfOf = "acme"
	_, err := e.client("platform").Send(ctx, connect.NewRequest(req))
	if code, r := codeReason(err); code != connect.CodeResourceExhausted || r != "hourly_limit" {
		t.Fatalf("fourth for acme (limit 3): %v %s", code, r)
	}
}

func TestTestMode(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	c := e.client("platform-test")
	res, err := c.Send(ctx, connect.NewRequest(send("t1", "no-reply@acme.example", "veli@example.com")))
	if err != nil || res.Msg.Status != mailv1.Status_STATUS_TEST {
		t.Fatalf("test token to a real address: %+v %v", res, err)
	}
	res, err = c.Send(ctx, connect.NewRequest(send("t2", "no-reply@acme.example", "mailtest@example.org")))
	if err != nil || res.Msg.Status != mailv1.Status_STATUS_QUEUED {
		t.Fatalf("test token to the allowlist: %+v %v", res, err)
	}
	res, err = c.Send(ctx, connect.NewRequest(send("t3", "no-reply@acme.example", "mailtest@example.org", "veli@example.com")))
	if err != nil || res.Msg.Status != mailv1.Status_STATUS_TEST {
		t.Fatalf("mixed recipients must only be recorded: %+v %v", res, err)
	}
}

func TestValidation(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	c := e.client("sso")
	base := func() *mailv1.SendRequest { return send("v", "noreply@example.org", "a@example.com") }
	cases := map[string]func(*mailv1.SendRequest){
		"invalid_idempotency_key": func(r *mailv1.SendRequest) { r.IdempotencyKey = "" },
		"invalid_from":            func(r *mailv1.SendRequest) { r.From.Email = "Name <noreply@example.org>" },
		"invalid_from_name":       func(r *mailv1.SendRequest) { r.From.Name = "a\r\nBcc: x@evil.test" },
		"invalid_recipient_count": func(r *mailv1.SendRequest) { r.To = nil },
		"invalid_to":              func(r *mailv1.SendRequest) { r.To[0].Email = "x" },
		"invalid_subject":         func(r *mailv1.SendRequest) { r.Subject = "a\nb" },
		"missing_body":            func(r *mailv1.SendRequest) { r.Text = "" },
		"invalid_attachment": func(r *mailv1.SendRequest) {
			r.Attachments = []*mailv1.Attachment{{Filename: "../a.pdf", ContentType: "application/pdf"}}
		},
		"invalid_tag": func(r *mailv1.SendRequest) { r.Tags = map[string]string{"Bad Key": "v"} },
	}
	for _, ct := range []string{"text/html; name=x", "text/html; charset=utf-8; format=flowed", "text/html; charset=\"a b\"", "Text"} {
		r := base()
		r.Attachments = []*mailv1.Attachment{{Filename: "a.html", ContentType: ct}}
		if _, err := c.Send(ctx, connect.NewRequest(r)); err == nil {
			t.Errorf("content type %q accepted", ct)
		}
	}
	ok := base()
	ok.IdempotencyKey = "charset-ok"
	ok.Attachments = []*mailv1.Attachment{{Filename: "fatura.html", ContentType: "text/html; charset=UTF-8", Content: []byte("<p>Şükran</p>")}}
	if _, err := c.Send(ctx, connect.NewRequest(ok)); err != nil {
		t.Errorf("text/html; charset=UTF-8 refused: %v", err)
	}
	for want, mut := range cases {
		r := base()
		mut(r)
		_, err := c.Send(ctx, connect.NewRequest(r))
		if code, got := codeReason(err); code != connect.CodeInvalidArgument || got != want {
			t.Errorf("%s: got %v %s", want, code, got)
		}
	}
}

func TestRequestSizeCap(t *testing.T) {
	e := newEnv(t)
	r := send("big", "noreply@example.org", "a@example.com")
	r.Attachments = []*mailv1.Attachment{{Filename: "a.bin", ContentType: "application/octet-stream", Content: make([]byte, api.MaxRequestBytes+1)}}
	_, err := e.client("sso").Send(context.Background(), connect.NewRequest(r))
	if code, _ := codeReason(err); code != connect.CodeResourceExhausted {
		t.Fatalf("oversized request: %v", err)
	}
}

func TestLogsCarryNoPersonalData(t *testing.T) {
	var buf bytes.Buffer
	e := newEnvLog(t, obs.NewLogger(&buf, slog.LevelDebug))
	if _, err := e.client("sso").Send(context.Background(), connect.NewRequest(send("pii", "noreply@example.org", "veli.ozel@example.com"))); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if !strings.Contains(out, `"event":"message.queued"`) || !strings.Contains(out, `"rcpt_domain":"example.com"`) {
		t.Fatalf("queued line missing: %s", out)
	}
	for _, leak := range []string{"veli.ozel", "Şifre", e.secret["sso"]} {
		if strings.Contains(out, leak) {
			t.Fatalf("log contains %q: %s", leak, out)
		}
	}
}

func TestHeadersBypassAndUnsuppress(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	c := e.client("sso")

	r := send("h1", "noreply@example.org", "a@example.com")
	r.Headers = map[string]string{"list-unsubscribe": "<https://example.org/u/x>", "List-Unsubscribe-Post": "List-Unsubscribe=One-Click"}
	res, err := c.Send(ctx, connect.NewRequest(r))
	if err != nil {
		t.Fatal(err)
	}
	app, _ := e.st.AppBySlug(ctx, "sso")
	o, err := testdb.ClaimNext(ctx, e.st, 1, app.ID)
	if err != nil || o.ID.String() != res.Msg.MessageId || o.Headers["List-Unsubscribe"] != "<https://example.org/u/x>" {
		t.Fatalf("headers stored = %+v %v", o.Headers, err)
	}
	for name, bad := range map[string]map[string]string{
		"not allowed":     {"Bcc": "x@evil.test"},
		"line break":      {"List-Id": "a\r\nBcc: x@evil.test"},
		"wrong one-click": {"List-Unsubscribe-Post": "yes"},
	} {
		r := send("hb-"+name, "noreply@example.org", "a@example.com")
		r.Headers = bad
		if _, err := c.Send(ctx, connect.NewRequest(r)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}

	// A suppressed recipient: critical with bypass goes out, without bypass it is suppressed.
	if err := e.st.Suppress(ctx, "kotu@example.com", "example.org", "bounce", nil); err != nil {
		t.Fatal(err)
	}
	plain, _ := c.Send(ctx, connect.NewRequest(send("s1", "noreply@example.org", "kotu@example.com")))
	if plain.Msg.Status != mailv1.Status_STATUS_SUPPRESSED {
		t.Fatalf("without bypass = %v", plain.Msg.Status)
	}
	bp := send("s2", "noreply@example.org", "kotu@example.com")
	bp.BypassSuppression = true
	byp, err := c.Send(ctx, connect.NewRequest(bp))
	if err != nil || byp.Msg.Status != mailv1.Status_STATUS_QUEUED {
		t.Fatalf("with bypass = %+v %v", byp, err)
	}
	// Bypass is only for critical mail.
	q := send("s3", "info@globex.example", "kotu@example.com")
	q.BypassSuppression = true
	if _, err := e.client("globex").Send(ctx, connect.NewRequest(q)); err == nil {
		t.Fatal("bypass accepted below critical")
	} else if _, r := codeReason(err); r != "bypass_requires_critical" {
		t.Fatalf("reason %s", r)
	}
	// Resume delivery needs the dedicated scope and a live token.
	if _, err := c.RemoveSuppression(ctx, connect.NewRequest(&mailv1.RemoveSuppressionRequest{Address: "kotu@example.com"})); err == nil {
		t.Fatal("removed with a send-only token")
	}
	_, unsupSecret, _ := e.st.CreateToken(ctx, app.ID, token.Live, []string{"send", "suppressions:write"}, "", nil)
	e.secret["unsup"] = unsupSecret
	_, testSecret, _ := e.st.CreateToken(ctx, app.ID, token.Test, []string{"send", "suppressions:write"}, "", nil)
	e.secret["unsup-test"] = testSecret
	if _, err := e.client("unsup-test").RemoveSuppression(ctx, connect.NewRequest(&mailv1.RemoveSuppressionRequest{Address: "kotu@example.com"})); err == nil {
		t.Fatal("removed with a test token")
	}
	// A complaint is not lifted by the app.
	if err := e.st.Suppress(ctx, "sikayet@example.com", "example.org", "complaint", nil); err != nil {
		t.Fatal(err)
	}
	if rm, _ := e.client("unsup").RemoveSuppression(ctx, connect.NewRequest(&mailv1.RemoveSuppressionRequest{Address: "sikayet@example.com"})); rm.Msg.Removed != 0 {
		t.Fatal("complaint lifted by the app")
	}
	// A shared domain (globex also has a rule on example.org in this env) is not one app's to lift.
	if rm, _ := e.client("unsup").RemoveSuppression(ctx, connect.NewRequest(&mailv1.RemoveSuppressionRequest{Address: "Kotu@Example.com"})); rm.Msg.Removed != 0 {
		t.Fatal("shared-domain suppression lifted")
	}
	qr, _ := e.st.AppBySlug(ctx, "globex")
	if _, err := e.st.Pool().Exec(ctx, `DELETE FROM sender_rules WHERE app_id = $1 AND rule = 'noreply@example.org'`, qr.ID); err != nil {
		t.Fatal(err)
	}
	rm, err := e.client("unsup").RemoveSuppression(ctx, connect.NewRequest(&mailv1.RemoveSuppressionRequest{Address: "Kotu@Example.com"}))
	if err != nil || rm.Msg.Removed != 1 {
		t.Fatalf("remove = %+v %v", rm, err)
	}
	again, _ := c.Send(ctx, connect.NewRequest(send("s4", "noreply@example.org", "kotu@example.com")))
	if again.Msg.Status != mailv1.Status_STATUS_QUEUED {
		t.Fatalf("after remove = %v", again.Msg.Status)
	}
}

// Clients built against the earlier service name (kodbrew.mail.v1) reach the same handlers, over Connect and gRPC-Web.
func TestGetSuppression(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	get := func(name, addr string) (*connect.Response[mailv1.GetSuppressionResponse], error) {
		return e.client(name).GetSuppression(ctx, connect.NewRequest(&mailv1.GetSuppressionRequest{Address: addr}))
	}
	// globex's token has only send.
	if _, err := get("globex", "kotu@example.com"); err == nil {
		t.Fatal("read with a send-only token")
	} else if c, r := codeReason(err); c != connect.CodePermissionDenied || r != "missing_scope_read" {
		t.Fatalf("no read scope = %v %s", c, r)
	}
	globex, _ := e.st.AppBySlug(ctx, "globex")
	// Read-only, so a test token is enough.
	_, sec, err := e.st.CreateToken(ctx, globex.ID, token.Test, []string{"read"}, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	e.secret["globex-read"] = sec

	if _, err := get("globex-read", "not-an-address"); err == nil {
		t.Fatal("invalid address accepted")
	} else if c, r := codeReason(err); c != connect.CodeInvalidArgument || r != "invalid_address" {
		t.Fatalf("invalid address = %v %s", c, r)
	}

	// globex.example is globex's own; example.org is shared with sso; acme.example is platform's.
	for d, why := range map[string]string{"globex.example": "bounce", "example.org": "complaint", "acme.example": "bounce"} {
		if err := e.st.Suppress(ctx, "kotu@example.com", d, why, nil); err != nil {
			t.Fatal(err)
		}
	}
	res, err := get("globex-read", "Kotu@Example.com")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Msg.Suppressions) != 1 {
		t.Fatalf("entries = %v", res.Msg.Suppressions)
	}
	g := res.Msg.Suppressions[0]
	if g.SenderDomain != "globex.example" || g.Reason != "bounce" || g.ExpiresAt != "" {
		t.Fatalf("entry = %v", g)
	}
	if _, err := time.Parse(time.RFC3339Nano, g.CreatedAt); err != nil {
		t.Fatalf("created_at %q: %v", g.CreatedAt, err)
	}

	// A transient entry carries its end.
	until := time.Now().Add(7 * 24 * time.Hour)
	if err := e.st.Suppress(ctx, "yumusak@example.com", "globex.example", "transient", &until); err != nil {
		t.Fatal(err)
	}
	if res, err = get("globex-read", "yumusak@example.com"); err != nil || len(res.Msg.Suppressions) != 1 {
		t.Fatalf("transient = %v %v", res, err)
	}
	if x, err := time.Parse(time.RFC3339Nano, res.Msg.Suppressions[0].ExpiresAt); err != nil || x.Sub(until).Abs() > time.Second {
		t.Fatalf("expires_at %q: %v", res.Msg.Suppressions[0].ExpiresAt, err)
	}

	// Not suppressed is an empty answer, not an error.
	if res, err = get("globex-read", "iyi@example.com"); err != nil || len(res.Msg.Suppressions) != 0 {
		t.Fatalf("not suppressed = %v %v", res, err)
	}
}

func TestLegacyServiceNameStillAnswers(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	auth := connect.WithInterceptors(connect.UnaryInterceptorFunc(func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, r connect.AnyRequest) (connect.AnyResponse, error) {
			r.Header().Set("Authorization", "Bearer "+e.secret["sso"])
			return next(ctx, r)
		}
	}))
	for name, proto := range map[string]connect.ClientOption{"connect": connect.WithProtoJSON(), "grpc-web": connect.WithGRPCWeb()} {
		t.Run(name, func(t *testing.T) {
			sendURL := e.url + "/" + api.LegacyMailService + "/Send"
			c := connect.NewClient[mailv1.SendRequest, mailv1.SendResponse](http.DefaultClient, sendURL, proto, auth)
			res, err := c.CallUnary(ctx, connect.NewRequest(send("legacy-"+name, "noreply@example.org", "veli@example.com")))
			if err != nil || res.Msg.MessageId == "" {
				t.Fatalf("legacy Send = %v, %v", res, err)
			}
			getURL := e.url + "/" + api.LegacyMailService + "/GetMessage"
			g := connect.NewClient[mailv1.GetMessageRequest, mailv1.GetMessageResponse](http.DefaultClient, getURL, proto, auth)
			got, err := g.CallUnary(ctx, connect.NewRequest(&mailv1.GetMessageRequest{MessageId: res.Msg.MessageId}))
			if err != nil || got.Msg.Message.MessageId != res.Msg.MessageId {
				t.Fatalf("legacy GetMessage = %v, %v", got, err)
			}
			// The new name sees the same message.
			if _, err := e.client("sso").GetMessage(ctx, connect.NewRequest(&mailv1.GetMessageRequest{MessageId: res.Msg.MessageId})); err != nil {
				t.Fatal(err)
			}
		})
	}
	// gRPC (HTTP/2), as the Go clients of earlier releases call it.
	mux := http.NewServeMux()
	api.Mount(mux, &api.Server{Store: e.st, Log: discard(), TestAllow: api.TestAllow()})
	h2 := httptest.NewUnstartedServer(mux)
	h2.EnableHTTP2 = true
	h2.StartTLS()
	t.Cleanup(h2.Close)
	g := connect.NewClient[mailv1.SendRequest, mailv1.SendResponse](h2.Client(), h2.URL+"/"+api.LegacyMailService+"/Send",
		connect.WithGRPC(), auth)
	if res, err := g.CallUnary(ctx, connect.NewRequest(send("legacy-grpc", "noreply@example.org", "veli@example.com"))); err != nil ||
		res.Msg.MessageId == "" {
		t.Fatalf("legacy gRPC Send = %v, %v", res, err)
	}
	// DomainService answers under the legacy name too (here: no token, so unauthenticated, not "not found").
	d := connect.NewClient[mailv1.ListSendersRequest, mailv1.ListSendersResponse](http.DefaultClient,
		e.url+"/"+api.LegacyDomainService+"/ListSenders")
	if _, err := d.CallUnary(ctx, connect.NewRequest(&mailv1.ListSendersRequest{})); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("legacy DomainService = %v", err)
	}
	// An unknown method under the legacy name is still unknown.
	u := connect.NewClient[mailv1.SendRequest, mailv1.SendResponse](http.DefaultClient, e.url+"/"+api.LegacyMailService+"/Nope", auth)
	if _, err := u.CallUnary(ctx, connect.NewRequest(&mailv1.SendRequest{})); connect.CodeOf(err) != connect.CodeNotFound &&
		connect.CodeOf(err) != connect.CodeUnimplemented {
		t.Fatalf("unknown legacy method = %v", err)
	}
}
