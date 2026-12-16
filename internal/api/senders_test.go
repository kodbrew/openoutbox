package api_test

import (
	"context"
	"testing"

	"connectrpc.com/connect"

	mailv1 "github.com/kodbrew/openoutbox/gen/openoutbox/v1"
)

func (e *env) rule(t *testing.T, app, rule string) {
	t.Helper()
	a, err := e.st.AppBySlug(context.Background(), app)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.AddSenderRule(context.Background(), a.ID, rule); err != nil {
		t.Fatal(err)
	}
}

func (e *env) reserve(t *testing.T, app, addr string) {
	t.Helper()
	a, err := e.st.AppBySlug(context.Background(), app)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.ReserveSender(context.Background(), a.ID, addr); err != nil {
		t.Fatal(err)
	}
}

// A prefix rule allows the local parts that start with its prefix, on its domain only; an address reserved for another
// application stays refused under it.
func TestPrefixSenderRule(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.rule(t, "platform", "alerts-*@example.org")
	e.reserve(t, "sso", "alerts-login@example.org")
	cases := []struct{ from, reason string }{
		{"alerts-orders@example.org", ""},
		{"Alerts-Weekly@Example.org", ""},
		{"alerts@example.org", "sender_not_allowed"},
		{"x-alerts-a@example.org", "sender_not_allowed"},
		{"alerts-a@sub.example.org", "sender_not_allowed"},
		{"alerts-login@example.org", "sender_reserved"},
	}
	for i, c := range cases {
		_, err := e.client("platform").Send(ctx, connect.NewRequest(send("p"+string(rune('a'+i)), c.from, "a@example.com")))
		if _, r := codeReason(err); r != c.reason {
			t.Errorf("from %s: %v, want %q", c.from, err, c.reason)
		}
	}
}

func (e *env) setDefaults(t *testing.T, app, from, name string) {
	t.Helper()
	a, err := e.st.AppBySlug(context.Background(), app)
	if err != nil {
		t.Fatal(err)
	}
	a.DefaultFrom, a.DefaultFromName = from, name
	if err := e.st.UpdateApp(context.Background(), a); err != nil {
		t.Fatal(err)
	}
}

// queuedFrom returns the From address and display name a message was queued with.
func (e *env) queuedFrom(t *testing.T, id string) (string, string) {
	t.Helper()
	var addr, name string
	if err := e.st.Pool().QueryRow(context.Background(), `SELECT from_addr, from_name FROM messages WHERE id = $1`, id).
		Scan(&addr, &name); err != nil {
		t.Fatal(err)
	}
	return addr, name
}

