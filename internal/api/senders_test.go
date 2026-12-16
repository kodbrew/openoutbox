package api_test

import (
	"context"
	"testing"

	"connectrpc.com/connect"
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
