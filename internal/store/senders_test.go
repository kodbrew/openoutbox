package store_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/kodbrew/openoutbox/internal/policy"
	"github.com/kodbrew/openoutbox/internal/store"
)

// Prefix rules are stored and read back like the other rules, allow what they should through SenderPolicy, are not
// listed as exact senders, and their overlaps with other applications' reserved addresses are reported.
func TestPrefixRulesAndOverlaps(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	for _, step := range []error{
		f.s.AddSenderRule(ctx, f.app.ID, "NoReply-*@Acme.example"),
		f.s.AddSenderRule(ctx, f.app.ID, "billing@acme.example"),
		f.s.AddSenderRule(ctx, f.authApp.ID, "noreply-login@acme.example"),
		f.s.ReserveSender(ctx, f.authApp.ID, "noreply-login@acme.example"),
		f.s.SetDomainStatus(ctx, "acme.example", "ready", ""),
	} {
		if step != nil {
			t.Fatal(step)
		}
	}
	if err := f.s.AddSenderRule(ctx, f.app.ID, "no*reply@acme.example"); !errors.Is(err, policy.ErrInvalidAddress) {
		t.Fatalf("a star inside the local part: %v", err)
	}
	pol, err := f.s.SenderPolicy(ctx, "acme")
	if err != nil {
		t.Fatal(err)
	}
	for addr, want := range map[string]error{
		"noreply-orders@acme.example": nil,
		"billing@acme.example":        nil,
		"noreply@acme.example":        policy.ErrSenderNotAllowed,
		"noreply-login@acme.example":  policy.ErrSenderReserved,
	} {
		if err := pol.Check(addr); !errors.Is(err, want) && !(err == nil && want == nil) {
			t.Errorf("Check(%s) = %v, want %v", addr, err, want)
		}
	}
	senders, err := f.s.ListSenders(ctx, "acme")
	if err != nil || len(senders) != 1 || senders[0].Address != "billing@acme.example" {
		t.Fatalf("exact senders = %+v, %v", senders, err)
	}
	a, err := f.s.AppInfoBySlug(ctx, "acme")
	if err != nil {
		t.Fatal(err)
	}
	want := policy.Overlap{App: "acme", Rule: "noreply-*@acme.example", Address: "noreply-login@acme.example", Owner: "sso"}
	if len(a.Overlaps) != 1 || a.Overlaps[0] != want {
		t.Fatalf("acme overlaps = %+v", a.Overlaps)
	}
	// The owner sees the same overlap from its side; ListApps fills it too.
	apps, err := f.s.ListApps(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range apps {
		if len(x.Overlaps) != 1 || x.Overlaps[0] != want {
			t.Errorf("%s overlaps = %+v", x.Slug, x.Overlaps)
		}
	}
	if owner, err := f.s.ReservedOwner(ctx, "NoReply-Login@acme.example"); err != nil || owner != "sso" {
		t.Fatalf("reserved owner = %q, %v", owner, err)
	}
	if owner, err := f.s.ReservedOwner(ctx, "free@acme.example"); err != nil || owner != "" {
		t.Fatalf("not reserved = %q, %v", owner, err)
	}
}

// The default sender is stored with the application, read back everywhere, and handed to the send path in the policy.
func TestDefaultFromStored(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	if a, _ := f.s.AppBySlug(ctx, "acme"); a.DefaultFrom != "" || a.DefaultFromName != "" {
		t.Fatalf("a new application has a default: %+v", a)
	}
	b, err := f.s.CreateApp(ctx, store.App{Slug: "beta", DefaultFrom: "hello@beta.example", DefaultFromName: "Beta"})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := f.s.AppBySlug(ctx, "beta"); got.DefaultFrom != "hello@beta.example" || got.DefaultFromName != "Beta" {
		t.Fatalf("created = %+v", got)
	}
	b.DefaultFrom, b.DefaultFromName = "news@beta.example", "Beta Haber"
	if err := f.s.UpdateApp(ctx, b); err != nil {
		t.Fatal(err)
	}
	info, err := f.s.AppInfoBySlug(ctx, "beta")
	if err != nil || info.DefaultFrom != "news@beta.example" || info.DefaultFromName != "Beta Haber" {
		t.Fatalf("info = %+v, %v", info, err)
	}
	pol, err := f.s.SenderPolicy(ctx, "beta")
	if err != nil || pol.DefaultFrom != "news@beta.example" || pol.DefaultFromName != "Beta Haber" {
		t.Fatalf("policy = %+v, %v", pol, err)
	}
	b.DefaultFromName = strings.Repeat("x", 101)
	if err := f.s.UpdateApp(ctx, b); err == nil {
		t.Fatal("a display name over 100 characters was stored")
	}

	// The panel's flag: whether the rules still allow the default From, read with the application.
	issue := func() string {
		t.Helper()
		info, err := f.s.AppInfoBySlug(ctx, "beta")
		if err != nil {
			t.Fatal(err)
		}
		all, err := f.s.ListApps(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range all {
			if a.Slug == "beta" && a.DefaultFromIssue != info.DefaultFromIssue {
				t.Fatalf("list and one disagree: %q, %q", a.DefaultFromIssue, info.DefaultFromIssue)
			}
		}
		return info.DefaultFromIssue
	}
	if got := issue(); got != "sender_not_allowed" { // no rule yet
		t.Fatalf("without a rule: %q", got)
	}
	if err := f.s.AddSenderRule(ctx, b.ID, "*@beta.example"); err != nil {
		t.Fatal(err)
	}
	if got := issue(); got != "" {
		t.Fatalf("allowed: %q", got)
	}
	acme, _ := f.s.AppBySlug(ctx, "acme")
	if err := f.s.ReserveSender(ctx, acme.ID, "news@beta.example"); err != nil {
		t.Fatal(err)
	}
	if got := issue(); got != "sender_reserved" {
		t.Fatalf("reserved for another application: %q", got)
	}
	if err := f.s.UnreserveSender(ctx, acme.ID, "news@beta.example"); err != nil {
		t.Fatal(err)
	}
	if err := f.s.RemoveSenderRule(ctx, b.ID, "*@beta.example"); err != nil {
		t.Fatal(err)
	}
	if got := issue(); got != "sender_not_allowed" {
		t.Fatalf("after the rule was removed: %q", got)
	}
}

// New applications get the sender_domains Reply-To mode; UpdateApp keeps the mode when it is left empty; the policy
// carries it to the send path.
func TestReplyToPolicyStored(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	a, err := f.s.AppBySlug(ctx, "acme")
	if err != nil || a.ReplyToMode != policy.ReplyToSenderDomains || len(a.ReplyToDomains) != 0 {
		t.Fatalf("new application = %+v, %v", a, err)
	}
	a.ReplyToMode, a.ReplyToDomains = policy.ReplyToDomains, []string{"support.example"}
	if err := f.s.UpdateApp(ctx, a); err != nil {
		t.Fatal(err)
	}
	a.ReplyToMode, a.ReplyToDomains = "", nil // keeps the policy
	a.Weight = 3
	if err := f.s.UpdateApp(ctx, a); err != nil {
		t.Fatal(err)
	}
	info, err := f.s.AppInfoBySlug(ctx, "acme")
	if err != nil || info.ReplyToMode != policy.ReplyToDomains || len(info.ReplyToDomains) != 1 || info.Weight != 3 {
		t.Fatalf("info = %+v, %v", info, err)
	}
	pol, err := f.s.SenderPolicy(ctx, "acme")
	if err != nil || pol.CheckReplyTo("help@support.example") != nil || pol.CheckReplyTo("help@acme.example") == nil {
		t.Fatalf("policy = %+v, %v", pol, err)
	}
	a.ReplyToMode = "everything"
	if err := f.s.UpdateApp(ctx, a); err == nil {
		t.Fatal("an unknown mode was stored")
	}
	// An unknown application allows no Reply-To.
	if pol, err := f.s.SenderPolicy(ctx, "nobody"); err != nil || pol.CheckReplyTo("x@acme.example") == nil {
		t.Fatalf("unknown application = %+v, %v", pol, err)
	}
}

// ClaimSender reserves a free address, is idempotent for its owner and never moves a reservation (it names the owner);
// ReserveSender, the CLI's path, still does. It runs with the production role's privileges (the advisory lock).
func TestClaimSender(t *testing.T) {
	f := setupApp(t)
	ctx := context.Background()
	claim := func(appID uuid.UUID, addr string) string {
		t.Helper()
		var owner string
		if err := f.s.InTx(ctx, func(tx *store.Store) (err error) {
			owner, err = tx.ClaimSender(ctx, appID, addr)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return owner
	}
	if got := claim(f.app.ID, "NoReply@Acme.example"); got != "" {
		t.Fatalf("free address: %q", got)
	}
	if got := claim(f.app.ID, "noreply@acme.example"); got != "" {
		t.Fatalf("again for its owner: %q", got)
	}
	if got := claim(f.authApp.ID, "noreply@acme.example"); got != "acme" {
		t.Fatalf("another application's: %q", got)
	}
	if owner, err := f.s.ReservedOwner(ctx, "noreply@acme.example"); err != nil || owner != "acme" {
		t.Fatalf("owner after a refused claim: %q %v", owner, err)
	}
	if err := f.s.InTx(ctx, func(tx *store.Store) error {
		_, err := tx.ClaimSender(ctx, f.app.ID, "not an address")
		return err
	}); !errors.Is(err, policy.ErrInvalidAddress) {
		t.Fatalf("invalid address: %v", err)
	}
	if err := f.s.ReserveSender(ctx, f.authApp.ID, "noreply@acme.example"); err != nil {
		t.Fatal(err)
	}
	if owner, err := f.s.ReservedOwner(ctx, "noreply@acme.example"); err != nil || owner != "sso" {
		t.Fatalf("owner after ReserveSender: %q %v", owner, err)
	}
}

// SenderRuleViews returns every rule of the one application (exact, domain and prefix) in byte order, each with its
// domain's state; an unregistered domain has an empty status. Another application's rules never appear.
func TestSenderRuleViews(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	for _, step := range []error{
		f.s.AddSenderRule(ctx, f.app.ID, "billing@acme.example"),
		f.s.AddSenderRule(ctx, f.app.ID, "*@acme.example"),
		f.s.AddSenderRule(ctx, f.app.ID, "news-*@news.example"),
		f.s.AddSenderRule(ctx, f.app.ID, "x@nowhere.example"),
		f.s.AddSenderRule(ctx, f.authApp.ID, "login@acme.example"),
		f.s.AddSenderRule(ctx, f.authApp.ID, "*@sso.example"),
		f.s.SetDomainStatus(ctx, "acme.example", "ready", ""),
		f.s.SetDomainStatus(ctx, "news.example", "verifying", "dkim_pending"),
		f.s.SetDomainStatus(ctx, "sso.example", "ready", ""),
	} {
		if step != nil {
			t.Fatal(step)
		}
	}
	got, err := f.s.SenderRuleViews(ctx, "acme")
	if err != nil {
		t.Fatal(err)
	}
	want := []store.RuleView{
		{Rule: "*@acme.example", Domain: "acme.example", Status: "ready"},
		{Rule: "billing@acme.example", Domain: "acme.example", Status: "ready"},
		{Rule: "news-*@news.example", Domain: "news.example", Status: "verifying", Detail: "dkim_pending"},
		{Rule: "x@nowhere.example", Domain: "nowhere.example"},
	}
	if len(got) != len(want) {
		t.Fatalf("views = %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("view %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	sso, err := f.s.SenderRuleViews(ctx, "sso")
	if err != nil || len(sso) != 2 || sso[0].Rule != "*@sso.example" || sso[1].Rule != "login@acme.example" {
		t.Fatalf("sso views = %+v, %v", sso, err)
	}
	if none, err := f.s.SenderRuleViews(ctx, "nobody"); err != nil || len(none) != 0 {
		t.Fatalf("unknown app = %+v, %v", none, err)
	}
}
