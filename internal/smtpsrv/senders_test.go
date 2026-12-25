package smtpsrv_test

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/kodbrew/openoutbox/internal/store"
	"github.com/kodbrew/openoutbox/internal/testdb"
)

func (e *env) otherApp() store.App { return store.App{Slug: "billing", Name: "Billing"} }

func (e *env) submit(t *testing.T, mailFrom, data string) string {
	t.Helper()
	c, err := e.dial(t, e.id, e.secret)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	return code(deliver(c, mailFrom, "kisi@example.com", data))
}

// A prefix rule over SMTP: its addresses are accepted, others and an address reserved for another application are 550.
func TestSubmitPrefixRule(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	other, err := e.st.CreateApp(ctx, e.otherApp())
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []error{
		e.st.AddSenderRule(ctx, e.auth.ID, "alerts-*@example.org"),
		e.st.ReserveSender(ctx, other.ID, "alerts-billing@example.org"),
	} {
		if step != nil {
			t.Fatal(step)
		}
	}
	for i, c := range []struct{ from, want string }{
		{"alerts-login@example.org", "ok"},
		{"alerts@example.org", "550"},
		{"alerts-billing@example.org", "550"},
	} {
		if got := e.submit(t, c.from, rawMsg(c.from, "p"+string(rune('0'+i)))); got != c.want {
			t.Errorf("from %s: %s, want %s", c.from, got, c.want)
		}
	}
}

func plainMsg(fromHeader, replyTo, msgID string) string {
	h := "From: " + fromHeader + "\r\nTo: kisi@example.com\r\nSubject: x\r\nMessage-ID: <" + msgID + ">\r\n"
	if replyTo != "" {
		h += "Reply-To: " + replyTo + "\r\n"
	}
	return h + "Content-Type: text/plain; charset=utf-8\r\n\r\nx\r\n"
}

// A From header without a display name gets the application's default name; one with a name keeps it.
func TestSubmitDefaultFromName(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a := e.auth
	a.DefaultFrom, a.DefaultFromName = "noreply@example.org", "SSO Bildirim"
	if err := e.st.UpdateApp(ctx, a); err != nil {
		t.Fatal(err)
	}
	for i, c := range []struct{ header, want string }{
		{"noreply@example.org", "SSO Bildirim"},
		{"Acme <noreply@example.org>", "Acme"},
	} {
		if got := e.submit(t, "noreply@example.org", plainMsg(c.header, "", "n"+string(rune('0'+i)))); got != "ok" {
			t.Fatalf("%s: %s", c.header, got)
		}
		o, err := testdb.ClaimNext(ctx, e.st, 1, e.auth.ID)
		if err != nil {
			t.Fatal(err)
		}
		if o.FromName != c.want {
			t.Errorf("%s: queued name %q, want %q", c.header, o.FromName, c.want)
		}
	}
}

// Over SMTP the default From address never takes the place of a message's own: submission requires a From header and
// the relay sends the message as it is. A default the rules no longer allow changes nothing there; the message's From
// is checked on its own (the API test covers default_from_not_allowed, where the default applies).
func TestSubmitIgnoresADisallowedDefaultFrom(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a := e.auth
	a.DefaultFrom, a.DefaultFromName = "gone@elsewhere.example", "Eski"
	if err := e.st.UpdateApp(ctx, a); err != nil {
		t.Fatal(err)
	}
	if got := e.submit(t, "noreply@example.org", plainMsg("noreply@example.org", "", "g1")); got != "ok" {
		t.Fatalf("own From: %s", got)
	}
	o, err := testdb.ClaimNext(ctx, e.st, 1, e.auth.ID)
	if err != nil {
		t.Fatal(err)
	}
	if o.FromAddr != "noreply@example.org" || o.FromName != "Eski" {
		t.Fatalf("queued from %q %q", o.FromAddr, o.FromName)
	}
	if got := e.submit(t, "gone@elsewhere.example", plainMsg("gone@elsewhere.example", "", "g2")); got != "550" {
		t.Fatalf("the default address itself as From: %s", got)
	}
}

