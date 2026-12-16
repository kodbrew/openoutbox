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
// resolve); a ready domain that stops passing is broken. The custom MAIL FROM never holds a domain back while SES
// sends with its own MAIL FROM domain until it succeeds (BehaviorOnMxFailure USE_DEFAULT_VALUE, which OpenOutbox sets
// on the identities it manages); its state (Domain.MailFromStatus) is then only shown. An identity set to
// REJECT_MESSAGE makes SES refuse to send until its MAIL FROM succeeds, so the domain is not ready meanwhile
// (mail_from_rejects).
//
// Kept domains (Domain.CheckOnly: ready before this release, or set ready by hand) are only checked: no identity is
// created or changed and no record written for them, and readiness follows SES alone (an identity without DKIM of its
// own, BYODKIM or Deterministic Easy DKIM stays ready). A domain under a verified parent domain's identity sends with
// it and gets no identity of its own. The DKIM CNAMEs point into the identity's SigningHostedZone.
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
	Create(ctx context.Context, zoneID, zone string, r cloudflare.Record) (string, error)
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

	id, err := p.ensureIdentity(ctx, d, zoneID == "")
	if err != nil {
		return 0, err
	}
	if id.out == nil { // check-only, with no identity of its own and no verified parent: nothing is created for it
		p.setStatus(ctx, d, before, pendingOr(before), "identity_missing")
		return CheckSoon, nil
	}
	ident := id.out
	// keep: a check-only domain, or one under a parent's identity. Nothing is written for it, and readiness follows
	// SES alone; an identity that signs without DKIM of its own (a legacy, TXT-verified one) can be ready.
	keep := d.CheckOnly || id.parent
	dnsDetail := ""
	switch {
	case zoneID != "" && !keep:
		conflict, err := p.ensureDNS(ctx, zoneID, zone, d)
		if err != nil {
			return 0, err
		}
		if conflict != "" {
			p.setStatus(ctx, d, before, store.DomainBroken, "dns_conflict:"+conflict)
			return CheckReady, nil
		}
	case zoneID == "" && !id.parent:
		recs, err := LookupDomain(ctx, p.resolver(), *d, p.Region)
		if err != nil {
			return 0, fmt.Errorf("dns lookup: %w", err)
		}
		d.MailFromConflict = mailFromConflict(recs)
		if !keep {
			dnsDetail = firstFailing(recs)
		}
	}

	// Status from SES (and, manual, from public DNS).
	verified := ident.VerifiedForSendingStatus
	dkim := types.DkimStatusNotStarted
	if ident.DkimAttributes != nil {
		dkim = ident.DkimAttributes.Status
	}
	dkimOK := dkim == types.DkimStatusSuccess || (keep && dkimOff(ident.DkimAttributes))
	waiting := store.DomainVerifying
	if zoneID == "" {
		waiting = store.DomainPending // manual: the operator still has records to publish
	}
	notReady := firstNonEmpty(dnsDetail, reason(dkimOK, verified))
	if notReady == "" && id.rejects {
		notReady = "mail_from_rejects"
	}
	switch {
	case notReady == "":
		p.setStatus(ctx, d, before, store.DomainReady, "")
		return CheckReady, nil
	case before == store.DomainReady && verified && dkim == types.DkimStatusTemporaryFailure && dnsDetail == "" && !id.rejects:
		// SES could not look at the DKIM records this time: a ready domain stays ready until it knows more.
		p.setStatus(ctx, d, before, store.DomainReady, "")
		return CheckSoon, nil
	case before == store.DomainReady || before == store.DomainBroken:
		p.setStatus(ctx, d, before, store.DomainBroken, notReady)
		return CheckSoon, nil
	default:
		p.setStatus(ctx, d, before, waiting, notReady)
		return CheckSoon, nil
	}
}

