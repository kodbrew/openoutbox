package domains_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sesv2"
	"github.com/aws/aws-sdk-go-v2/service/sesv2/types"

	"github.com/kodbrew/openoutbox/internal/cloudflare"
	"github.com/kodbrew/openoutbox/internal/domains"
	"github.com/kodbrew/openoutbox/internal/store"
	"github.com/kodbrew/openoutbox/internal/testdb"
)

type fakeSES struct {
	mu       sync.Mutex
	exists   bool
	verified bool
	mailFrom string
	created  int
}

func (f *fakeSES) GetEmailIdentity(_ context.Context, in *sesv2.GetEmailIdentityInput, _ ...func(*sesv2.Options)) (*sesv2.GetEmailIdentityOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.exists {
		return nil, &types.NotFoundException{Message: aws.String("no identity")}
	}
	st := types.DkimStatusPending
	mfs := types.MailFromDomainStatusPending
	if f.verified {
		st, mfs = types.DkimStatusSuccess, types.MailFromDomainStatusSuccess
	}
	return &sesv2.GetEmailIdentityOutput{
		VerifiedForSendingStatus: f.verified,
		DkimAttributes:           &types.DkimAttributes{Status: st, Tokens: []string{"tok1", "tok2", "tok3"}},
		MailFromAttributes:       &types.MailFromAttributes{MailFromDomain: aws.String(f.mailFrom), MailFromDomainStatus: mfs},
	}, nil
}

func (f *fakeSES) CreateEmailIdentity(_ context.Context, in *sesv2.CreateEmailIdentityInput, _ ...func(*sesv2.Options)) (*sesv2.CreateEmailIdentityOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.exists = true
	f.created++
	return &sesv2.CreateEmailIdentityOutput{DkimAttributes: &types.DkimAttributes{Tokens: []string{"tok1", "tok2", "tok3"}}}, nil
}

func (f *fakeSES) PutEmailIdentityMailFromAttributes(_ context.Context, in *sesv2.PutEmailIdentityMailFromAttributesInput, _ ...func(*sesv2.Options)) (*sesv2.PutEmailIdentityMailFromAttributesOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mailFrom = aws.ToString(in.MailFromDomain)
	return &sesv2.PutEmailIdentityMailFromAttributesOutput{}, nil
}

type fakeDNS struct {
	mu      sync.Mutex
	zones   map[string]string // zone → id
	records []cloudflare.Record
}

func (f *fakeDNS) ZoneID(_ context.Context, name string) (string, string, error) {
	for z, id := range f.zones {
		if name == z || strings.HasSuffix(name, "."+z) {
			return id, z, nil
		}
	}
	return "", "", fmt.Errorf("cloudflare: no zone for %s in this account", name)
}

func (f *fakeDNS) Find(_ context.Context, _, typ, name string) ([]cloudflare.Record, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []cloudflare.Record
	for _, r := range f.records {
		if r.Type == typ && r.Name == name {
			out = append(out, r)
		}
	}
	return out, nil
}

