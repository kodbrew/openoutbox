package smtpsrv_test

import (
	"context"
	"testing"

	"github.com/kodbrew/openoutbox/internal/store"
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
		o, err := e.st.Claim(ctx, 1, e.auth.ID)
		if err != nil {
			t.Fatal(err)
		}
		if o.FromName != c.want {
			t.Errorf("%s: queued name %q, want %q", c.header, o.FromName, c.want)
		}
	}
}
