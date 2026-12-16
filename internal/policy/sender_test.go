package policy

import (
	"errors"
	"strings"
	"testing"
)

func TestParseRule(t *testing.T) {
	good := map[string]Rule{
		"no-reply@acme.example":  {Address: "no-reply@acme.example"},
		" No-Reply@Acme.example": {Address: "no-reply@acme.example"},
		"*@acme.example":         {Domain: "acme.example"},
		"noreply-*@acme.example": {Domain: "acme.example", Prefix: "noreply-"},
		"News*@Acme.example":     {Domain: "acme.example", Prefix: "news"},
		"a.b_c+d-*@acme.example": {Domain: "acme.example", Prefix: "a.b_c+d-"},
	}
	for in, want := range good {
		got, err := ParseRule(in)
		if err != nil || got != want {
			t.Errorf("ParseRule(%q) = %+v, %v; want %+v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "acme.example", "*@", "*@*.acme.example", "a@b", "Acme <x@acme.example>", "x@kido\npad.com", "*.acme.example",
		"no*reply@acme.example", "*noreply@acme.example", "**@acme.example", "a**@acme.example", "-x*@acme.example", ".x*@acme.example",
		"a..b*@acme.example", "a b*@acme.example", "a\"b*@acme.example", "a/b*@acme.example", "ş*@acme.example", "x*@", "x*@acme",
		"x*@a@acme.example", strings.Repeat("a", 64) + "*@acme.example"} {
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

func TestRuleString(t *testing.T) {
	for _, in := range []string{"noreply-*@acme.example", "*@acme.example", "billing@acme.example"} {
		r, err := ParseRule(in)
		if err != nil || r.String() != in || r.RuleDomain() != "acme.example" {
			t.Errorf("%q: %+v %q %v", in, r, r.String(), err)
		}
	}
}

func TestPrefixRules(t *testing.T) {
	p := Sender{
		App:      "platform",
		Rules:    rules(t, "noreply-*@acme.example", "billing@globex.example"),
		Reserved: map[string]string{"noreply-admin@acme.example": "sso"},
		Ready:    func(string) bool { return true },
	}
	cases := []struct {
		from string
		want error
	}{
		{"noreply-orders@acme.example", nil},
		{"NoReply-Orders@Acme.example", nil},
		{"noreply-@acme.example", nil}, // the prefix alone is a local part that starts with it
		{"noreply@acme.example", ErrSenderNotAllowed},
		{"xnoreply-a@acme.example", ErrSenderNotAllowed},
		{"noreply-a@sub.acme.example", ErrSenderNotAllowed}, // not a subdomain
		{"noreply-a@globex.example", ErrSenderNotAllowed},
		{"noreply-admin@acme.example", ErrSenderReserved}, // reserved for another application: the reservation wins
	}
	for _, c := range cases {
		if err := p.Check(c.from); !errors.Is(err, c.want) && !(err == nil && c.want == nil) {
			t.Errorf("Check(%q) = %v; want %v", c.from, err, c.want)
		}
	}
	// Allows does not look at the domain's readiness.
	p.Ready = func(string) bool { return false }
	if err := p.Allows("noreply-x@acme.example"); err != nil {
		t.Errorf("Allows = %v", err)
	}
	if err := p.Check("noreply-x@acme.example"); !errors.Is(err, ErrDomainNotReady) {
		t.Errorf("Check on a domain not ready = %v", err)
	}
}

// Exact, domain and prefix rules against reserved addresses: a reserved address belongs to its owner whatever rule of
// another application matches it, and Overlaps lists exactly those rules.
func TestReservedOverlaps(t *testing.T) {
	byApp := map[string][]Rule{
		"sso":      rules(t, "noreply@example.org"),
		"platform": rules(t, "*@example.org", "noreply-*@acme.example", "billing@acme.example"),
		"acme":     rules(t, "noreply-*@acme.example", "noreply@example.org"),
	}
	reserved := map[string]string{
		"noreply@example.org":          "sso",  // matched by platform's domain rule and acme's exact rule
		"noreply-billing@acme.example": "acme", // matched by platform's prefix rule; acme's own prefix rule is no overlap
		"billing@acme.example":         "sso",  // platform's exact rule
		"other@unused.example":         "sso",  // matched by nothing
	}
	got := Overlaps(byApp, reserved)
	want := []Overlap{
		{App: "acme", Rule: "noreply@example.org", Address: "noreply@example.org", Owner: "sso"},
		{App: "platform", Rule: "*@example.org", Address: "noreply@example.org", Owner: "sso"},
		{App: "platform", Rule: "billing@acme.example", Address: "billing@acme.example", Owner: "sso"},
		{App: "platform", Rule: "noreply-*@acme.example", Address: "noreply-billing@acme.example", Owner: "acme"},
	}
	if len(got) != len(want) {
		t.Fatalf("overlaps = %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("overlap %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	// Every overlap is refused at send time, for every kind of rule.
	for _, o := range got {
		p := Sender{App: o.App, Rules: byApp[o.App], Reserved: reserved, Ready: func(string) bool { return true }}
		if err := p.Check(o.Address); !errors.Is(err, ErrSenderReserved) {
			t.Errorf("%s sending from %s: %v", o.App, o.Address, err)
		}
	}
	// The owner's own rules still allow it.
	acme := Sender{App: "acme", Rules: byApp["acme"], Reserved: reserved, Ready: func(string) bool { return true }}
	if err := acme.Check("noreply-billing@acme.example"); err != nil {
		t.Errorf("owner refused: %v", err)
	}
}

func TestReplyToModes(t *testing.T) {
	base := Sender{App: "acme", Rules: rules(t, "*@acme.example", "noreply-*@mail.acme.example", "billing@globex.example"),
		ReplyToDomains: []string{"support.example"}}
	cases := []struct {
		mode string
		ok   []string
		bad  []string
	}{
		{ReplyToAny, []string{"anyone@gmail.example", "x@acme.example"}, nil},
		{"", []string{"anyone@gmail.example"}, nil}, // zero value: any
		{ReplyToSenderDomains, []string{"help@acme.example", "x@mail.acme.example", "ar@globex.example"},
			[]string{"anyone@gmail.example", "x@sub.acme.example", "x@support.example"}},
		{ReplyToDomains, []string{"help@support.example", "HELP@Support.example"}, []string{"help@acme.example", "x@sub.support.example"}},
		{ReplyToNone, nil, []string{"help@acme.example", "x@support.example"}},
	}
	for _, c := range cases {
		p := base
		p.ReplyToMode = c.mode
		if err := p.CheckReplyTo(""); err != nil {
			t.Errorf("%s: no Reply-To refused: %v", c.mode, err)
		}
		for _, a := range c.ok {
			if err := p.CheckReplyTo(a); err != nil {
				t.Errorf("%s: %s refused: %v", c.mode, a, err)
			}
		}
		for _, a := range c.bad {
			if err := p.CheckReplyTo(a); !errors.Is(err, ErrReplyToNotAllowed) {
				t.Errorf("%s: %s = %v, want not allowed", c.mode, a, err)
			}
		}
	}
	p := base
	p.ReplyToMode = ReplyToSenderDomains
	if err := p.CheckReplyTo("Name <x@acme.example>"); !errors.Is(err, ErrInvalidAddress) {
		t.Errorf("a display name: %v", err)
	}
}

func TestNormalizeDomains(t *testing.T) {
	got, err := NormalizeDomains([]string{" Support.Example. ", "support.example", "help.example"})
	if err != nil || strings.Join(got, ",") != "support.example,help.example" {
		t.Fatalf("NormalizeDomains = %v, %v", got, err)
	}
	for _, bad := range []string{"localhost", "*.example.com", "a@b.example", "-x.example", ""} {
		if _, err := NormalizeDomains([]string{bad}); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