// The Reply-To policy over SMTP: a submitted message with a Reply-To the policy refuses gets a 550, as does a relayed
// one; an allowed one passes.
func TestSubmitAndRelayReplyTo(t *testing.T) {
	e := newEnv(t) // sso: rule noreply@example.org, a new application: sender_domains
	ctx := context.Background()
	if got := e.submit(t, "noreply@example.org", plainMsg("noreply@example.org", "destek@example.org", "r1")); got != "ok" {
		t.Fatalf("reply-to on a sender domain: %s", got)
	}
	if got := e.submit(t, "noreply@example.org", plainMsg("noreply@example.org", "someone@gmail.example", "r2")); got != "550" {
		t.Fatalf("reply-to elsewhere: %s", got)
	}
	if !strings.Contains(e.logs.String(), `"reason":"reply_to_not_allowed"`) {
		t.Error("no smtp.refused line with reply_to_not_allowed")
	}
	a := e.auth
	a.ReplyToMode = "none"
	if err := e.st.UpdateApp(ctx, a); err != nil {
		t.Fatal(err)
	}
	if got := e.submit(t, "noreply@example.org", plainMsg("noreply@example.org", "destek@example.org", "r3")); got != "550" {
		t.Fatalf("mode none: %s", got)
	}

	// Relay: the mail host's application (rule *@example.org) on sender_domains.
	id, secret := relayToken(t, e)
	data := func(replyTo, msgID string) string {
		return "From: Ada <ada@example.org>\r\nTo: ali@example.com\r\nReply-To: " + replyTo + "\r\nSubject: x\r\nMessage-ID: <" +
			msgID + "@r>\r\n\r\nx\r\n"
	}
	if err := relayDeliver(t, e, id, secret, "ada@example.org", []string{"ali@example.com"}, data("ekip@example.org", "m1")); err != nil {
		t.Fatalf("relay, allowed reply-to: %v", err)
	}
	err := relayDeliver(t, e, id, secret, "ada@example.org", []string{"ali@example.com"}, data("Ada <ada@gmail.example>, ekip@example.org", "m2"))
	if code(err) != "550" {
		t.Fatalf("relay, reply-to elsewhere: %v", err)
	}
	if n := len(e.ses.calls()); n != 1 {
		t.Fatalf("SES calls = %d, want 1", n)
	}
}

// Mail-Reply-To and Mail-Followup-To direct replies too. A relayed message carries them as they are, so each of their
// addresses must pass the Reply-To policy; a submitted message is rebuilt without them, so they never reach a reader.
func TestReplyFieldsFollowTheReplyToPolicy(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	id, secret := relayToken(t, e) // the mail host's application: rule *@example.org, sender_domains
	data := func(field, value, msgID string) string {
		return "From: Ada <ada@example.org>\r\nTo: ali@example.com\r\n" + field + ": " + value +
			"\r\nSubject: x\r\nMessage-ID: <" + msgID + "@r>\r\n\r\nx\r\n"
	}
	sent := 0
	for i, c := range []struct{ field, value, want string }{
		{"Mail-Reply-To", "ekip@example.org", "ok"},
		{"Mail-Reply-To", "ada@gmail.example", "550"},
		{"Mail-Followup-To", "liste@example.org, ali@example.com", "550"},
		{"Mail-Followup-To", "liste@example.org", "ok"},
		{"mail-followup-to", "x@gmail.example", "550"}, // any spelling of the field name
		{"Mail-Reply-To", "not an address", "554"},
	} {
		err := relayDeliver(t, e, id, secret, "ada@example.org", []string{"ali@example.com"}, data(c.field, c.value, "f"+string(rune('0'+i))))
		got := "ok"
		if err != nil {
			got = code(err)
		} else {
			sent++
		}
		if got != c.want {
			t.Errorf("%s: %s = %s (%v), want %s", c.field, c.value, got, err, c.want)
		}
	}
	if n := len(e.ses.calls()); n != sent {
		t.Fatalf("SES calls = %d, want %d", n, sent)
	}

	// Submission: the fields are dropped, the Reply-To alone is checked and kept.
	msg := "From: noreply@example.org\r\nTo: kisi@example.com\r\nReply-To: destek@example.org\r\n" +
		"Mail-Reply-To: ada@gmail.example\r\nMail-Followup-To: ada@gmail.example\r\nSubject: x\r\nMessage-ID: <s1>\r\n" +
		"Content-Type: text/plain; charset=utf-8\r\n\r\nx\r\n"
	if got := e.submit(t, "noreply@example.org", msg); got != "ok" {
		t.Fatalf("submit: %s", got)
	}
	o, err := testdb.ClaimNext(ctx, e.st, 1, e.auth.ID)
	if err != nil {
		t.Fatal(err)
	}
	if o.ReplyTo != "destek@example.org" {
		t.Errorf("queued Reply-To %q", o.ReplyTo)
	}
	for k := range o.Headers {
		if strings.HasPrefix(strings.ToLower(k), "mail-") {
			t.Errorf("queued header %s", k)
		}
	}
}

