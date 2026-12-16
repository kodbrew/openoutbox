// Package domains sets up and keeps checking a sender domain: the SES identity with Easy DKIM and a custom
// MAIL FROM, and its DNS records. Each domain has a DNS mode, decided at its first check:
//
//   - auto: the domain is a zone (or under a zone) of the configured Cloudflare account, and the leader writes the
//     records there: three DKIM CNAMEs, the MAIL FROM domain's MX and SPF TXT (send.<domain> unless the domain's MAIL
//     FROM setting says otherwise; none when it is off); _dmarc TXT only at the zone apex and only when none
//     exists (a subdomain inherits the apex policy and never gets a weaker one). An existing DKIM record with other
//     content is never overwritten: the domain is marked broken (dns_conflict) for a person to look at. When the MAIL
//     FROM name already has records OpenOutbox does not own (another MX, another SPF record), nothing is written there
//     and Domain.MailFromConflict says why; SES then sends with its own MAIL FROM.
//   - manual: any other domain (or every domain without a Cloudflare token). The leader creates the SES identity only
//     when it is missing; an identity that already exists is only read, never changed, and the records follow its own
//     settings (its MAIL FROM domain and DKIM tokens). The only exception is an admin changing the domain's MAIL FROM
//     setting (ApplyMailFrom). The operator publishes the records (LookupDomain lists them), and the domain stays
//     pending until public DNS has the DKIM records.
//
// In both modes the status comes from SES: ready when verified and DKIM succeeded (and, manual, the DKIM records
// resolve); a ready domain that stops passing is broken. The custom MAIL FROM never holds a domain back: until SES has
// verified it (and while it is pending, failed or temporarily failing) SES sends with its own MAIL FROM domain
// (BehaviorOnMxFailure USE_DEFAULT_VALUE), so its state (Domain.MailFromStatus) is only shown.
package domains

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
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
	CheckExternal = time.Hour        // an auto domain whose zone left the Cloudflare account
	CheckError    = 10 * time.Minute // a call failed
)

type Provisioner struct {
	SES      SES
	DNS      DNS      // nil without a Cloudflare token: every domain is manual
	Resolver Resolver // public DNS for manual domains (net.DefaultResolver when nil)
	Store    *store.Store
	Log      *slog.Logger
	Region   string // eu-central-1
}

func (p *Provisioner) resolver() Resolver {
	if p.Resolver != nil {
		return p.Resolver
	}
	return net.DefaultResolver
}