// dkimOff: the identity does not sign with DKIM of its own (signing off, or DKIM never set up).
func dkimOff(a *types.DkimAttributes) bool {
	return a == nil || !a.SigningEnabled || a.Status == types.DkimStatusNotStarted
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

// identity is what ensureIdentity found: the identity SES reports for the domain (out), or for a verified parent
// domain it sends under (parent); out is nil when a check-only domain has neither. rejects: the identity's custom MAIL
// FROM has not succeeded and its BehaviorOnMxFailure is REJECT_MESSAGE, so SES refuses to send until it does.
type identity struct {
	out     *sesv2.GetEmailIdentityOutput
	parent  bool
	rejects bool
}

// ensureIdentity creates the SES identity (Easy DKIM RSA-2048, the MAIL FROM of the domain's setting) when it is
// missing; it fills d's DKIM tokens and signing zone, MAIL FROM and identity origin and returns the identity as SES
// reports it.
//
// A missing identity is not created when a verified parent domain's identity covers the domain (SES sends for its
// subdomains), nor for a check-only domain. Neither is changed: a parent's identity belongs to the parent domain.
//
// manual (no Cloudflare zone) and check-only: an identity that already existed at the domain's first check is only
// read, never changed, so a hand-managed setup stays as it is. An identity OpenOutbox created gets its MAIL FROM only
// when it has none (a creation interrupted before that step). auto: the MAIL FROM follows the setting (set, or turned
// off), the records written on Cloudflare, and a MAIL FROM that would make SES refuse to send while its MX record is
// missing (REJECT_MESSAGE) is set again with USE_DEFAULT_VALUE.
func (p *Provisioner) ensureIdentity(ctx context.Context, d *store.Domain, manual bool) (identity, error) {
	ident, err := p.SES.GetEmailIdentity(ctx, &sesv2.GetEmailIdentityInput{EmailIdentity: aws.String(d.Domain)})
	if sesNotFound(err) {
		parent, perr := p.parentIdentity(ctx, d.Domain)
		if perr != nil {
			return identity{}, perr
		}
		if parent != nil {
			if d.IdentityOrigin != store.IdentityParent {
				p.Log.InfoContext(ctx, "sender domain uses its parent domain's ses identity", slog.String("domain", d.Domain),
					slog.String("event", "domain.identity_parent"))
			}
			d.IdentityOrigin, d.DKIMTokens, d.DKIMOrigin, d.DKIMZone = store.IdentityParent, []string{}, "", ""
			d.MailFrom, d.MailFromStatus, d.MailFromConflict = nil, "", ""
			return identity{out: parent, parent: true, rejects: mailFromRejects(parent)}, nil
		}
		if d.CheckOnly {
			p.Log.WarnContext(ctx, "check-only sender domain has no ses identity: none is created", slog.String("domain", d.Domain),
				slog.String("event", "domain.identity_missing"))
			return identity{}, nil
		}
	}
	switch {
	case sesNotFound(err):
		out, cerr := p.SES.CreateEmailIdentity(ctx, &sesv2.CreateEmailIdentityInput{
			EmailIdentity:         aws.String(d.Domain),
			DkimSigningAttributes: &types.DkimSigningAttributes{NextSigningKeyLength: types.DkimSigningKeyLengthRsa2048Bit},
		})
		if cerr != nil {
			return identity{}, fmt.Errorf("create identity: %w", cerr)
		}
		d.IdentityOrigin = store.IdentityCreated
		p.Log.InfoContext(ctx, "ses identity created", slog.String("domain", d.Domain), slog.String("event", "domain.identity_created"))
		if out.DkimAttributes != nil {
			d.DKIMTokens = out.DkimAttributes.Tokens
		}
		ident, err = p.SES.GetEmailIdentity(ctx, &sesv2.GetEmailIdentityInput{EmailIdentity: aws.String(d.Domain)})
	case err == nil && (d.IdentityOrigin == "" || d.IdentityOrigin == store.IdentityParent):
		d.IdentityOrigin = store.IdentityExisting
		if manual || d.CheckOnly {
			p.Log.InfoContext(ctx, "ses identity exists: it is read, not changed", slog.String("domain", d.Domain),
				slog.String("event", "domain.identity_existing"))
		}
	}
	if err != nil {
		return identity{}, fmt.Errorf("get identity: %w", err)
	}
	d.DKIMOrigin, d.DKIMZone = "", ""
	if a := ident.DkimAttributes; a != nil {
		if len(a.Tokens) > 0 {
			d.DKIMTokens = a.Tokens
		}
		d.DKIMOrigin, d.DKIMZone = string(a.SigningAttributesOrigin), aws.ToString(a.SigningHostedZone)
	}
	current := ""
	if ident.MailFromAttributes != nil {
		current = aws.ToString(ident.MailFromAttributes.MailFromDomain)
	}
	want := WantedMailFrom(*d)
	rejects := mailFromRejects(ident)
	set := current != want || (current != "" && rejects)
	switch {
	case d.CheckOnly:
		set = false
	case manual:
		set = d.IdentityOrigin == store.IdentityCreated && current == "" && want != ""
	}
	d.MailFromStatus = ""
	if ident.MailFromAttributes != nil && current != "" {
		d.MailFromStatus = mailFromState(ident.MailFromAttributes.MailFromDomainStatus)
	}
	if set {
		if err := p.putMailFrom(ctx, d.Domain, want); err != nil {
			return identity{}, err
		}
		current, rejects = want, false // putMailFrom sets USE_DEFAULT_VALUE
		d.MailFromStatus = ""
		if want != "" {
			d.MailFromStatus = store.MailFromPending // SES checks the new one
		}
	}
	if rejects {
		p.Log.WarnContext(ctx, "ses refuses to send for the domain until its MAIL FROM succeeds (REJECT_MESSAGE)",
			slog.String("domain", d.Domain), slog.String("mail_from", current), slog.String("event", "domain.mail_from_rejects"))
	}
	d.MailFrom = &current
	return identity{out: ident, rejects: rejects}, nil
}

// mailFromRejects: the identity has a custom MAIL FROM that has not succeeded, and SES refuses to send while it does
// not (BehaviorOnMxFailure REJECT_MESSAGE) instead of using its own MAIL FROM domain.
func mailFromRejects(ident *sesv2.GetEmailIdentityOutput) bool {
	a := ident.MailFromAttributes
	return a != nil && aws.ToString(a.MailFromDomain) != "" && a.BehaviorOnMxFailure == types.BehaviorOnMxFailureRejectMessage &&
		a.MailFromDomainStatus != types.MailFromDomainStatusSuccess
}

// parentIdentity returns the identity of the nearest parent domain (with two or more labels) that SES verified for
// sending: SES sends for its subdomains without an identity of their own. nil when there is none.
func (p *Provisioner) parentIdentity(ctx context.Context, domain string) (*sesv2.GetEmailIdentityOutput, error) {
	labels := strings.Split(domain, ".")
	for i := 1; i+2 <= len(labels); i++ {
		out, err := p.SES.GetEmailIdentity(ctx, &sesv2.GetEmailIdentityInput{EmailIdentity: aws.String(strings.Join(labels[i:], "."))})
		switch {
		case sesNotFound(err):
			continue
		case err != nil:
			return nil, fmt.Errorf("get parent identity: %w", err)
		case out.VerifiedForSendingStatus:
			return out, nil
		}
	}
	return nil, nil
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
			if _, err := p.DNS.Create(ctx, zoneID, zone, r); err != nil {
				return "", err
			}
			p.Log.InfoContext(ctx, "dns record written", slog.String("event", "dns.record_written"), slog.String("type", r.Type), slog.String("name", r.Name))
		case !contains(have, r):
			if r.Type != "TXT" {
				return r.Name, nil
			}
			if _, err := p.DNS.Create(ctx, zoneID, zone, r); err != nil { // another TXT (not SPF) next to ours is fine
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
		if _, err := p.DNS.Create(ctx, zoneID, zone, DMARCRecord(d.Domain).cloudflare()); err != nil {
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