// The relay sent reply fields unread before the Reply-To policy existed, and mode any (where the migration put every
// existing application) keeps it so: an IDN domain, a quoted local part, group syntax, even a value that is no address
// list go out. A stricter mode judges the same values as before: an address it cannot read is refused (550), a field
// it cannot parse is 554, and a group of allowed addresses passes.
func TestRelayReplyToAnyDoesNotParse(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	id, secret := relayToken(t, e) // the mail host's application: rule *@example.org
	host, err := e.st.AppBySlug(ctx, "mailhost")
	if err != nil {
		t.Fatal(err)
	}
	setMode := func(mode string) {
		host.ReplyToMode = mode
		if err := e.st.UpdateApp(ctx, host); err != nil {
			t.Fatal(err)
		}
	}
	values := []struct{ value, strict string }{
		{"destek@bücher.example", "550"},
		{`"ekip masasi"@example.org`, "550"},
		{"Ekip: a@example.org, b@example.org;", "ok"},
		{"Ekip: a@example.org, x@gmail.example;", "550"},
		{"undisclosed-recipients:;", "554"},
		{"not an address", "554"},
	}
	n := 0
	send := func(field, value string) string {
		n++
		data := "From: Ada <ada@example.org>\r\nTo: ali@example.com\r\n" + field + ": " + value +
			"\r\nSubject: x\r\nMessage-ID: <any" + strconv.Itoa(n) + "@r>\r\n\r\nx\r\n"
		return code(relayDeliver(t, e, id, secret, "ada@example.org", []string{"ali@example.com"}, data))
	}
	for _, mode := range []string{"any", "sender_domains"} {
		setMode(mode)
		for _, field := range []string{"Reply-To", "Mail-Reply-To", "Mail-Followup-To"} {
			for _, v := range values {
				want := "ok"
				if mode != "any" {
					want = v.strict
				}
				if got := send(field, v.value); got != want {
					t.Errorf("%s: %s: %s = %s, want %s", mode, field, v.value, got, want)
				}
			}
		}
	}

	// Submission rebuilds the message and has always taken one plain address as the Reply-To: under any, the others
	// are still the 554 (invalid_reply_to, malformed) they were before the policy, never reply_to_not_allowed.
	a := e.auth
	a.ReplyToMode = "any"
	if err := e.st.UpdateApp(ctx, a); err != nil {
		t.Fatal(err)
	}
	for i, v := range []string{"destek@bücher.example", "Ekip: a@example.org, b@example.org;"} {
		if got := e.submit(t, "noreply@example.org", plainMsg("noreply@example.org", v, "sa"+strconv.Itoa(i))); got != "554" {
			t.Errorf("submission, any: %s = %s, want 554", v, got)
		}
	}
}

// A sender rule's priority limit over SMTP: the client cannot choose a priority, so the application's own one (its
// default for submission, the relay priority for the relay) must be allowed, or the message is refused with 550 5.7.1.
func TestSMTPRulePriorities(t *testing.T) {
	e := newEnv(t) // sso: critical; rule noreply@example.org
	ctx := context.Background()
	if err := e.st.SetRulePriorities(ctx, e.auth.ID, "noreply@example.org", []int{2, 3}); err != nil {
		t.Fatal(err)
	}
	c, err := e.dial(t, e.id, e.secret)
	if err != nil {
		t.Fatal(err)
	}
	err = deliver(c, "noreply@example.org", "kisi@example.com", plainMsg("noreply@example.org", "", "pr1"))
	c.Close()
	if code(err) != "550" || !strings.Contains(err.Error(), "5.7.1") || !strings.Contains(err.Error(), "priority") {
		t.Fatalf("submission with a priority the rule does not allow: %v", err)
	}
	if !strings.Contains(e.logs.String(), `"reason":"priority_not_allowed_for_sender"`) {
		t.Error("no smtp.refused line with priority_not_allowed_for_sender")
	}
	if err := e.st.SetRulePriorities(ctx, e.auth.ID, "noreply@example.org", []int{1}); err != nil {
		t.Fatal(err)
	}
	if got := e.submit(t, "noreply@example.org", plainMsg("noreply@example.org", "", "pr2")); got != "ok" {
		t.Fatalf("submission with an allowed priority: %s", got)
	}

	id, secret := relayToken(t, e) // mailhost: critical, rule *@example.org
	host, err := e.st.AppBySlug(ctx, "mailhost")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetRulePriorities(ctx, host.ID, "*@example.org", []int{3}); err != nil {
		t.Fatal(err)
	}
	err = relayDeliver(t, e, id, secret, "ada@example.org", []string{"ali@example.com"}, humanMsg("ada@example.org", "pr3@r"))
	if code(err) != "550" || !strings.Contains(err.Error(), "priority") {
		t.Fatalf("relay with a priority the rule does not allow: %v", err)
	}
	if n := len(e.ses.calls()); n != 0 {
		t.Fatalf("SES calls = %d, want 0", n)
	}
}
