// Package domains sets up and keeps checking a sender domain: the SES identity with Easy DKIM and a custom
// MAIL FROM, and the DNS records on Cloudflare. The user only enters an address; nothing here needs a person.
//
//  1. the domain must be a zone (or under a zone) of the configured Cloudflare account, else "external"
//  2. SES identity: created when missing (Easy DKIM RSA-2048), MAIL FROM send.<domain>
//  3. DNS: three DKIM CNAMEs, send.<domain> MX and SPF TXT; _dmarc TXT only at the zone apex and only when none exists
//     (a subdomain inherits the apex policy and never gets a weaker one). An existing record with
//     other content is never overwritten: the domain is marked broken (dns_conflict) for a person to look at.
//  4. status from SES: ready when verified, DKIM and MAIL FROM succeeded; a ready domain that stops passing is broken
package domains

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sesv2"
	"github.com/aws/aws-sdk-go-v2/service/sesv2/types"

	"github.com/kodbrew/openoutbox/internal/cloudflare"
	"github.com/kodbrew/openoutbox/internal/obs"
	"github.com/kodbrew/openoutbox/internal/store"
)

// SES is the part of the SES v2 client the provisioner uses.
type SES interface {
	GetEmailIdentity(ctx context.Context, in *sesv2.GetEmailIdentityInput, opts ...func(*sesv2.Options)) (*sesv2.GetEmailIdentityOutput, error)
	CreateEmailIdentity(ctx context.Context, in *sesv2.CreateEmailIdentityInput, opts ...func(*sesv2.Options)) (*sesv2.CreateEmailIdentityOutput, error)
	PutEmailIdentityMailFromAttributes(ctx context.Context, in *sesv2.PutEmailIdentityMailFromAttributesInput, opts ...func(*sesv2.Options)) (*sesv2.PutEmailIdentityMailFromAttributesOutput, error)
}

// DNS is the part of the Cloudflare client the provisioner uses.
type DNS interface {
	ZoneID(ctx context.Context, name string) (string, string, error)
	Find(ctx context.Context, zoneID, typ, name string) ([]cloudflare.Record, error)
	Create(ctx context.Context, zoneID string, r cloudflare.Record) (string, error)
}

// Check intervals.
const (
	CheckSoon     = time.Minute      // pending / verifying
	CheckReady    = 6 * time.Hour    // ready / broken
	CheckExternal = time.Hour        // not ours (yet)
	CheckError    = 10 * time.Minute // a call failed
)

type Provisioner struct {
	SES    SES
	DNS    DNS
	Store  *store.Store
	Log    *slog.Logger
	Region string // eu-central-1
}

// Store is the subset used (for tests that stub it).
var _ = (*store.Store)(nil)

func notFound(err error) bool {
	var nf *types.NotFoundException
	return errors.As(err, &nf)
}

// RunDue checks every due domain once.
func (p *Provisioner) RunDue(ctx context.Context) error {
	due, err := p.Store.DueDomains(ctx, 20)
	if err != nil {
		return err
	}
	for _, d := range due {
		next, cerr := p.Check(ctx, &d)
		if cerr != nil {
			p.Log.WarnContext(ctx, "domain check failed", obs.Err(cerr), slog.String("domain", d.Domain), slog.String("event", "domain.check_error"))
			next = CheckError
		}
		if err := p.Store.SaveDomainCheck(ctx, d, next); err != nil {
			return err
		}
	}
	return nil
}

// Check sets up what is missing and updates d's status and detail. It returns when to check again.
func (p *Provisioner) Check(ctx context.Context, d *store.Domain) (time.Duration, error) {
	before := d.Status
	zoneID, zone, err := p.DNS.ZoneID(ctx, d.Domain)
	if err != nil {
		if strings.Contains(err.Error(), "no zone") {
			p.setStatus(ctx, d, before, store.DomainExternal, "not_in_cloudflare")
			return CheckExternal, nil
		}
		return 0, err
	}

	ident, err := p.SES.GetEmailIdentity(ctx, &sesv2.GetEmailIdentityInput{EmailIdentity: aws.String(d.Domain)})
	if notFound(err) {
		out, cerr := p.SES.CreateEmailIdentity(ctx, &sesv2.CreateEmailIdentityInput{
			EmailIdentity:         aws.String(d.Domain),
			DkimSigningAttributes: &types.DkimSigningAttributes{NextSigningKeyLength: types.DkimSigningKeyLengthRsa2048Bit},
		})
		if cerr != nil {
			return 0, fmt.Errorf("create identity: %w", cerr)
		}
		p.Log.InfoContext(ctx, "ses identity created", slog.String("domain", d.Domain), slog.String("event", "domain.identity_created"))
		if out.DkimAttributes != nil {
			d.DKIMTokens = out.DkimAttributes.Tokens
		}
		ident, err = p.SES.GetEmailIdentity(ctx, &sesv2.GetEmailIdentityInput{EmailIdentity: aws.String(d.Domain)})
	}
	if err != nil {
		return 0, fmt.Errorf("get identity: %w", err)
	}
	if ident.DkimAttributes != nil && len(ident.DkimAttributes.Tokens) > 0 {
		d.DKIMTokens = ident.DkimAttributes.Tokens
	}
	mailFrom := "send." + d.Domain
	if ident.MailFromAttributes == nil || aws.ToString(ident.MailFromAttributes.MailFromDomain) != mailFrom {
		if _, err := p.SES.PutEmailIdentityMailFromAttributes(ctx, &sesv2.PutEmailIdentityMailFromAttributesInput{
			EmailIdentity: aws.String(d.Domain), MailFromDomain: aws.String(mailFrom),
			BehaviorOnMxFailure: types.BehaviorOnMxFailureUseDefaultValue,
		}); err != nil {
			return 0, fmt.Errorf("mail from: %w", err)
		}
	}

	// DNS records.
	conflict, err := p.ensureDNS(ctx, zoneID, zone, d)
	if err != nil {
		return 0, err
	}
	if conflict != "" {
		p.setStatus(ctx, d, before, store.DomainBroken, "dns_conflict:"+conflict)
		return CheckReady, nil
	}

	// Status from SES.
	verified := ident.VerifiedForSendingStatus
	dkimOK := ident.DkimAttributes != nil && ident.DkimAttributes.Status == types.DkimStatusSuccess
	mfOK := ident.MailFromAttributes != nil && ident.MailFromAttributes.MailFromDomainStatus == types.MailFromDomainStatusSuccess
	switch {
	case verified && dkimOK && mfOK:
		p.setStatus(ctx, d, before, store.DomainReady, "")
		return CheckReady, nil
	case before == store.DomainReady || before == store.DomainBroken:
		p.setStatus(ctx, d, before, store.DomainBroken, reason(dkimOK, mfOK, verified))
		return CheckSoon, nil
	default:
		p.setStatus(ctx, d, before, store.DomainVerifying, reason(dkimOK, mfOK, verified))
		return CheckSoon, nil
	}
}

