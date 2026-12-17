package api

import (
	"testing"

	mailv1 "github.com/kodbrew/openoutbox/gen/openoutbox/v1"
	"github.com/kodbrew/openoutbox/internal/policy"
	"github.com/kodbrew/openoutbox/internal/store"
)

// identitySenders mirrors Send's decision: an exact address reserved for another application is left out, one
// reserved for the caller stays; exact addresses need the rule and a ready domain, domain and prefix rules a ready
// domain; an unregistered domain is UNSPECIFIED with domain_not_registered.
func TestIdentitySenders(t *testing.T) {
	var rules []policy.Rule
	for _, s := range []string{"billing@acme.example", "login@acme.example", "own@acme.example", "*@acme.example",
		"news-*@news.example", "hello@broken.example", "x@nowhere.example"} {
		r, err := policy.ParseRule(s)
		if err != nil {
			t.Fatal(err)
		}
		rules = append(rules, r)
	}
	pol := policy.Sender{App: "acme", Rules: rules, Reserved: map[string]string{"login@acme.example": "sso", "own@acme.example": "acme"}}
	views := []store.RuleView{
		{Rule: "*@acme.example", Domain: "acme.example", Status: store.DomainReady},
		{Rule: "billing@acme.example", Domain: "acme.example", Status: store.DomainReady},
		{Rule: "hello@broken.example", Domain: "broken.example", Status: store.DomainBroken, Detail: "dkim_failed"},
		{Rule: "login@acme.example", Domain: "acme.example", Status: store.DomainReady},
		{Rule: "news-*@news.example", Domain: "news.example", Status: store.DomainVerifying, Detail: "dkim_pending"},
		{Rule: "own@acme.example", Domain: "acme.example", Status: store.DomainReady},
		{Rule: "x@nowhere.example", Domain: "nowhere.example"},
	}
	got := identitySenders(pol, views)
	want := []*mailv1.IdentitySender{
		{Pattern: "*@acme.example", Domain: "acme.example", Status: mailv1.DomainStatus_DOMAIN_STATUS_READY, Sendable: true},
		{Pattern: "billing@acme.example", Domain: "acme.example", Status: mailv1.DomainStatus_DOMAIN_STATUS_READY, Sendable: true},
		{Pattern: "hello@broken.example", Domain: "broken.example", Status: mailv1.DomainStatus_DOMAIN_STATUS_BROKEN, Detail: "dkim_failed"},
		{Pattern: "news-*@news.example", Domain: "news.example", Status: mailv1.DomainStatus_DOMAIN_STATUS_VERIFYING, Detail: "dkim_pending"},
		{Pattern: "own@acme.example", Domain: "acme.example", Status: mailv1.DomainStatus_DOMAIN_STATUS_READY, Sendable: true},
		{Pattern: "x@nowhere.example", Domain: "nowhere.example", Detail: "domain_not_registered"},
	}
	if len(got) != len(want) {
		t.Fatalf("senders = %v", got)
	}
	for i := range want {
		g, w := got[i], want[i]
		if g.Pattern != w.Pattern || g.Domain != w.Domain || g.Status != w.Status || g.Detail != w.Detail || g.Sendable != w.Sendable {
			t.Errorf("sender %d = %v, want %v", i, g, w)
		}
	}

	// sendable agrees with policy.Sender.Check for every exact address listed.
	ready := map[string]bool{"acme.example": true}
	pol.Ready = func(d string) bool { return ready[d] }
	for _, g := range got {
		if r, _ := policy.ParseRule(g.Pattern); r.Domain == "" {
			if ok := pol.Check(r.Address) == nil; ok != g.Sendable {
				t.Errorf("%s: sendable %v, Check says %v", g.Pattern, g.Sendable, ok)
			}
		}
	}

	if out := identitySenders(pol, nil); out == nil || len(out) != 0 {
		t.Fatalf("no rules = %v", out)
	}
}
