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
