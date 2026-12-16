package domains_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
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
	puts     int                        // PutEmailIdentityMailFromAttributes calls
	behavior types.BehaviorOnMxFailure  // of the last put
	mfStatus types.MailFromDomainStatus // when set, the MAIL FROM status SES reports
	// What the identity reports beyond the defaults (Easy DKIM in dkim.amazonses.com, signing on, tokens tok1-3).
	origin     types.DkimSigningAttributesOrigin
	zone       string
	tokens     []string
	dkimStatus types.DkimStatus // when set, the DKIM status SES reports
	signingOff bool
	mxBehavior types.BehaviorOnMxFailure                // when set, the BehaviorOnMxFailure SES reports (else the last put's)
	others     map[string]*sesv2.GetEmailIdentityOutput // other identities by name (a parent domain's)
	asked      []string                                 // the identities GetEmailIdentity was asked for
}

func (f *fakeSES) GetEmailIdentity(_ context.Context, in *sesv2.GetEmailIdentityInput, _ ...func(*sesv2.Options)) (*sesv2.GetEmailIdentityOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	name := aws.ToString(in.EmailIdentity)
	f.asked = append(f.asked, name)
	if o, ok := f.others[name]; ok {
		return o, nil
	}
	if !f.exists {
		return nil, &types.NotFoundException{Message: aws.String("no identity")}
	}
	st := types.DkimStatusPending
	mfs := types.MailFromDomainStatusPending
	if f.verified {
		st, mfs = types.DkimStatusSuccess, types.MailFromDomainStatusSuccess
	}
	if f.mfStatus != "" {
		mfs = f.mfStatus
	}
	if f.dkimStatus != "" {
		st = f.dkimStatus
	}
	tokens := f.tokens
	if tokens == nil {
		tokens = []string{"tok1", "tok2", "tok3"}
	}
	origin := f.origin
	if origin == "" {
		origin = types.DkimSigningAttributesOriginAwsSes
	}
	behavior := f.mxBehavior
	if behavior == "" {
		behavior = f.behavior
	}
	var zone *string
	if f.zone != "" {
		zone = aws.String(f.zone)
	}
	return &sesv2.GetEmailIdentityOutput{
		VerifiedForSendingStatus: f.verified,
		DkimAttributes: &types.DkimAttributes{Status: st, Tokens: tokens, SigningEnabled: !f.signingOff,
			SigningAttributesOrigin: origin, SigningHostedZone: zone},
		MailFromAttributes: &types.MailFromAttributes{MailFromDomain: aws.String(f.mailFrom), MailFromDomainStatus: mfs,
			BehaviorOnMxFailure: behavior},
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
	f.behavior = in.BehaviorOnMxFailure
	f.mxBehavior = ""
	f.puts++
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

func (f *fakeDNS) Create(_ context.Context, _, zone string, r cloudflare.Record) (string, error) {
	if !cloudflare.AllowedRecord(zone, r) {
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
	// Another SPF record at the MAIL FROM name: no second one is written, and no MX either; the DKIM records are, and
	// the domain is not held back (SES sends with its own MAIL FROM).
	d, _ := st.DomainByName(ctx, "acme.example")
	if d.Status == store.DomainBroken || d.MailFromConflict != `TXT "v=spf1 include:_spf.other.example ~all"` {
		t.Fatalf("conflict = %+v", d)
	}
	if dns.has("TXT", "send.acme.example", domains.SPFValue) || dns.has("MX", "send.acme.example", "feedback-smtp.eu-central-1.amazonses.com") ||
		!dns.has("CNAME", "tok1._domainkey.acme.example", "tok1.dkim.amazonses.com") {
		t.Fatalf("records = %+v", dns.records)
	}
	for _, r := range dns.records {
		if r.Name == "_dmarc.acme.example" && r.Content == "v=DMARC1; p=none;" {
			t.Fatal("an existing DMARC policy was weakened")
		}
	}
}

// Cloudflare mode: a MAIL FROM name with another MX (it receives mail) or another SPF record gets no record from
// OpenOutbox, the conflict names what is there, and an admin's change to such a name is refused (MailFromInUse). One
// SPF record that already includes amazonses.com is used as it is, never doubled.
func TestMailFromNameInUseOnCloudflare(t *testing.T) {
	st, p, ses, dns := setup(t)
	ctx := context.Background()
	mx := 10
	dns.records = []cloudflare.Record{{Type: "MX", Name: "send.acme.example", Content: "mx.other.example", Priority: &mx}}
	if _, err := st.RegisterSender(ctx, "platform", "a@acme.example"); err != nil {
		t.Fatal(err)
	}
	ses.verified = true
	if err := p.RunDue(ctx); err != nil {
		t.Fatal(err)
	}
	d, _ := st.DomainByName(ctx, "acme.example")
	if d.MailFromConflict != "MX mx.other.example" || d.Status != store.DomainReady {
		t.Fatalf("MX in use: %+v", d)
	}
	if dns.has("MX", "send.acme.example", "feedback-smtp.eu-central-1.amazonses.com") || dns.has("TXT", "send.acme.example", domains.SPFValue) {
		t.Fatalf("a record was written next to another MX: %+v", dns.records)
	}
	// The pre-check of an admin's change: MX and SPF cases; a free name.
	dns.records = append(dns.records, cloudflare.Record{Type: "TXT", Name: "rp.acme.example", Content: "v=spf1 -all"},
		cloudflare.Record{Type: "TXT", Name: "rp.acme.example", Content: "site-verification=x"})
	for name, want := range map[string]string{"send.acme.example": "MX mx.other.example", "rp.acme.example": `TXT "v=spf1 -all"`, "free.acme.example": ""} {
		if got, err := p.MailFromInUse(ctx, d, name); err != nil || got != want {
			t.Errorf("%s: in use %q, %v; want %q", name, got, err, want)
		}
	}
	// The other MX is gone: the records are written, and the conflict is cleared.
	dns.records = []cloudflare.Record{{Type: "TXT", Name: "send.acme.example", Content: "v=spf1 include:amazonses.com include:_spf.other.example ~all"}}
	if d, err := p.CheckNow(ctx, "acme.example"); err != nil || d.MailFromConflict != "" {
		t.Fatalf("after: %+v, %v", d, err)
	}
	if !dns.has("MX", "send.acme.example", "feedback-smtp.eu-central-1.amazonses.com") || dns.has("TXT", "send.acme.example", domains.SPFValue) {
		t.Fatalf("records after = %+v", dns.records)
	}
	// Two SPF records (both with amazonses.com) are a permanent error: in use.
	dns.records = append(dns.records, cloudflare.Record{Type: "TXT", Name: "send.acme.example", Content: domains.SPFValue})
	if got, _ := p.MailFromInUse(ctx, d, "send.acme.example"); !strings.Contains(got, "include:_spf.other.example") || !strings.Contains(got, domains.SPFValue) {
		t.Fatalf("two SPF records: %q", got)
	}
}

// Manual mode: the lookup marks the MAIL FROM records in use and the domain carries the same conflict; the pre-check of
// an admin's change reads public DNS.
func TestMailFromNameInUseManual(t *testing.T) {
	st, p, ses, _ := setup(t)
	ctx := context.Background()
	p.DNS = nil
	res := newResolver()
	p.Resolver = res
	if _, err := st.RegisterSender(ctx, "platform", "a@elsewhere.example"); err != nil {
		t.Fatal(err)
	}
	if err := p.RunDue(ctx); err != nil {
		t.Fatal(err)
	}
	d, _ := st.DomainByName(ctx, "elsewhere.example")
	recs := domains.Records(d.Domain, "", d.DKIMTokens)
	res.publish(recs) // ours, and next to them another MX and another SPF record
	res.mx["send.elsewhere.example"] = append(res.mx["send.elsewhere.example"], "inbound.other.example")
	res.txt["send.elsewhere.example"] = append(res.txt["send.elsewhere.example"], "v=spf1 include:_spf.other.example ~all")
	ses.verified = true
	got, err := p.CheckNow(ctx, d.Domain)
	want := `MX inbound.other.example; TXT "v=spf1 include:_spf.other.example ~all"`
	if err != nil || got.MailFromConflict != want || got.Status != store.DomainReady {
		t.Fatalf("manual in use: %+v, %v", got, err)
	}
	look, err := domains.LookupDomain(ctx, res, got, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range look {
		if r.Purpose == domains.PurposeMailFrom && (r.Status != domains.RecordInUse || len(r.Current) != 1) {
			t.Errorf("%s %s: %s %v", r.Type, r.Name, r.Status, r.Current)
		}
	}
	for name, want := range map[string]string{"send.elsewhere.example": want, "bounce.elsewhere.example": ""} {
		if got, err := p.MailFromInUse(ctx, got, name); err != nil || got != want {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}
	res.mx["mail.elsewhere.example"] = []string{"aspmx.l.google.com"}
	if got, _ := p.MailFromInUse(ctx, got, "mail.elsewhere.example"); got != "MX aspmx.l.google.com" {
		t.Errorf("mail: %q", got)
	}
}

func TestZoneRules(t *testing.T) {
	st, _, _, _ := setup(t)
	ctx := context.Background()
	if _, err := st.RegisterSender(ctx, "platform", "a@globex.example"); !errors.Is(err, store.ErrZoneNotAllowed) {
		t.Fatalf("outside sender zones: %v", err)
	}
	if _, err := st.RegisterSender(ctx, "platform", "a@sub.acme.example"); err != nil {
		t.Fatalf("subdomain of an allowed zone: %v", err)
	}
}

// fakeResolver is public DNS for manual domains: name → records.
type fakeResolver struct {
	mu    sync.Mutex
	cname map[string]string
	mx    map[string][]string
	txt   map[string][]string
}

func newResolver() *fakeResolver {
	return &fakeResolver{cname: map[string]string{}, mx: map[string][]string{}, txt: map[string][]string{}}
}

func nxdomain(name string) error {
	return &net.DNSError{Err: "no such host", Name: name, IsNotFound: true}
}

func (f *fakeResolver) LookupCNAME(_ context.Context, host string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if v, ok := f.cname[host]; ok {
		return v + ".", nil
	}
	return "", nxdomain(host)
}

func (f *fakeResolver) LookupMX(_ context.Context, name string) ([]*net.MX, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*net.MX
	for _, h := range f.mx[name] {
		out = append(out, &net.MX{Host: h + ".", Pref: 10})
	}
	if len(out) == 0 {
		return nil, nxdomain(name)
	}
	return out, nil
}

func (f *fakeResolver) LookupTXT(_ context.Context, name string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if v, ok := f.txt[name]; ok {
		return v, nil
	}
	return nil, nxdomain(name)
}

// publish puts every record the domain needs into the fake public DNS.
func (f *fakeResolver) publish(recs []domains.Record) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range recs {
		switch r.Type {
		case "CNAME":
			f.cname[r.Name] = r.Value
		case "MX":
			f.mx[r.Name] = append(f.mx[r.Name], r.Value)
		case "TXT":
			f.txt[r.Name] = append(f.txt[r.Name], r.Value)
		}
	}
}

func TestRecordsBuilder(t *testing.T) {
	recs := domains.Records("acme.example", "us-east-1", []string{"a", "b", "c"})
	want := []domains.Record{
		{Type: "MX", Name: "send.acme.example", Value: "feedback-smtp.us-east-1.amazonses.com", Priority: 10},
		{Type: "TXT", Name: "send.acme.example", Value: "v=spf1 include:amazonses.com ~all"},
		{Type: "CNAME", Name: "a._domainkey.acme.example", Value: "a.dkim.amazonses.com"},
		{Type: "CNAME", Name: "b._domainkey.acme.example", Value: "b.dkim.amazonses.com"},
		{Type: "CNAME", Name: "c._domainkey.acme.example", Value: "c.dkim.amazonses.com"},
	}
	if len(recs) != len(want) {
		t.Fatalf("records = %+v", recs)
	}
	for i := range want {
		if recs[i] != want[i] {
			t.Errorf("record %d = %+v, want %+v", i, recs[i], want[i])
		}
	}
	if r := domains.Records("x.example", "", nil); r[0].Value != "feedback-smtp.eu-central-1.amazonses.com" {
		t.Errorf("default region: %+v", r[0])
	}
	// Every record the builder makes is one the Cloudflare client allows writing.
	for _, r := range append(recs, domains.DMARCRecord("acme.example")) {
		if !cloudflare.Allowed(r.Type, r.Name) {
			t.Errorf("not writable on Cloudflare: %+v", r)
		}
	}
}

func TestLookupRecordsStatuses(t *testing.T) {
	res := newResolver()
	ctx := context.Background()
	toks := []string{"t1", "t2", "t3"}
	res.publish(domains.Records("acme.example", "", toks)[2:3]) // one DKIM CNAME only
	res.txt["send.acme.example"] = []string{"v=spf1 include:_spf.other.example ~all"}
	res.mx["send.acme.example"] = []string{"mx.other.example"}
	recs, err := domains.LookupRecords(ctx, res, "acme.example", "", toks)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, r := range recs {
		got[r.Type+" "+r.Name] = r.Status
	}
	want := map[string]string{
		"MX send.acme.example":             domains.RecordInUse,
		"TXT send.acme.example":            domains.RecordInUse,
		"CNAME t1._domainkey.acme.example": domains.RecordOK,
		"CNAME t2._domainkey.acme.example": domains.RecordMissing,
		"CNAME t3._domainkey.acme.example": domains.RecordMissing,
		"TXT _dmarc.acme.example":          domains.RecordMissing,
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q (all: %v)", k, got[k], v, got)
		}
	}
	// A parent's DMARC policy is inherited: a subdomain is not asked for its own.
	res.txt["_dmarc.acme.example"] = []string{"v=DMARC1; p=quarantine"}
	recs, err = domains.LookupRecords(ctx, res, "news.acme.example", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range recs {
		if strings.HasPrefix(r.Name, "_dmarc.") {
			t.Fatalf("DMARC asked for under a parent policy: %+v", r)
		}
	}
	// A timeout is an error, not "missing".
	if _, err := domains.LookupRecords(ctx, timeoutResolver{newResolver()}, "acme.example", "", toks); err == nil {
		t.Fatal("a DNS timeout read as missing records")
	}
}

type timeoutResolver struct{ *fakeResolver }

func (timeoutResolver) LookupMX(context.Context, string) ([]*net.MX, error) {
	return nil, &net.DNSError{Err: "i/o timeout", IsTimeout: true}
}

func TestModeSelection(t *testing.T) {
	st, p, _, _ := setup(t)
	ctx := context.Background()
	p.Resolver = newResolver()
	for _, a := range []string{"a@acme.example", "a@elsewhere.example"} {
		if _, err := st.RegisterSender(ctx, "platform", a); err != nil {
			t.Fatal(err)
		}
	}
	if err := p.RunDue(ctx); err != nil {
		t.Fatal(err)
	}
	for domain, mode := range map[string]string{"acme.example": store.DNSAuto, "elsewhere.example": store.DNSManual} {
		d, err := st.DomainByName(ctx, domain)
		if err != nil || d.DNSMode != mode {
			t.Errorf("%s: mode %q, want %q (%v)", domain, d.DNSMode, mode, err)
		}
	}
	// Without a Cloudflare token every new domain is manual.
	p.DNS = nil
	if err := st.AllowZone(ctx, "platform", "third.example"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RegisterSender(ctx, "platform", "a@third.example"); err != nil {
		t.Fatal(err)
	}
	if _, err := p.CheckNow(ctx, "third.example"); err != nil {
		t.Fatal(err)
	}
	if d, _ := st.DomainByName(ctx, "third.example"); d.DNSMode != store.DNSManual {
		t.Fatalf("no token: mode %q", d.DNSMode)
	}
}

func TestManualDomainBecomesReady(t *testing.T) {
	st, p, ses, dns := setup(t)
	ctx := context.Background()
	res := newResolver()
	p.Resolver = res
	if _, err := st.RegisterSender(ctx, "platform", "a@elsewhere.example"); err != nil {
		t.Fatal(err)
	}
	if err := p.RunDue(ctx); err != nil {
		t.Fatal(err)
	}
	d, _ := st.DomainByName(ctx, "elsewhere.example")
	// The SES identity is created with its MAIL FROM; nothing is written on Cloudflare; the operator has records to add.
	if ses.created != 1 || ses.mailFrom != "send.elsewhere.example" || len(dns.records) != 0 {
		t.Fatalf("ses created %d mail from %q, cloudflare records %+v", ses.created, ses.mailFrom, dns.records)
	}
	if d.DNSMode != store.DNSManual || d.Status != store.DomainPending || !strings.HasPrefix(d.Detail, "dns_missing:") {
		t.Fatalf("after first check = %+v", d)
	}
	// SES verifies, the MAIL FROM records are there but the DKIM records are not: still pending.
	ses.verified = true
	recs := domains.Records(d.Domain, "", d.DKIMTokens)
	res.publish(recs[:2])
	if d, err := p.CheckNow(ctx, d.Domain); err != nil || d.Status != store.DomainPending || d.Detail != "dns_missing:tok1._domainkey.elsewhere.example" {
		t.Fatalf("DKIM missing = %+v, %v", d, err)
	}
	// The operator publishes the DKIM records; the next scheduled check flips it to ready.
	res.publish(recs[2:])
	if _, err := st.Pool().Exec(ctx, `UPDATE domains SET next_check_at = now()`); err != nil {
		t.Fatal(err)
	}
	if err := p.RunDue(ctx); err != nil {
		t.Fatal(err)
	}
	if d, _ = st.DomainByName(ctx, d.Domain); d.Status != store.DomainReady || d.ReadySince == nil || d.MailFromStatus != store.MailFromSuccess {
		t.Fatalf("after records = %+v", d)
	}
}

// The custom MAIL FROM never holds a domain back: SES sends with its own MAIL FROM domain until the custom one
// succeeds (USE_DEFAULT_VALUE), so a domain is ready with its MAIL FROM pending, failed or temporarily failing, and
// without the MAIL FROM records (manual). The state is recorded for the panel; a failed setup can be started again.
func TestMailFromNeverHoldsADomain(t *testing.T) {
	st, p, ses, _ := setup(t)
	ctx := context.Background()
	res := newResolver()
	p.Resolver = res
	for _, a := range []string{"a@acme.example", "a@elsewhere.example"} { // auto, manual
		if _, err := st.RegisterSender(ctx, "platform", a); err != nil {
			t.Fatal(err)
		}
	}
	if err := p.RunDue(ctx); err != nil {
		t.Fatal(err)
	}
	manual, _ := st.DomainByName(ctx, "elsewhere.example")
	for _, r := range domains.Records(manual.Domain, "", manual.DKIMTokens) {
		if r.Type == "CNAME" { // DKIM only: no MAIL FROM MX or SPF
			res.publish([]domains.Record{r})
		}
	}
	ses.verified = true
	for _, mfs := range []types.MailFromDomainStatus{types.MailFromDomainStatusPending, types.MailFromDomainStatusTemporaryFailure,
		types.MailFromDomainStatusFailed} {
		ses.mfStatus = mfs
		for _, name := range []string{"acme.example", "elsewhere.example"} {
			d, err := p.CheckNow(ctx, name)
			want := map[types.MailFromDomainStatus]string{types.MailFromDomainStatusPending: store.MailFromPending,
				types.MailFromDomainStatusTemporaryFailure: store.MailFromTemporaryFailure, types.MailFromDomainStatusFailed: store.MailFromFailed}[mfs]
			if err != nil || d.Status != store.DomainReady || d.Detail != "" || d.MailFromStatus != want {
				t.Fatalf("%s, MAIL FROM %s: %+v, %v", name, mfs, d, err)
			}
		}
	}
	pol, _ := st.SenderPolicy(ctx, "platform")
	if err := pol.Check("a@acme.example"); err != nil {
		t.Fatalf("sending refused while the MAIL FROM failed: %v", err)
	}
	// Retry: the identity's MAIL FROM is set again, falling back to SES's own while its MX is missing.
	puts := ses.puts
	d, _ := st.DomainByName(ctx, "acme.example")
	if mf, err := p.RetryMailFrom(ctx, d); err != nil || mf != "send.acme.example" || ses.puts != puts+1 ||
		ses.behavior != types.BehaviorOnMxFailureUseDefaultValue {
		t.Fatalf("retry = %q, %v; puts %d → %d", mf, err, puts, ses.puts)
	}
	// Without a custom MAIL FROM there is no state and nothing to retry.
	ses.mailFrom = ""
	if d, err := p.CheckNow(ctx, "elsewhere.example"); err != nil || d.MailFromStatus != "" {
		t.Fatalf("no custom MAIL FROM: %+v, %v", d, err)
	}
	if _, err := p.RetryMailFrom(ctx, d); err == nil {
		t.Fatal("retry without a custom MAIL FROM")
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

// A manual domain whose SES identity already exists (set up by hand, with another MAIL FROM) is only read: no write
// call reaches SES, and the records asked for follow the identity's own MAIL FROM.
func TestManualExistingIdentityIsNotModified(t *testing.T) {
	st, p, ses, _ := setup(t)
	ctx := context.Background()
	p.DNS = nil // no Cloudflare token: every domain is manual, and the checks still run
	res := newResolver()
	p.Resolver = res
	ses.exists, ses.verified, ses.mailFrom = true, true, "bounce.elsewhere.example"
	if _, err := st.RegisterSender(ctx, "platform", "a@elsewhere.example"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := st.Pool().Exec(ctx, `UPDATE domains SET next_check_at = now()`); err != nil {
			t.Fatal(err)
		}
		if err := p.RunDue(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if ses.created != 0 || ses.puts != 0 || ses.mailFrom != "bounce.elsewhere.example" {
		t.Fatalf("an existing identity was changed: created %d, mail from puts %d, mail from %q", ses.created, ses.puts, ses.mailFrom)
	}
	d, err := st.DomainByName(ctx, "elsewhere.example")
	if err != nil || d.IdentityOrigin != store.IdentityExisting || d.MailFrom == nil || *d.MailFrom != "bounce.elsewhere.example" {
		t.Fatalf("domain = %+v, %v", d, err)
	}
	if d.Status != store.DomainPending || d.Detail != "dns_missing:tok1._domainkey.elsewhere.example" {
		t.Fatalf("records missing: %+v", d)
	}
	recs := domains.ExpectedRecords(d, "")
	if recs[0].Type != "MX" || recs[0].Name != "bounce.elsewhere.example" || recs[1].Name != "bounce.elsewhere.example" {
		t.Fatalf("expected records: %+v", recs)
	}
	for _, r := range recs {
		if r.Name == "send.elsewhere.example" {
			t.Fatalf("asked for send.<domain> although the identity uses another MAIL FROM: %+v", recs)
		}
	}
	res.publish(recs)
	got, err := p.CheckNow(ctx, d.Domain)
	if err != nil || got.Status != store.DomainReady {
		t.Fatalf("after the records = %+v, %v", got, err)
	}
	if ses.created != 0 || ses.puts != 0 {
		t.Fatalf("an existing identity was changed: created %d, puts %d", ses.created, ses.puts)
	}

	// An existing identity without a custom MAIL FROM: no MX / SPF records are asked for, and it can be ready.
	ses.mailFrom = ""
	if err := st.AllowZone(ctx, "platform", "third.example"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RegisterSender(ctx, "platform", "a@third.example"); err != nil {
		t.Fatal(err)
	}
	third, err := st.DomainByName(ctx, "third.example")
	if err != nil {
		t.Fatal(err)
	}
	third.MailFrom, third.DKIMTokens = new(string), []string{"tok1", "tok2", "tok3"}
	res.publish(domains.ExpectedRecords(third, ""))
	if got, err := p.CheckNow(ctx, "third.example"); err != nil || got.Status != store.DomainReady || got.MailFrom == nil || *got.MailFrom != "" {
		t.Fatalf("no custom MAIL FROM = %+v, %v", got, err)
	}
	if ses.created != 0 || ses.puts != 0 {
		t.Fatalf("an existing identity was changed: created %d, puts %d", ses.created, ses.puts)
	}
}

// Without a Cloudflare token a missing identity is created, with Easy DKIM and MAIL FROM send.<domain>, once.
func TestManualMissingIdentityIsCreated(t *testing.T) {
	st, p, ses, _ := setup(t)
	ctx := context.Background()
	p.DNS = nil
	p.Resolver = newResolver()
	if _, err := st.RegisterSender(ctx, "platform", "a@elsewhere.example"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := st.Pool().Exec(ctx, `UPDATE domains SET next_check_at = now()`); err != nil {
			t.Fatal(err)
		}
		if err := p.RunDue(ctx); err != nil {
			t.Fatal(err)
		}
	}
	d, _ := st.DomainByName(ctx, "elsewhere.example")
	if ses.created != 1 || ses.puts != 1 || ses.mailFrom != "send.elsewhere.example" || d.IdentityOrigin != store.IdentityCreated ||
		d.MailFrom == nil || *d.MailFrom != "send.elsewhere.example" || len(d.DKIMTokens) != 3 {
		t.Fatalf("created %d, puts %d, mail from %q, domain %+v", ses.created, ses.puts, ses.mailFrom, d)
	}
}

func TestMailFromLabelValidation(t *testing.T) {
	for _, l := range []string{"send", "bounce", "mail-from", "b1", "x", strings.Repeat("a", 63)} {
		if !domains.ValidMailFromLabel("acme.example", l) {
			t.Errorf("label %q refused", l)
		}
	}
	for _, l := range []string{"", "-send", "send-", "Send", "a.b", "_dmarc", "a b", "bounce@", "*", strings.Repeat("a", 64), "ş"} {
		if domains.ValidMailFromLabel("acme.example", l) {
			t.Errorf("label %q accepted", l)
		}
	}
	// The whole name stays within 253 characters.
	long := strings.Repeat(strings.Repeat("d", 60)+".", 4) + "example" // 251 characters
	if domains.ValidMailFromLabel(long, "ab") || !domains.ValidMailFromLabel(long[4:], "ab") {
		t.Error("the 253-character limit of the whole name is not applied")
	}
	if domains.MailFromFor("acme.example", "") != "" || domains.MailFromFor("acme.example", "bounce") != "bounce.acme.example" {
		t.Error("MailFromFor")
	}
}

func TestWantedRecordsFollowTheLabel(t *testing.T) {
	d := store.Domain{Domain: "acme.example", MailFromLabel: "bounce", DKIMTokens: []string{"a"}}
	recs := domains.WantedRecords(d, "")
	if len(recs) != 3 || recs[0].Type != "MX" || recs[0].Name != "bounce.acme.example" || recs[1].Name != "bounce.acme.example" {
		t.Fatalf("records = %+v", recs)
	}
	// Before the identity was read the expected records are the setting's; once read, the identity's own.
	if r := domains.ExpectedRecords(d, ""); r[0].Name != "bounce.acme.example" {
		t.Fatalf("expected before the read = %+v", r)
	}
	mf := "send.acme.example"
	d.MailFrom = &mf
	if r := domains.ExpectedRecords(d, ""); r[0].Name != "send.acme.example" {
		t.Fatalf("expected after the read = %+v", r)
	}
	// Off: no MX or SPF record, only DKIM.
	d.MailFromLabel, d.MailFrom = "", nil
	recs = domains.WantedRecords(d, "")
	if len(recs) != 1 || recs[0].Type != "CNAME" {
		t.Fatalf("off: records = %+v", recs)
	}
	if r := domains.ExpectedRecords(d, ""); len(r) != 1 {
		t.Fatalf("off: expected = %+v", r)
	}
}

func setLabel(t *testing.T, st *store.Store, domain, label string) {
	t.Helper()
	if _, err := st.Pool().Exec(context.Background(), `UPDATE domains SET mail_from_label = $2, next_check_at = now() WHERE domain = $1`,
		domain, label); err != nil {
		t.Fatal(err)
	}
}

// Cloudflare mode: provisioning applies the setting, a new label and turning it off alike, and the records follow.
func TestAutoDomainAppliesTheLabel(t *testing.T) {
	st, p, ses, dns := setup(t)
	ctx := context.Background()
	if _, err := st.RegisterSender(ctx, "platform", "a@acme.example"); err != nil {
		t.Fatal(err)
	}
	setLabel(t, st, "acme.example", "bounce")
	if err := p.RunDue(ctx); err != nil {
		t.Fatal(err)
	}
	if ses.mailFrom != "bounce.acme.example" || ses.behavior != types.BehaviorOnMxFailureUseDefaultValue {
		t.Fatalf("ses mail from %q, behavior %q", ses.mailFrom, ses.behavior)
	}
	if !dns.has("MX", "bounce.acme.example", "feedback-smtp.eu-central-1.amazonses.com") ||
		!dns.has("TXT", "bounce.acme.example", domains.SPFValue) || dns.has("MX", "send.acme.example", "feedback-smtp.eu-central-1.amazonses.com") {
		t.Fatalf("records = %+v", dns.records)
	}
	d, _ := st.DomainByName(ctx, "acme.example")
	if d.MailFrom == nil || *d.MailFrom != "bounce.acme.example" || d.MailFromLabel != "bounce" {
		t.Fatalf("domain = %+v", d)
	}
	// Turned off: SES is told to drop the custom MAIL FROM (no MailFromDomain); no new MX / SPF record is written.
	setLabel(t, st, "acme.example", "")
	n := len(dns.records)
	ses.verified = true
	if err := p.RunDue(ctx); err != nil {
		t.Fatal(err)
	}
	if ses.mailFrom != "" || ses.puts != 2 || len(dns.records) != n {
		t.Fatalf("off: ses mail from %q, puts %d, records %d → %d", ses.mailFrom, ses.puts, n, len(dns.records))
	}
	if d, _ = st.DomainByName(ctx, "acme.example"); d.MailFrom == nil || *d.MailFrom != "" || d.Status != store.DomainReady {
		t.Fatalf("off: domain = %+v", d)
	}
}

// Manual mode: the checks never apply a changed setting to an existing identity; only ApplyMailFrom (the admin's
// explicit change) does, and the records then follow the identity.
func TestManualLabelOnlyByExplicitChange(t *testing.T) {
	st, p, ses, _ := setup(t)
	ctx := context.Background()
	p.DNS = nil
	p.Resolver = newResolver()
	ses.exists, ses.mailFrom = true, "send.elsewhere.example"
	if _, err := st.RegisterSender(ctx, "platform", "a@elsewhere.example"); err != nil {
		t.Fatal(err)
	}
	if err := p.RunDue(ctx); err != nil {
		t.Fatal(err)
	}
	setLabel(t, st, "elsewhere.example", "bounce")
	if err := p.RunDue(ctx); err != nil {
		t.Fatal(err)
	}
	if ses.puts != 0 || ses.mailFrom != "send.elsewhere.example" {
		t.Fatalf("the check changed an existing identity: puts %d, mail from %q", ses.puts, ses.mailFrom)
	}
	d, _ := st.DomainByName(ctx, "elsewhere.example")
	if r := domains.ExpectedRecords(d, ""); r[0].Name != "send.elsewhere.example" {
		t.Fatalf("records do not follow the identity: %+v", r)
	}
	mf, applied, err := p.ApplyMailFrom(ctx, d)
	if err != nil || !applied || mf != "bounce.elsewhere.example" || ses.puts != 1 || ses.mailFrom != "bounce.elsewhere.example" ||
		ses.behavior != types.BehaviorOnMxFailureUseDefaultValue {
		t.Fatalf("apply = %q %v %v; puts %d, mail from %q", mf, applied, err, ses.puts, ses.mailFrom)
	}
	got, err := p.CheckNow(ctx, d.Domain)
	if err != nil || got.MailFrom == nil || *got.MailFrom != "bounce.elsewhere.example" {
		t.Fatalf("after apply = %+v, %v", got, err)
	}
	if r := domains.ExpectedRecords(got, ""); r[0].Name != "bounce.elsewhere.example" {
		t.Fatalf("records after apply: %+v", r)
	}
	// Turned off explicitly.
	got.MailFromLabel = ""
	if mf, applied, err := p.ApplyMailFrom(ctx, got); err != nil || !applied || mf != "" || ses.mailFrom != "" || ses.puts != 2 {
		t.Fatalf("apply off = %q %v %v; mail from %q", mf, applied, err, ses.mailFrom)
	}
	// No identity yet: nothing to change; the identity is created with the setting.
	ses.exists = false
	if _, applied, err := p.ApplyMailFrom(ctx, store.Domain{Domain: "new.example", MailFromLabel: "mf"}); err != nil || applied {
		t.Fatalf("apply without an identity = %v, %v", applied, err)
	}
}

// A manual domain without an identity gets one with the MAIL FROM of its setting; with the setting off, none.
func TestManualNewIdentityUsesTheLabel(t *testing.T) {
	st, p, ses, _ := setup(t)
	ctx := context.Background()
	p.DNS = nil
	p.Resolver = newResolver()
	if _, err := st.RegisterSender(ctx, "platform", "a@elsewhere.example"); err != nil {
		t.Fatal(err)
	}
	setLabel(t, st, "elsewhere.example", "rp")
	if err := p.RunDue(ctx); err != nil {
		t.Fatal(err)
	}
	if ses.created != 1 || ses.mailFrom != "rp.elsewhere.example" {
		t.Fatalf("created %d, mail from %q", ses.created, ses.mailFrom)
	}
	if err := st.AllowZone(ctx, "platform", "third.example"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RegisterSender(ctx, "platform", "a@third.example"); err != nil {
		t.Fatal(err)
	}
	setLabel(t, st, "third.example", "")
	ses.exists, ses.mailFrom = false, ""
	puts := ses.puts
	if _, err := p.CheckNow(ctx, "third.example"); err != nil {
		t.Fatal(err)
	}
	d, _ := st.DomainByName(ctx, "third.example")
	if ses.puts != puts || d.MailFrom == nil || *d.MailFrom != "" {
		t.Fatalf("off: puts %d → %d, domain %+v", puts, ses.puts, d)
	}
	for _, r := range domains.ExpectedRecords(d, "") {
		if r.Type != "CNAME" {
			t.Fatalf("off: records = %+v", r)
		}
	}
}

// due makes every domain due and runs one round of checks.
func due(t *testing.T, st *store.Store, p *domains.Provisioner) {
	t.Helper()
	ctx := context.Background()
	if _, err := st.Pool().Exec(ctx, `UPDATE domains SET next_check_at = now()`); err != nil {
		t.Fatal(err)
	}
	if err := p.RunDue(ctx); err != nil {
		t.Fatal(err)
	}
}

func mustDomain(t *testing.T, st *store.Store, name string) store.Domain {
	t.Helper()
	d, err := st.DomainByName(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// A custom MAIL FROM with BehaviorOnMxFailure REJECT_MESSAGE makes SES refuse to send until it succeeds, so the domain
// is not ready meanwhile. Manual (an existing identity OpenOutbox only reads) and check-only domains are only reported;
// an auto domain's identity is set again with USE_DEFAULT_VALUE and becomes ready.
func TestMailFromRejectMessage(t *testing.T) {
	ctx := context.Background()

	// Manual, existing identity: reported, never changed.
	st, p, ses, _ := setup(t)
	p.DNS = nil
	res := newResolver()
	p.Resolver = res
	ses.exists, ses.verified, ses.mailFrom = true, true, "bounce.elsewhere.example"
	ses.mfStatus, ses.mxBehavior = types.MailFromDomainStatusPending, types.BehaviorOnMxFailureRejectMessage
	if _, err := st.RegisterSender(ctx, "platform", "a@elsewhere.example"); err != nil {
		t.Fatal(err)
	}
	due(t, st, p)
	res.publish(domains.ExpectedRecords(mustDomain(t, st, "elsewhere.example"), ""))
	due(t, st, p)
	if d := mustDomain(t, st, "elsewhere.example"); d.Status == store.DomainReady || d.Detail != "mail_from_rejects" || ses.puts != 0 {
		t.Fatalf("manual REJECT_MESSAGE: %+v, puts %d", d, ses.puts)
	}
	ses.mfStatus = types.MailFromDomainStatusSuccess // the MX record arrived: SES no longer refuses
	due(t, st, p)
	if d := mustDomain(t, st, "elsewhere.example"); d.Status != store.DomainReady {
		t.Fatalf("manual after success: %+v", d)
	}

	// Auto: the MAIL FROM is already the wanted one, but REJECT_MESSAGE; it is put again with USE_DEFAULT_VALUE.
	st, p, ses, _ = setup(t)
	ses.exists, ses.verified, ses.mailFrom = true, true, "send.acme.example"
	ses.mfStatus, ses.mxBehavior = types.MailFromDomainStatusPending, types.BehaviorOnMxFailureRejectMessage
	if _, err := st.RegisterSender(ctx, "platform", "a@acme.example"); err != nil {
		t.Fatal(err)
	}
	due(t, st, p)
	if d := mustDomain(t, st, "acme.example"); ses.puts != 1 || ses.behavior != types.BehaviorOnMxFailureUseDefaultValue ||
		d.Status != store.DomainReady {
		t.Fatalf("auto REJECT_MESSAGE: puts %d behavior %q, %+v", ses.puts, ses.behavior, d)
	}
}

// Domains that were ready before the upgrade are kept: the leader only checks them. Setups that are valid in SES but
// that OpenOutbox would not have made stay ready, and nothing is created or changed for them.
func TestCheckOnlyDomainsAreKept(t *testing.T) {
	ctx := context.Background()
	type tc struct {
		name  string
		setup func(*fakeSES)
		want  string // status after a check
		dtl   string
	}
	for _, c := range []tc{
		{"byodkim", func(f *fakeSES) {
			f.exists, f.verified, f.origin, f.tokens = true, true, types.DkimSigningAttributesOriginExternal, []string{"sel2024"}
		}, store.DomainReady, ""},
		{"legacy identity without dkim", func(f *fakeSES) {
			f.exists, f.verified, f.signingOff, f.dkimStatus, f.tokens = true, true, true, types.DkimStatusNotStarted, []string{}
		}, store.DomainReady, ""},
		{"deterministic easy dkim", func(f *fakeSES) {
			f.exists, f.verified, f.origin, f.zone = true, true, types.DkimSigningAttributesOriginAwsSesUsEast1, "dkim.us-east-1.amazonses.com"
		}, store.DomainReady, ""},
		{"dkim temporarily failing", func(f *fakeSES) {
			f.exists, f.verified, f.dkimStatus = true, true, types.DkimStatusTemporaryFailure
		}, store.DomainReady, ""},
		{"dkim failed", func(f *fakeSES) {
			f.exists, f.verified, f.dkimStatus = true, true, types.DkimStatusFailed
		}, store.DomainBroken, "dkim_pending"},
		{"no identity", func(f *fakeSES) {}, store.DomainBroken, "identity_missing"},
		{"mail from rejects", func(f *fakeSES) {
			f.exists, f.verified, f.mailFrom = true, true, "bounce.elsewhere.example"
			f.mfStatus, f.mxBehavior = types.MailFromDomainStatusFailed, types.BehaviorOnMxFailureRejectMessage
		}, store.DomainBroken, "mail_from_rejects"},
	} {
		t.Run(c.name, func(t *testing.T) {
			st, p, ses, _ := setup(t)
			p.DNS = nil                // no Cloudflare token, as on an install that set its domains up by hand
			p.Resolver = newResolver() // public DNS has none of the records OpenOutbox would ask for
			c.setup(ses)
			if _, err := st.RegisterSender(ctx, "platform", "a@elsewhere.example"); err != nil {
				t.Fatal(err)
			}
			if err := st.SetDomainStatus(ctx, "elsewhere.example", store.DomainReady, "set by admin"); err != nil {
				t.Fatal(err)
			}
			due(t, st, p)
			due(t, st, p)
			d := mustDomain(t, st, "elsewhere.example")
			if !d.CheckOnly || d.Status != c.want || d.Detail != c.dtl {
				t.Fatalf("got %s %q (check only %v), want %s %q", d.Status, d.Detail, d.CheckOnly, c.want, c.dtl)
			}
			if ses.created != 0 || ses.puts != 0 {
				t.Fatalf("a check-only domain's identity was changed: created %d, puts %d", ses.created, ses.puts)
			}
		})
	}
}

// The DKIM CNAMEs point into the identity's SigningHostedZone; an identity with its own key (BYODKIM) gets none.
func TestDKIMRecordsFollowTheIdentity(t *testing.T) {
	ctx := context.Background()
	st, p, ses, _ := setup(t)
	p.DNS = nil
	res := newResolver()
	p.Resolver = res
	ses.exists, ses.verified, ses.mailFrom = true, true, "send.elsewhere.example"
	ses.origin, ses.zone = types.DkimSigningAttributesOriginAwsSesUsEast1, "dkim.us-east-1.amazonses.com"
	if _, err := st.RegisterSender(ctx, "platform", "a@elsewhere.example"); err != nil {
		t.Fatal(err)
	}
	due(t, st, p)
	d := mustDomain(t, st, "elsewhere.example")
	var cnames []string
	for _, r := range domains.ExpectedRecords(d, "") {
		if r.Type == "CNAME" {
			cnames = append(cnames, r.Name+" "+r.Value)
		}
	}
	if d.DKIMZone != "dkim.us-east-1.amazonses.com" || len(cnames) != 3 ||
		cnames[0] != "tok1._domainkey.elsewhere.example tok1.dkim.us-east-1.amazonses.com" {
		t.Fatalf("zone %q, cnames %v", d.DKIMZone, cnames)
	}
	res.publish(domains.ExpectedRecords(d, ""))
	due(t, st, p)
	if d := mustDomain(t, st, "elsewhere.example"); d.Status != store.DomainReady {
		t.Fatalf("with the records in the signing zone: %+v", d)
	}

	byo := store.Domain{Domain: "byo.example", DKIMTokens: []string{"sel"}, DKIMOrigin: domains.DKIMExternal, MailFrom: new(string)}
	if recs := domains.ExpectedRecords(byo, ""); len(recs) != 0 {
		t.Fatalf("BYODKIM records: %+v", recs)
	}
}

// A subdomain under a verified parent identity sends with it: no identity of its own is created, no record is asked
// for, and it is ready while the parent is.
func TestSubdomainUnderVerifiedParent(t *testing.T) {
	ctx := context.Background()
	st, p, ses, _ := setup(t)
	p.DNS = nil
	p.Resolver = newResolver()
	ses.others = map[string]*sesv2.GetEmailIdentityOutput{"elsewhere.example": {
		VerifiedForSendingStatus: true,
		DkimAttributes: &types.DkimAttributes{Status: types.DkimStatusSuccess, SigningEnabled: true,
			Tokens: []string{"p1", "p2", "p3"}, SigningAttributesOrigin: types.DkimSigningAttributesOriginAwsSes},
	}}
	if err := st.AllowZone(ctx, "platform", "mail.elsewhere.example"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RegisterSender(ctx, "platform", "a@mail.elsewhere.example"); err != nil {
		t.Fatal(err)
	}
	due(t, st, p)
	d := mustDomain(t, st, "mail.elsewhere.example")
	if ses.created != 0 || ses.puts != 0 || d.IdentityOrigin != store.IdentityParent || d.Status != store.DomainReady ||
		len(domains.ExpectedRecords(d, "")) != 0 {
		t.Fatalf("created %d, puts %d, domain %+v", ses.created, ses.puts, d)
	}
	// Without a verified parent, a new domain still gets its own identity.
	ses.others = nil
	due(t, st, p)
	if ses.created != 1 {
		t.Fatalf("created %d", ses.created)
	}
}