func sesNotFound(err error) bool {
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

// CheckNow runs one check of domain at once and saves it (the admin "check now"); it returns the saved domain.
func (p *Provisioner) CheckNow(ctx context.Context, domain string) (store.Domain, error) {
	d, err := p.Store.DomainByName(ctx, domain)
	if err != nil {
		return d, err
	}
	next, err := p.Check(ctx, &d)
	if err != nil {
		return d, err
	}
	if err := p.Store.SaveDomainCheck(ctx, d, next); err != nil {
		return d, err
	}
	return p.Store.DomainByName(ctx, domain)
}

func noZone(err error) bool { return err != nil && strings.Contains(err.Error(), "no zone") }

// Check sets up what is missing and updates d's status, detail and (on its first check) DNS mode. It returns when to
// check again.
func (p *Provisioner) Check(ctx context.Context, d *store.Domain) (time.Duration, error) {
	before := d.Status
	var zoneID, zone string
	if d.DNSMode != store.DNSManual && p.DNS != nil {
		var err error
		zoneID, zone, err = p.DNS.ZoneID(ctx, d.Domain)
		switch {
		case noZone(err) && d.DNSMode == "":
			d.DNSMode = store.DNSManual
		case noZone(err):
			p.setStatus(ctx, d, before, pendingOr(before), "not_in_cloudflare")
			return CheckExternal, nil
		case err != nil:
			return 0, err
		case d.DNSMode == "":
			d.DNSMode = store.DNSAuto
		}
	} else if d.DNSMode == "" {
		d.DNSMode = store.DNSManual
	}
	// zoneID == "": a manual domain, or an auto one after the Cloudflare token was removed; both are checked in DNS.

	ident, err := p.ensureIdentity(ctx, d, zoneID == "")
	if err != nil {
		return 0, err
	}
	dnsDetail := ""
	if zoneID != "" {
		conflict, err := p.ensureDNS(ctx, zoneID, zone, d)
		if err != nil {
			return 0, err
		}
		if conflict != "" {
			p.setStatus(ctx, d, before, store.DomainBroken, "dns_conflict:"+conflict)
			return CheckReady, nil
		}
	} else {
		recs, err := LookupDomain(ctx, p.resolver(), *d, p.Region)
		if err != nil {
			return 0, fmt.Errorf("dns lookup: %w", err)
		}
		dnsDetail = firstFailing(recs)
		d.MailFromConflict = mailFromConflict(recs)
	}

	// Status from SES (and, manual, from public DNS).
	verified := ident.VerifiedForSendingStatus
	dkimOK := ident.DkimAttributes != nil && ident.DkimAttributes.Status == types.DkimStatusSuccess
	waiting := store.DomainVerifying
	if zoneID == "" {
		waiting = store.DomainPending // manual: the operator still has records to publish
	}
	switch {
	case verified && dkimOK && dnsDetail == "":
		p.setStatus(ctx, d, before, store.DomainReady, "")
		return CheckReady, nil
	case before == store.DomainReady || before == store.DomainBroken:
		p.setStatus(ctx, d, before, store.DomainBroken, firstNonEmpty(dnsDetail, reason(dkimOK, verified)))
		return CheckSoon, nil
	default:
		p.setStatus(ctx, d, before, waiting, firstNonEmpty(dnsDetail, reason(dkimOK, verified)))
		return CheckSoon, nil
	}
}

func pendingOr(before string) string {
	if before == store.DomainReady || before == store.DomainBroken {
		return store.DomainBroken
	}
	return store.DomainPending
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// ensureIdentity creates the SES identity (Easy DKIM RSA-2048, the MAIL FROM of the domain's setting) when it is
// missing; it fills d's DKIM tokens, MAIL FROM and identity origin and returns the identity as SES reports it.
//
// manual (no Cloudflare zone): an identity that already existed at the domain's first check is only read, never
// changed, so a hand-managed setup stays as it is. An identity OpenOutbox created gets its MAIL FROM only when it has
// none (a creation interrupted before that step). auto: the MAIL FROM follows the setting (set, or turned off), the
// records written on Cloudflare.
func (p *Provisioner) ensureIdentity(ctx context.Context, d *store.Domain, manual bool) (*sesv2.GetEmailIdentityOutput, error) {
	ident, err := p.SES.GetEmailIdentity(ctx, &sesv2.GetEmailIdentityInput{EmailIdentity: aws.String(d.Domain)})
	switch {
	case sesNotFound(err):
		out, cerr := p.SES.CreateEmailIdentity(ctx, &sesv2.CreateEmailIdentityInput{
			EmailIdentity:         aws.String(d.Domain),
			DkimSigningAttributes: &types.DkimSigningAttributes{NextSigningKeyLength: types.DkimSigningKeyLengthRsa2048Bit},
		})
		if cerr != nil {
			return nil, fmt.Errorf("create identity: %w", cerr)
		}
		d.IdentityOrigin = store.IdentityCreated
		p.Log.InfoContext(ctx, "ses identity created", slog.String("domain", d.Domain), slog.String("event", "domain.identity_created"))
		if out.DkimAttributes != nil {
			d.DKIMTokens = out.DkimAttributes.Tokens
		}
		ident, err = p.SES.GetEmailIdentity(ctx, &sesv2.GetEmailIdentityInput{EmailIdentity: aws.String(d.Domain)})
	case err == nil && d.IdentityOrigin == "":
		d.IdentityOrigin = store.IdentityExisting
		if manual {
			p.Log.InfoContext(ctx, "ses identity exists: it is read, not changed", slog.String("domain", d.Domain),
				slog.String("event", "domain.identity_existing"))
		}
	}
	if err != nil {
		return nil, fmt.Errorf("get identity: %w", err)
	}
	if ident.DkimAttributes != nil && len(ident.DkimAttributes.Tokens) > 0 {
		d.DKIMTokens = ident.DkimAttributes.Tokens
	}
	current := ""
	if ident.MailFromAttributes != nil {
		current = aws.ToString(ident.MailFromAttributes.MailFromDomain)
	}
	want := WantedMailFrom(*d)
	set := current != want
	if manual {
		set = d.IdentityOrigin == store.IdentityCreated && current == "" && want != ""
	}
	d.MailFromStatus = ""
	if ident.MailFromAttributes != nil && current != "" {
		d.MailFromStatus = mailFromState(ident.MailFromAttributes.MailFromDomainStatus)
	}
	if set {
		if err := p.putMailFrom(ctx, d.Domain, want); err != nil {
			return nil, err
		}
		current = want
		d.MailFromStatus = ""
		if want != "" {
			d.MailFromStatus = store.MailFromPending // SES checks the new one
		}
	}
	d.MailFrom = &current
	return ident, nil
}

// mailFromState is SES's MAIL FROM status as a store.MailFrom* state ("" when unknown).
func mailFromState(st types.MailFromDomainStatus) string {
	switch st {
	case types.MailFromDomainStatusPending:
		return store.MailFromPending
	case types.MailFromDomainStatusSuccess:
		return store.MailFromSuccess
	case types.MailFromDomainStatusFailed:
		return store.MailFromFailed
	case types.MailFromDomainStatusTemporaryFailure:
		return store.MailFromTemporaryFailure
	}
	return ""
}

// putMailFrom sets the identity's custom MAIL FROM domain, falling back to SES's own domain while its MX record is
// missing (USE_DEFAULT_VALUE), or turns the custom MAIL FROM off when mailFrom is "" (no MailFromDomain).
func (p *Provisioner) putMailFrom(ctx context.Context, domain, mailFrom string) error {
	in := &sesv2.PutEmailIdentityMailFromAttributesInput{EmailIdentity: aws.String(domain)}
	if mailFrom != "" {
		in.MailFromDomain = aws.String(mailFrom)
		in.BehaviorOnMxFailure = types.BehaviorOnMxFailureUseDefaultValue
	}
	if _, err := p.SES.PutEmailIdentityMailFromAttributes(ctx, in); err != nil {
		return fmt.Errorf("mail from: %w", err)
	}
	p.Log.InfoContext(ctx, "ses mail from set", slog.String("event", "domain.mail_from_set"), slog.String("domain", domain),
		slog.String("mail_from", mailFrom))
	return nil
}

// ApplyMailFrom gives d's SES identity the MAIL FROM of d's setting (d.MailFromLabel) at once: an admin changed the
// setting. It is the only way a manual domain's existing identity is changed. It returns the identity's MAIL FROM
// domain now, and false when there is no identity yet (the identity is created with the setting at the next check).
func (p *Provisioner) ApplyMailFrom(ctx context.Context, d store.Domain) (string, bool, error) {
	_, err := p.SES.GetEmailIdentity(ctx, &sesv2.GetEmailIdentityInput{EmailIdentity: aws.String(d.Domain)})
	if sesNotFound(err) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("get identity: %w", err)
	}
	want := WantedMailFrom(d)
	if err := p.putMailFrom(ctx, d.Domain, want); err != nil {
		return "", false, err
	}
	return want, true, nil
}

// RetryMailFrom starts the SES setup of d's custom MAIL FROM again after it failed (SES stops checking after 72 hours):
// it sets the identity's own MAIL FROM domain once more. It returns that domain.
func (p *Provisioner) RetryMailFrom(ctx context.Context, d store.Domain) (string, error) {
	ident, err := p.SES.GetEmailIdentity(ctx, &sesv2.GetEmailIdentityInput{EmailIdentity: aws.String(d.Domain)})
	if err != nil {
		return "", fmt.Errorf("get identity: %w", err)
	}
	mf := ""
	if ident.MailFromAttributes != nil {
		mf = aws.ToString(ident.MailFromAttributes.MailFromDomain)
	}
	if mf == "" {
		return "", errors.New("the identity has no custom MAIL FROM")
	}
	if err := p.putMailFrom(ctx, d.Domain, mf); err != nil {
		return "", err
	}
	return mf, nil
}

func reason(dkimOK, verified bool) string {
	switch {
	case !dkimOK:
		return "dkim_pending"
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

// ensureDNS creates the missing records. It returns the name of a DKIM record that exists with other content (a
// conflict the service does not resolve by itself), or "". At the MAIL FROM name it writes nothing while records it
// does not own are there (d.MailFromConflict lists them): our MX next to another one would break both the other
// party's mail and SES's MAIL FROM, and a second SPF record breaks SPF.
func (p *Provisioner) ensureDNS(ctx context.Context, zoneID, zone string, d *store.Domain) (string, error) {
	mailFrom := WantedMailFrom(*d)
	d.MailFromConflict = ""
	if mailFrom != "" {
		inUse, err := p.cloudflareInUse(ctx, zoneID, mailFrom)
		if err != nil {
			return "", err
		}
		if inUse != "" {
			d.MailFromConflict = inUse
			p.Log.WarnContext(ctx, "mail from name in use: no record written there", slog.String("event", "dns.mail_from_in_use"),
				slog.String("domain", d.Domain), slog.String("name", mailFrom))
		}
	}
	for _, rec := range WantedRecords(*d, p.Region) {
		r := rec.cloudflare()
		if r.Name == mailFrom && d.MailFromConflict != "" {
			continue
		}
		have, err := p.DNS.Find(ctx, zoneID, r.Type, r.Name)
		if err != nil {
			return "", err
		}
		switch {
		case r.Type == "TXT" && r.Name == mailFrom && anySPF(have):
			// One SPF record that includes amazonses.com (cloudflareInUse let it through): nothing to add.
		case len(have) == 0:
			if _, err := p.DNS.Create(ctx, zoneID, r); err != nil {
				return "", err
			}
			p.Log.InfoContext(ctx, "dns record written", slog.String("event", "dns.record_written"), slog.String("type", r.Type), slog.String("name", r.Name))
		case !contains(have, r):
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
		if _, err := p.DNS.Create(ctx, zoneID, DMARCRecord(d.Domain).cloudflare()); err != nil {
			return "", err
		}
		p.Log.InfoContext(ctx, "dns record written", slog.String("event", "dns.record_written"), slog.String("type", "TXT"), slog.String("name", "_dmarc."+d.Domain))
	}
	return "", nil
}

// cloudflareInUse describes the records at the MAIL FROM name in the zone that OpenOutbox does not own ("" when none).
func (p *Provisioner) cloudflareInUse(ctx context.Context, zoneID, name string) (string, error) {
	mxs, err := p.DNS.Find(ctx, zoneID, "MX", name)
	if err != nil {
		return "", err
	}
	txts, err := p.DNS.Find(ctx, zoneID, "TXT", name)
	if err != nil {
		return "", err
	}
	var hosts, texts []string
	for _, r := range mxs {
		hosts = append(hosts, r.Content)
	}
	for _, r := range txts {
		texts = append(texts, r.Content)
	}
	return inUseText(foreignMX(hosts, feedbackHost(p.Region)), spfInUse(texts)), nil
}

// MailFromInUse describes the records at name, a MAIL FROM domain d could get, that OpenOutbox does not own: another
// MX or another SPF record ("" when there are none). It reads the Cloudflare zone of an auto domain and public DNS
// otherwise. An admin's change of the MAIL FROM setting is refused while it is not "".
func (p *Provisioner) MailFromInUse(ctx context.Context, d store.Domain, name string) (string, error) {
	if name == "" {
		return "", nil
	}
	if p.DNS != nil && d.DNSMode != store.DNSManual {
		zoneID, _, err := p.DNS.ZoneID(ctx, d.Domain)
		switch {
		case err == nil:
			return p.cloudflareInUse(ctx, zoneID, name)
		case !noZone(err):
			return "", err
		}
	}
	res := p.resolver()
	var hosts, texts []string
	mxs, err := res.LookupMX(ctx, name)
	if missing, lerr := notFound(err); lerr != nil {
		return "", lerr
	} else if !missing {
		for _, mx := range mxs {
			hosts = append(hosts, mx.Host)
		}
	}
	txts, err := res.LookupTXT(ctx, name)
	if missing, lerr := notFound(err); lerr != nil {
		return "", lerr
	} else if !missing {
		texts = txts
	}
	return inUseText(foreignMX(hosts, feedbackHost(p.Region)), spfInUse(texts)), nil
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