func reason(dkimOK, mfOK, verified bool) string {
	switch {
	case !dkimOK:
		return "dkim_pending"
	case !mfOK:
		return "mail_from_pending"
	case !verified:
		return "verification_pending"
	}
	return ""
}

func (p *Provisioner) setStatus(ctx context.Context, d *store.Domain, before, status, detail string) {
	d.Status, d.Detail = status, detail
	if status == before {
		return
	}
	attrs := []any{slog.String("event", "domain."+status), slog.String("domain", d.Domain), slog.String("from", before), slog.String("detail", detail)}
	switch status {
	case store.DomainBroken:
		p.Log.ErrorContext(ctx, "sender domain broken: sending from it stops", attrs...)
	case store.DomainReady:
		p.Log.InfoContext(ctx, "sender domain ready", attrs...)
	default:
		p.Log.InfoContext(ctx, "sender domain status", attrs...)
	}
}

// ensureDNS creates the missing records. It returns the name of a record that exists with other content (a conflict
// the service does not resolve by itself), or "".
func (p *Provisioner) ensureDNS(ctx context.Context, zoneID, zone string, d *store.Domain) (string, error) {
	region := p.Region
	if region == "" {
		region = "eu-central-1"
	}
	ten := 10
	want := []cloudflare.Record{
		{Type: "MX", Name: "send." + d.Domain, Content: "feedback-smtp." + region + ".amazonses.com", Priority: &ten},
		{Type: "TXT", Name: "send." + d.Domain, Content: "v=spf1 include:amazonses.com ~all"},
	}
	for _, t := range d.DKIMTokens {
		want = append(want, cloudflare.Record{Type: "CNAME", Name: t + "._domainkey." + d.Domain, Content: t + ".dkim.amazonses.com"})
	}
	for _, r := range want {
		have, err := p.DNS.Find(ctx, zoneID, r.Type, r.Name)
		if err != nil {
			return "", err
		}
		switch {
		case len(have) == 0:
			if _, err := p.DNS.Create(ctx, zoneID, r); err != nil {
				return "", err
			}
			p.Log.InfoContext(ctx, "dns record written", slog.String("event", "dns.record_written"), slog.String("type", r.Type), slog.String("name", r.Name))
		case !contains(have, r):
			if r.Type == "TXT" && anySPF(have) && !hasOurSPF(have) {
				return r.Name, nil
			}
			if r.Type != "TXT" {
				return r.Name, nil
			}
			if _, err := p.DNS.Create(ctx, zoneID, r); err != nil { // another TXT (not SPF) next to ours is fine
				return "", err
			}
		}
	}
	// DMARC: only at the zone apex and only when it has none (an existing policy is the operator's). Never for a
	// subdomain: a _dmarc record there would replace the policy it inherits from the apex (e.g. quarantine → none).
	if d.Domain != zone {
		return "", nil
	}
	dmarc, err := p.DNS.Find(ctx, zoneID, "TXT", "_dmarc."+d.Domain)
	if err != nil {
		return "", err
	}
	if len(dmarc) == 0 {
		if _, err := p.DNS.Create(ctx, zoneID, cloudflare.Record{Type: "TXT", Name: "_dmarc." + d.Domain, Content: "v=DMARC1; p=none;"}); err != nil {
			return "", err
		}
		p.Log.InfoContext(ctx, "dns record written", slog.String("event", "dns.record_written"), slog.String("type", "TXT"), slog.String("name", "_dmarc."+d.Domain))
	}
	return "", nil
}

func norm(s string) string { return strings.ToLower(strings.TrimSuffix(strings.Trim(s, `"`), ".")) }

func contains(have []cloudflare.Record, want cloudflare.Record) bool {
	for _, h := range have {
		if norm(h.Content) == norm(want.Content) {
			return true
		}
	}
	return false
}

func anySPF(have []cloudflare.Record) bool {
	for _, h := range have {
		if strings.HasPrefix(norm(h.Content), "v=spf1") {
			return true
		}
	}
	return false
}

func hasOurSPF(have []cloudflare.Record) bool {
	for _, h := range have {
		if strings.Contains(norm(h.Content), "include:amazonses.com") {
			return true
		}
	}
	return false
}