func (f *fakeDNS) Create(_ context.Context, _ string, r cloudflare.Record) (string, error) {
	if !cloudflare.Allowed(r.Type, r.Name) {
		return "", cloudflare.ErrNotAllowed
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.records = append(f.records, r)
	return "id", nil
}

func (f *fakeDNS) has(typ, name, content string) bool {
	for _, r := range f.records {
		if r.Type == typ && r.Name == name && r.Content == content {
			return true
		}
	}
	return false
}

func setup(t *testing.T) (*store.Store, *domains.Provisioner, *fakeSES, *fakeDNS) {
	t.Helper()
	ctx := context.Background()
	st := store.New(testdb.New(t), []byte("test-pepper-test-pepper-test-pep"))
	if _, err := st.CreateApp(ctx, store.App{Slug: "platform", Name: "Platform", ActsFor: []string{"acme"}}); err != nil {
		t.Fatal(err)
	}
	if err := st.AllowZone(ctx, "platform", "acme.example"); err != nil {
		t.Fatal(err)
	}
	if err := st.AllowZone(ctx, "platform", "elsewhere.example"); err != nil {
		t.Fatal(err)
	}
	ses := &fakeSES{}
	dns := &fakeDNS{zones: map[string]string{"acme.example": "z1"}}
	p := &domains.Provisioner{SES: ses, DNS: dns, Store: st, Log: slog.New(slog.NewJSONHandler(io.Discard, nil))}
	return st, p, ses, dns
}

func TestRegisterSetsUpAndBecomesReady(t *testing.T) {
	st, p, ses, dns := setup(t)
	ctx := context.Background()
	v, err := st.RegisterSender(ctx, "platform", "No-Reply@Acme.example")
	if err != nil || v.Address != "no-reply@acme.example" || v.Status != store.DomainPending {
		t.Fatalf("register = %+v, %v", v, err)
	}
	if err := p.RunDue(ctx); err != nil {
		t.Fatal(err)
	}
	if ses.created != 1 || ses.mailFrom != "send.acme.example" {
		t.Fatalf("ses: created %d, mail from %q", ses.created, ses.mailFrom)
	}
	for _, want := range [][3]string{
		{"CNAME", "tok1._domainkey.acme.example", "tok1.dkim.amazonses.com"},
		{"CNAME", "tok3._domainkey.acme.example", "tok3.dkim.amazonses.com"},
		{"MX", "send.acme.example", "feedback-smtp.eu-central-1.amazonses.com"},
		{"TXT", "send.acme.example", "v=spf1 include:amazonses.com ~all"},
		{"TXT", "_dmarc.acme.example", "v=DMARC1; p=none;"},
	} {
		if !dns.has(want[0], want[1], want[2]) {
			t.Errorf("missing %v; have %+v", want, dns.records)
		}
	}
	v, _ = st.GetSender(ctx, "platform", "no-reply@acme.example")
	if v.Status != store.DomainVerifying || v.Detail != "dkim_pending" {
		t.Fatalf("after setup = %+v", v)
	}
	// Not ready yet: sending from it is refused.
	pol, _ := st.SenderPolicy(ctx, "platform")
	if err := pol.Check("no-reply@acme.example"); err == nil {
		t.Fatal("sending allowed before the domain is ready")
	}

	// SES verifies; the next check (forced due) marks it ready, writes no duplicate record.
	ses.verified = true
	n := len(dns.records)
	if _, err := st.Pool().Exec(ctx, `UPDATE domains SET next_check_at = now()`); err != nil {
		t.Fatal(err)
	}
	if err := p.RunDue(ctx); err != nil {
		t.Fatal(err)
	}
	v, _ = st.GetSender(ctx, "platform", "no-reply@acme.example")
	if v.Status != store.DomainReady || v.ReadySince == nil || len(dns.records) != n {
		t.Fatalf("ready = %+v, records %d → %d", v, n, len(dns.records))
	}
	pol, _ = st.SenderPolicy(ctx, "platform")
	if err := pol.Check("no-reply@acme.example"); err != nil {
		t.Fatalf("ready sender refused: %v", err)
	}
	if err := pol.Check("billing@acme.example"); err == nil {
		t.Fatal("an address that was not registered is allowed")
	}

	// A check that fails after ready: broken.
	ses.verified = false
	_, _ = st.Pool().Exec(ctx, `UPDATE domains SET next_check_at = now()`)
	_ = p.RunDue(ctx)
	if v, _ = st.GetSender(ctx, "platform", "no-reply@acme.example"); v.Status != store.DomainBroken {
		t.Fatalf("after failure = %+v", v)
	}
}

func TestExistingDMARCAndSPFConflict(t *testing.T) {
	st, p, _, dns := setup(t)
	ctx := context.Background()
	dns.records = []cloudflare.Record{
		{Type: "TXT", Name: "_dmarc.acme.example", Content: "v=DMARC1; p=quarantine; rua=mailto:x@example.com"},
		{Type: "TXT", Name: "send.acme.example", Content: "v=spf1 include:_spf.other.example ~all"},
	}
	if _, err := st.RegisterSender(ctx, "platform", "no-reply@acme.example"); err != nil {
		t.Fatal(err)
	}
	_ = p.RunDue(ctx)
	v, _ := st.GetSender(ctx, "platform", "no-reply@acme.example")
	if v.Status != store.DomainBroken || v.Detail != "dns_conflict:send.acme.example" {
		t.Fatalf("conflict = %+v", v)
	}
	for _, r := range dns.records {
		if r.Name == "_dmarc.acme.example" && r.Content == "v=DMARC1; p=none;" {
			t.Fatal("an existing DMARC policy was weakened")
		}
	}
}

func TestExternalAndZoneRules(t *testing.T) {
	st, p, ses, _ := setup(t)
	ctx := context.Background()
	if _, err := st.RegisterSender(ctx, "platform", "a@elsewhere.example"); err != nil {
		t.Fatal(err)
	}
	_ = p.RunDue(ctx)
	v, _ := st.GetSender(ctx, "platform", "a@elsewhere.example")
	if v.Status != store.DomainExternal || ses.created != 0 {
		t.Fatalf("external = %+v, ses created %d", v, ses.created)
	}
	if _, err := st.RegisterSender(ctx, "platform", "a@globex.example"); !errors.Is(err, store.ErrZoneNotAllowed) {
		t.Fatalf("outside sender zones: %v", err)
	}
	if _, err := st.RegisterSender(ctx, "platform", "a@sub.acme.example"); err != nil {
		t.Fatalf("subdomain of an allowed zone: %v", err)
	}
}

func TestSubdomainGetsNoDMARC(t *testing.T) {
	st, p, _, dns := setup(t)
	ctx := context.Background()
	if _, err := st.RegisterSender(ctx, "platform", "news@news.acme.example"); err != nil {
		t.Fatal(err)
	}
	if err := p.RunDue(ctx); err != nil {
		t.Fatal(err)
	}
	for _, r := range dns.records {
		if strings.HasPrefix(r.Name, "_dmarc.") {
			t.Fatalf("a subdomain got its own DMARC record (would override the apex policy): %+v", r)
		}
	}
	if !dns.has("MX", "send.news.acme.example", "feedback-smtp.eu-central-1.amazonses.com") {
		t.Fatalf("subdomain MAIL FROM not set up: %+v", dns.records)
	}
}
