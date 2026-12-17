package api_test

import (
	"bytes"
	"context"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	mailv1 "github.com/kodbrew/openoutbox/gen/openoutbox/v1"
	"github.com/kodbrew/openoutbox/internal/token"
)

// lockedBuffer is a log sink the server's goroutines may write to while the test reads it.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func (e *env) token(t *testing.T, name, app string, mode token.Mode, scopes ...string) {
	t.Helper()
	a, err := e.st.AppBySlug(context.Background(), app)
	if err != nil {
		t.Fatal(err)
	}
	_, sec, err := e.st.CreateToken(context.Background(), a.ID, mode, scopes, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	e.secret[name] = sec
}

type wantSender struct {
	pattern, domain string
	status          mailv1.DomainStatus
	detail          string
	sendable        bool
}

func sendersOf(r *mailv1.GetIdentityResponse) []wantSender {
	var out []wantSender
	for _, s := range r.Senders {
		out = append(out, wantSender{s.Pattern, s.Domain, s.Status, s.Detail, s.Sendable})
	}
	return out
}

// GetIdentity answers for the calling token's own application only: its name, the token's mode and scopes as stored,
// its default From (unset when it has none), and its rules, exact and wildcard, with the domain's state and Send's
// verdict. Another application's reserved address is left out; a test token gets the same senders as a live one and
// nothing else (no test allowlist). A token without read is refused, and the call logs nothing, like the other reads.
func TestGetIdentity(t *testing.T) {
	logs := &lockedBuffer{}
	e := newEnvLog(t, slog.New(slog.NewJSONHandler(logs, nil)))
	ctx := context.Background()
	get := func(name string) (*mailv1.GetIdentityResponse, error) {
		res, err := e.client(name).GetIdentity(ctx, connect.NewRequest(&mailv1.GetIdentityRequest{}))
		if err != nil {
			return nil, err
		}
		return res.Msg, nil
	}

	// globex's token has only send.
	if _, err := get("globex"); err == nil {
		t.Fatal("identity with a send-only token")
	} else if c, r := codeReason(err); c != connect.CodePermissionDenied || r != "missing_scope_read" {
		t.Fatalf("no read scope = %v %s", c, r)
	}

	// globex: *@globex.example and noreply@example.org (reserved for sso) from the fixture, plus a prefix rule, a rule on
	// a pending domain and one on a domain that was never registered. sso also reserves an address under globex's
	// domain rule, and has a rule of its own on globex's domain.
	e.rule(t, "globex", "alerts-*@globex.example")
	e.rule(t, "globex", "billing@pending.example")
	e.rule(t, "globex", "x@unregistered.example")
	if err := e.st.SetDomainStatus(ctx, "pending.example", "pending", ""); err != nil {
		t.Fatal(err)
	}
	e.reserve(t, "sso", "vip@globex.example")
	e.rule(t, "sso", "vip@globex.example")
	e.rule(t, "platform", "team@other.example")
	if err := e.st.SetDomainStatus(ctx, "other.example", "ready", ""); err != nil {
		t.Fatal(err)
	}
	e.setDefaults(t, "globex", "noreply@globex.example", "Globex Mail")
	e.token(t, "globex-live", "globex", token.Live, "suppressions:write", "read", "send")
	e.token(t, "globex-test", "globex", token.Test, "read")

	live, err := get("globex-live")
	if err != nil {
		t.Fatal(err)
	}
	if live.App.GetSlug() != "globex" || live.App.GetName() != "Globex" || live.Mode != "live" {
		t.Fatalf("app, mode = %v %q", live.App, live.Mode)
	}
	if !slices.Equal(live.Scopes, []string{"suppressions:write", "read", "send"}) {
		t.Fatalf("scopes = %v", live.Scopes)
	}
	if live.DefaultFrom.GetAddress() != "noreply@globex.example" || live.DefaultFrom.GetName() != "Globex Mail" {
		t.Fatalf("default from = %v", live.DefaultFrom)
	}
	ready, pending := mailv1.DomainStatus_DOMAIN_STATUS_READY, mailv1.DomainStatus_DOMAIN_STATUS_PENDING
	want := []wantSender{
		{"*@globex.example", "globex.example", ready, "", true},
		{"alerts-*@globex.example", "globex.example", ready, "", true},
		{"billing@pending.example", "pending.example", pending, "", false},
		{"x@unregistered.example", "unregistered.example", mailv1.DomainStatus_DOMAIN_STATUS_UNSPECIFIED, "domain_not_registered", false},
	}
	if got := sendersOf(live); !slices.Equal(got, want) {
		t.Fatalf("senders =\n%v\nwant\n%v", got, want)
	}
	// Nothing of another application: not sso's reserved noreply@example.org (globex's own rule, refused by Send), not
	// sso's vip@globex.example, not platform's rules or domains.
	js, err := protojson.Marshal(live)
	if err != nil {
		t.Fatal(err)
	}
	for _, other := range []string{"example.org", "vip@", "acme.example", "other.example", "sso", "platform"} {
		if strings.Contains(string(js), other) {
			t.Errorf("globex's identity mentions %q: %s", other, js)
		}
	}
	// Send agrees with sendable for the exact addresses.
	e.token(t, "globex-send", "globex", token.Live, "send")
	for i, from := range []string{"billing@pending.example", "noreply@example.org", "x@unregistered.example", "news@globex.example", "alerts-a@globex.example"} {
		_, err := e.client("globex-send").Send(ctx, connect.NewRequest(send("id"+string(rune('a'+i)), from, "veli@example.com")))
		_, r := codeReason(err)
		wantReason := map[string]string{"billing@pending.example": "domain_not_ready", "noreply@example.org": "sender_reserved",
			"x@unregistered.example": "domain_not_ready"}[from]
		if r != wantReason {
			t.Errorf("Send from %s: %v, want %q", from, err, wantReason)
		}
	}

	// A test token: mode test and exactly its scopes; everything else is the live answer, and nothing of the test-mode
	// allowlist (simulator addresses, OPENOUTBOX_TEST_ALLOW) is in it.
	test, err := get("globex-test")
	if err != nil {
		t.Fatal(err)
	}
	if test.Mode != "test" || !slices.Equal(test.Scopes, []string{"read"}) {
		t.Fatalf("test token: mode %q scopes %v", test.Mode, test.Scopes)
	}
	a, b := proto.Clone(live).(*mailv1.GetIdentityResponse), proto.Clone(test).(*mailv1.GetIdentityResponse)
	a.Mode, a.Scopes, b.Mode, b.Scopes = "", nil, "", nil
	if !proto.Equal(a, b) {
		t.Fatalf("test token's identity differs beyond mode and scopes:\nlive %v\ntest %v", a, b)
	}
	tj, _ := protojson.Marshal(test)
	for _, s := range []string{"mailtest@", "simulator.amazonses.com"} {
		if strings.Contains(string(tj), s) {
			t.Errorf("test identity carries %q: %s", s, tj)
		}
	}

	// platform has no default From: the field is unset. Its own rules only, also on a domain another app sends from.
	pf, err := get("platform-test")
	if err != nil {
		t.Fatal(err)
	}
	if pf.DefaultFrom != nil {
		t.Fatalf("platform default from = %v", pf.DefaultFrom)
	}
	if pf.Mode != "test" || !slices.Equal(pf.Scopes, []string{"send", "read"}) {
		t.Fatalf("platform-test mode %q scopes %v", pf.Mode, pf.Scopes)
	}
	if got := sendersOf(pf); !slices.Equal(got, []wantSender{
		{"*@acme.example", "acme.example", ready, "", true},
		{"team@other.example", "other.example", ready, "", true},
	}) {
		t.Fatalf("platform senders = %v", got)
	}

	// An address reserved for the caller itself is its own: listed and sendable.
	sso, err := get("sso")
	if err != nil {
		t.Fatal(err)
	}
	if got := sendersOf(sso); !slices.Equal(got, []wantSender{
		{"noreply@example.org", "example.org", ready, "", true},
		{"vip@globex.example", "globex.example", ready, "", true},
	}) {
		t.Fatalf("sso senders = %v", got)
	}
	if sso.DefaultFrom != nil {
		t.Fatalf("sso default from = %v", sso.DefaultFrom)
	}

	// A default name alone is returned with an empty address.
	e.setDefaults(t, "platform", "", "Platform")
	if pf, err = get("platform-test"); err != nil || pf.DefaultFrom.GetAddress() != "" || pf.DefaultFrom.GetName() != "Platform" {
		t.Fatalf("name-only default = %v, %v", pf.GetDefaultFrom(), err)
	}

	// The read calls log nothing, like GetSuppression (the Send calls above did log, so only what comes after counts).
	before := logs.String()
	for _, n := range []string{"globex-live", "globex-test", "sso", "platform-test", "globex"} {
		_, _ = get(n)
	}
	_, _ = e.client("globex-live").GetSuppression(ctx, connect.NewRequest(&mailv1.GetSuppressionRequest{Address: "a@example.com"}))
	if after := logs.String(); after != before {
		t.Fatalf("GetIdentity logged: %s", strings.TrimPrefix(after, before))
	}
}