// The default From: a request without a From address uses the application's default address and name, one with an
// address but no name gets the default name, and the default still has to pass the sender rules.
func TestDefaultFrom(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	c := e.client("platform")
	msg := func(key string, from *mailv1.Address) *mailv1.SendRequest {
		m := send(key, "", "a@example.com")
		m.From = from
		return m
	}
	// No default yet: a request without From is invalid, as before.
	if _, err := c.Send(ctx, connect.NewRequest(msg("d0", nil))); !hasReason(err, "invalid_from") {
		t.Fatalf("no default: %v", err)
	}
	e.setDefaults(t, "platform", "hello@acme.example", "Acme Destek")
	cases := []struct {
		name               string
		from               *mailv1.Address
		wantAddr, wantName string
	}{
		{"no from", nil, "hello@acme.example", "Acme Destek"},
		{"empty from", &mailv1.Address{}, "hello@acme.example", "Acme Destek"},
		{"name only", &mailv1.Address{Name: "Kampanya"}, "hello@acme.example", "Kampanya"},
		{"address only", &mailv1.Address{Email: "orders@acme.example"}, "orders@acme.example", "Acme Destek"},
		{"both", &mailv1.Address{Email: "orders@acme.example", Name: "Orders"}, "orders@acme.example", "Orders"},
	}
	for i, tc := range cases {
		res, err := c.Send(ctx, connect.NewRequest(msg("d"+string(rune('1'+i)), tc.from)))
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if a, n := e.queuedFrom(t, res.Msg.GetMessageId()); a != tc.wantAddr || n != tc.wantName {
			t.Errorf("%s: queued from %q %q, want %q %q", tc.name, a, n, tc.wantAddr, tc.wantName)
		}
	}
	// The default is checked against the rules at every send: once a rule that allowed it is removed, a request that
	// relies on it is refused with default_from_not_allowed; one with its own From is not affected.
	platform, err := e.st.AppBySlug(ctx, "platform")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.RemoveSenderRule(ctx, platform.ID, "*@acme.example"); err != nil {
		t.Fatal(err)
	}
	if err := e.st.AddSenderRule(ctx, platform.ID, "orders@acme.example"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Send(ctx, connect.NewRequest(msg("d6", nil))); !hasReason(err, "default_from_not_allowed") {
		t.Fatalf("default after its rule was removed: %v", err)
	}
	if _, err := c.Send(ctx, connect.NewRequest(msg("d7", &mailv1.Address{Email: "orders@acme.example"}))); err != nil {
		t.Fatalf("own From while the default is not allowed: %v", err)
	}
	// An address that is not the default keeps its own reason.
	if _, err := c.Send(ctx, connect.NewRequest(msg("d8", &mailv1.Address{Email: "hello@acme.example"}))); !hasReason(err, "sender_not_allowed") {
		t.Fatalf("explicit From not allowed: %v", err)
	}
	// A default reserved for another application is refused the same way.
	e.setDefaults(t, "globex", "noreply@example.org", "")
	if _, err := e.client("globex").Send(ctx, connect.NewRequest(msg("d9", nil))); !hasReason(err, "default_from_not_allowed") {
		t.Fatalf("default reserved for another application: %v", err)
	}
}

func hasReason(err error, want string) bool {
	_, r := codeReason(err)
	return r == want
}

func (e *env) replyTo(t *testing.T, app, mode string, domains ...string) {
	t.Helper()
	a, err := e.st.AppBySlug(context.Background(), app)
	if err != nil {
		t.Fatal(err)
	}
	a.ReplyToMode, a.ReplyToDomains = mode, domains
	if err := e.st.UpdateApp(context.Background(), a); err != nil {
		t.Fatal(err)
	}
}

// The four Reply-To modes over the API; a violation is permission_denied reply_to_not_allowed. New applications start
// on sender_domains.
func TestReplyToPolicy(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	c := e.client("platform") // rules: *@acme.example
	n := 0
	try := func(replyTo string) error {
		n++
		m := send("rt"+string(rune('a'+n)), "hello@acme.example", "a@example.com")
		if replyTo != "" {
			m.ReplyTo = &mailv1.Address{Email: replyTo}
		}
		_, err := c.Send(ctx, connect.NewRequest(m))
		return err
	}
	cases := []struct {
		mode    string
		domains []string
		ok, bad []string
	}{
		{"sender_domains", nil, []string{"", "support@acme.example"}, []string{"me@gmail.example", "x@sub.acme.example"}},
		{"domains", []string{"help.example"}, []string{"", "desk@help.example"}, []string{"support@acme.example"}},
		{"none", nil, []string{""}, []string{"support@acme.example"}},
		{"any", nil, []string{"", "me@gmail.example", "support@acme.example"}, nil},
	}
	for i, tc := range cases {
		if i > 0 { // the first case is the new application's default
			e.replyTo(t, "platform", tc.mode, tc.domains...)
		}
		for _, a := range tc.ok {
			if err := try(a); err != nil {
				t.Errorf("%s: reply-to %q refused: %v", tc.mode, a, err)
			}
		}
		for _, a := range tc.bad {
			code, r := codeReason(try(a))
			if code != connect.CodePermissionDenied || r != "reply_to_not_allowed" {
				t.Errorf("%s: reply-to %q = %v %s, want permission_denied reply_to_not_allowed", tc.mode, a, code, r)
			}
		}
	}
	// Headers that direct replies cannot come in as extra headers, so they cannot route around the policy.
	for _, h := range []string{"Reply-To", "Mail-Reply-To", "mail-followup-to"} {
		m := send("rth"+h, "hello@acme.example", "a@example.com")
		m.Headers = map[string]string{h: "me@gmail.example"}
		if code, r := codeReason(func() error { _, err := c.Send(ctx, connect.NewRequest(m)); return err }()); code != connect.CodeInvalidArgument || r != "header_not_allowed" {
			t.Errorf("extra header %s: %v %s, want header_not_allowed", h, code, r)
		}
	}
	// An invalid address is still invalid_reply_to, whatever the mode.
	if code, r := codeReason(try("not an address")); code != connect.CodeInvalidArgument || r != "invalid_reply_to" {
		t.Fatalf("invalid reply-to: %v %s", code, r)
	}
}

// Under mode any the policy refuses nothing: the API answers an address it cannot take (an IDN domain, a quoted local
// part) with the invalid_reply_to it gave before the policy existed, never reply_to_not_allowed.
func TestReplyToAnyRefusesNothing(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.replyTo(t, "platform", "any")
	c := e.client("platform")
	for i, a := range []string{"destek@bücher.example", `"a b"@acme.example`} {
		m := send("rtany"+string(rune('a'+i)), "hello@acme.example", "a@example.com")
		m.ReplyTo = &mailv1.Address{Email: a}
		_, err := c.Send(ctx, connect.NewRequest(m))
		if code, r := codeReason(err); code != connect.CodeInvalidArgument || r != "invalid_reply_to" {
			t.Errorf("%s: %v %s, want invalid_reply_to", a, code, r)
		}
	}
}

func (e *env) rulePriorities(t *testing.T, app, rule string, prios ...int) {
	t.Helper()
	a, err := e.st.AppBySlug(context.Background(), app)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetRulePriorities(context.Background(), a.ID, rule, prios); err != nil {
		t.Fatal(err)
	}
}

// A sender rule may limit the priorities: the most specific rule matching the From address decides, against the
// priority the message gets (after the application's ceiling lowered it).
func TestRulePriorities(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.rule(t, "globex", "news-*@globex.example")
	e.rulePriorities(t, "globex", "news-*@globex.example", 3)
	e.rulePriorities(t, "globex", "*@globex.example", 2)
	cases := []struct {
		from   string
		prio   mailv1.Priority
		reason string
	}{
		{"news-weekly@globex.example", mailv1.Priority_PRIORITY_UNSPECIFIED, ""}, // the default, bulk
		{"news-weekly@globex.example", mailv1.Priority_PRIORITY_BULK, ""},
		{"news-weekly@globex.example", mailv1.Priority_PRIORITY_TRANSACTIONAL, "priority_not_allowed_for_sender"},
		{"info@globex.example", mailv1.Priority_PRIORITY_TRANSACTIONAL, ""},
		{"info@globex.example", mailv1.Priority_PRIORITY_CRITICAL, ""}, // lowered to transactional, the ceiling
		{"info@globex.example", mailv1.Priority_PRIORITY_BULK, "priority_not_allowed_for_sender"},
		{"info@globex.example", mailv1.Priority_PRIORITY_UNSPECIFIED, "priority_not_allowed_for_sender"}, // the default, bulk
	}
	for i, c := range cases {
		req := send("rp"+string(rune('a'+i)), c.from, "a@example.com")
		req.Priority = c.prio
		_, err := e.client("globex").Send(ctx, connect.NewRequest(req))
		code, r := codeReason(err)
		if r != c.reason || (r != "" && code != connect.CodePermissionDenied) {
			t.Errorf("from %s priority %v: %v, want %q", c.from, c.prio, err, c.reason)
		}
	}
}
