package policy

import (
	"errors"
	"testing"
)

func TestParseRule(t *testing.T) {
	good := map[string]Rule{
		"no-reply@acme.example":  {Address: "no-reply@acme.example"},
		" No-Reply@Acme.example": {Address: "no-reply@acme.example"},
		"*@acme.example":         {Domain: "acme.example"},
	}
	for in, want := range good {
		got, err := ParseRule(in)
		if err != nil || got != want {
			t.Errorf("ParseRule(%q) = %+v, %v; want %+v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "acme.example", "*@", "*@*.acme.example", "a@b", "Acme <x@acme.example>", "x@kido\npad.com", "*.acme.example"} {
		if _, err := ParseRule(in); err == nil {
			t.Errorf("ParseRule(%q) accepted", in)
		}
	}
}

func rules(t *testing.T, s ...string) []Rule {
	t.Helper()
	var out []Rule
	for _, x := range s {
		r, err := ParseRule(x)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

func TestCheckSender(t *testing.T) {
	p := Sender{
		App:      "platform",
		Rules:    rules(t, "*@acme.example", "billing@globex.example"),
		Reserved: map[string]string{"noreply@example.org": "sso", "admin@acme.example": "acme"},
		Ready:    func(d string) bool { return d == "acme.example" || d == "example.org" },
	}
	cases := []struct {
		from string
		want error
	}{
		{"no-reply@acme.example", nil},
		{"No-Reply@Acme.example", nil},
		{"billing@globex.example", ErrDomainNotReady}, // allowed address, domain not verified
		{"support@globex.example", ErrSenderNotAllowed},
		{"noreply@example.org", ErrSenderReserved},
		{"admin@acme.example", ErrSenderReserved},
		{"x@sub.acme.example", ErrSenderNotAllowed}, // a domain rule does not cover subdomains
		{"not-an-address", ErrInvalidAddress},
		{"Name <a@acme.example>", ErrInvalidAddress}, // only the bare address is accepted here
	}
	for _, c := range cases {
		err := p.Check(c.from)
		if !errors.Is(err, c.want) && !(err == nil && c.want == nil) {
			t.Errorf("Check(%q) = %v; want %v", c.from, err, c.want)
		}
	}
}

func TestReservedForOwner(t *testing.T) {
	p := Sender{
		App:      "sso",
		Rules:    rules(t, "noreply@example.org"),
		Reserved: map[string]string{"noreply@example.org": "sso"},
		Ready:    func(string) bool { return true },
	}
	if err := p.Check("noreply@example.org"); err != nil {
		t.Fatalf("owner refused: %v", err)
	}
}

func TestDomainOf(t *testing.T) {
	if d := DomainOf("A@Example.COM"); d != "example.com" {
		t.Errorf("DomainOf = %q", d)
	}
	if d := DomainOf("broken"); d != "" {
		t.Errorf("DomainOf(broken) = %q", d)
	}
}
