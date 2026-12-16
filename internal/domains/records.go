package domains

import (
	"context"
	"errors"
	"net"
	"strings"

	"github.com/kodbrew/openoutbox/internal/cloudflare"
	"github.com/kodbrew/openoutbox/internal/store"
)

// Record values. The Cloudflare path writes these and the manual path asks the operator for the same ones: both come
// from Records, so they cannot drift.
const (
	SPFValue   = cloudflare.SPFValue
	DMARCValue = "v=DMARC1; p=none;"
	MXPriority = 10
)

// Record is one DNS record a sender domain needs.
type Record struct {
	Type     string `json:"type"`
	Name     string `json:"name"`
	Value    string `json:"value"`
	Priority int    `json:"priority,omitempty"` // MX only
}

// DefaultMailFromLabel is the MAIL FROM label of a new domain: its MAIL FROM domain is send.<domain>.
const DefaultMailFromLabel = "send"

// MailFrom is the default custom MAIL FROM domain of domain (send.<domain>).
func MailFrom(domain string) string { return MailFromFor(domain, DefaultMailFromLabel) }

// MailFromFor is the custom MAIL FROM domain <label>.<domain>, or "" when label is "" (custom MAIL FROM off).
func MailFromFor(domain, label string) string {
	if label == "" {
		return ""
	}
	return label + "." + domain
}

// WantedMailFrom is the MAIL FROM domain d's setting asks for ("" when it is off).
func WantedMailFrom(d store.Domain) string { return MailFromFor(d.Domain, d.MailFromLabel) }

// ValidMailFromLabel reports whether label can be a MAIL FROM label of domain: one DNS label (lower-case letters,
// digits and inner hyphens, 1 to 63 characters) and a whole name within 253 characters. "" is not a label (it means
// off), so the MAIL FROM domain can never be the domain itself.
func ValidMailFromLabel(domain, label string) bool {
	if label == "" || len(label) > 63 || len(label)+1+len(domain) > 253 || label[0] == '-' || label[len(label)-1] == '-' {
		return false
	}
	for _, c := range label {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

func regionOr(region string) string {
	if region == "" {
		return "eu-central-1"
	}
	return region
}

// Records returns the records a sender domain with the default MAIL FROM label needs: send.<domain> MX (the region's
// SES feedback host) and SPF TXT, and one DKIM CNAME per SES Easy DKIM token. DMARC is not here: it is written (or
// asked for) only when missing.
func Records(domain, region string, dkimTokens []string) []Record {
	return recordsFor(domain, MailFrom(domain), region, dkimTokens, "", "")
}

// WantedRecords are the records d's settings ask for: the MX and SPF records of its MAIL FROM setting (none when it
// is off) and its DKIM CNAMEs. The Cloudflare path writes these.
func WantedRecords(d store.Domain, region string) []Record {
	return recordsFor(d.Domain, WantedMailFrom(d), region, d.DKIMTokens, d.DKIMOrigin, d.DKIMZone)
}

// ExpectedRecords are the records d needs as its SES identity is set up: the MX and SPF records of the identity's
// own MAIL FROM domain (none when it has no custom MAIL FROM; before the identity was read, those of the domain's
// MAIL FROM setting) and its DKIM CNAMEs. A domain that sends under a parent domain's identity needs none of its own.
func ExpectedRecords(d store.Domain, region string) []Record {
	if d.IdentityOrigin == store.IdentityParent {
		return nil
	}
	mailFrom := WantedMailFrom(d)
	if d.MailFrom != nil {
		mailFrom = *d.MailFrom
	}
	return recordsFor(d.Domain, mailFrom, region, d.DKIMTokens, d.DKIMOrigin, d.DKIMZone)
}

// DKIMExternal is the SigningAttributesOrigin of an identity with its own DKIM key (BYODKIM): its tokens are a
// selector, its record a TXT with the public key that only the operator knows, and SES alone says whether it is there.
const DKIMExternal = "EXTERNAL"

// defaultDKIMZone is SES's Easy DKIM zone when the identity names none (SigningHostedZone).
const defaultDKIMZone = "dkim.amazonses.com"

// recordsFor builds the records: DKIM CNAMEs <token>._domainkey.<domain> → <token>.<zone>, where zone is the
// identity's SigningHostedZone (it differs per region and identity, e.g. for Deterministic Easy DKIM); none for an
// identity with its own DKIM key (dkimOrigin EXTERNAL).
func recordsFor(domain, mailFrom, region string, dkimTokens []string, dkimOrigin, dkimZone string) []Record {
	var out []Record
	if mailFrom != "" {
		out = append(out,
			Record{Type: "MX", Name: mailFrom, Value: feedbackHost(region), Priority: MXPriority},
			Record{Type: "TXT", Name: mailFrom, Value: SPFValue})
	}
	if dkimOrigin == DKIMExternal {
		return out
	}
	if dkimZone == "" {
		dkimZone = defaultDKIMZone
	}
	for _, t := range dkimTokens {
		out = append(out, Record{Type: "CNAME", Name: t + "._domainkey." + domain, Value: t + "." + strings.TrimSuffix(dkimZone, ".")})
	}
	return out
}

// DMARCRecord is the policy suggested when a domain has none.
func DMARCRecord(domain string) Record {
	return Record{Type: "TXT", Name: "_dmarc." + domain, Value: DMARCValue}
}

func (r Record) cloudflare() cloudflare.Record {
	c := cloudflare.Record{Type: r.Type, Name: r.Name, Content: r.Value}
	if r.Type == "MX" {
		p := r.Priority
		c.Priority = &p
	}
	return c
}

// Record statuses in a lookup.
const (
	RecordOK      = "ok"
	RecordMissing = "missing"
	RecordDiffers = "differs"
	RecordInUse   = "in_use" // the MAIL FROM name has records OpenOutbox does not own (Current lists them)
)

// feedbackHost is the region's SES feedback host, the one MX a MAIL FROM domain may have.
func feedbackHost(region string) string {
	return "feedback-smtp." + regionOr(region) + ".amazonses.com"
}

// foreignMX are the MX hosts at a MAIL FROM name other than SES's feedback host (ours). SES needs exactly one MX record
// there, its own: with another one the custom MAIL FROM fails, and a name that receives mail must not be a MAIL FROM
// domain.
func foreignMX(hosts []string, ours string) []string {
	var out []string
	for _, h := range hosts {
		if norm(h) != norm(ours) {
			out = append(out, norm(h))
		}
	}
	return out
}

// spfInUse are the SPF records at a MAIL FROM name that are in the way: every SPF record that does not include
// amazonses.com, or every SPF record when there are several (two SPF records are a permanent error). One SPF record
// that includes amazonses.com is fine as it is.
func spfInUse(txts []string) []string {
	var spf, foreign []string
	for _, t := range txts {
		n := norm(t)
		if !strings.HasPrefix(n, "v=spf1") {
			continue
		}
		spf = append(spf, t)
		if !strings.Contains(n, "include:amazonses.com") {
			foreign = append(foreign, t)
		}
	}
	if len(foreign) == 0 && len(spf) > 1 {
		return spf
	}
	return foreign
}

// inUseText describes the records in the way at a MAIL FROM name, "" when there are none.
func inUseText(mx, spf []string) string {
	var parts []string
	for _, h := range mx {
		parts = append(parts, "MX "+h)
	}
	for _, t := range spf {
		parts = append(parts, `TXT "`+strings.Trim(t, `"`)+`"`)
	}
	return strings.Join(parts, "; ")
}

// mailFromConflict describes the records in the way at the MAIL FROM name of a lookup, "" when there are none.
func mailFromConflict(recs []RecordStatus) string {
	var mx, spf []string
	for _, r := range recs {
		if r.Purpose != PurposeMailFrom || r.Status != RecordInUse {
			continue
		}
		if r.Type == "MX" {
			mx = append(mx, r.Current...)
		} else {
			spf = append(spf, r.Current...)
		}
	}
	return inUseText(mx, spf)
}

// Record purposes in a lookup.
const (
	PurposeDKIM     = "dkim"      // required for ready
	PurposeMailFrom = "mail_from" // for the custom MAIL FROM; SES sends with its own until they are in place
	PurposeDMARC    = "dmarc"     // recommended
)

// RecordStatus is a record and what public DNS has for it.
type RecordStatus struct {
	Record
	Status   string   `json:"status"`
	Purpose  string   `json:"purpose"`           // PurposeDKIM, PurposeMailFrom or PurposeDMARC
	Required bool     `json:"required"`          // only the DKIM records are required for ready
	Current  []string `json:"current,omitempty"` // what DNS has when it differs
}

// Resolver is the part of *net.Resolver the record lookup uses.
type Resolver interface {
	LookupCNAME(ctx context.Context, host string) (string, error)
	LookupMX(ctx context.Context, name string) ([]*net.MX, error)
	LookupTXT(ctx context.Context, name string) ([]string, error)
}

// notFound reports whether a lookup error says the name or record does not exist. A timeout or a temporary failure is
// not "missing": the caller gets the error and keeps the domain's status.
func notFound(err error) (bool, error) {
	if err == nil {
		return false, nil
	}
	var de *net.DNSError
	if errors.As(err, &de) && !de.IsTimeout && !de.IsTemporary {
		return true, nil
	}
	return false, err
}

// LookupRecords checks the domain's records (Records) in public DNS. The DMARC record is listed only when neither the
// domain nor a parent domain (it inherits that policy) has one.
func LookupRecords(ctx context.Context, res Resolver, domain, region string, dkimTokens []string) ([]RecordStatus, error) {
	return lookup(ctx, res, domain, Records(domain, region, dkimTokens))
}

// LookupDomain checks d's ExpectedRecords in public DNS, like LookupRecords.
func LookupDomain(ctx context.Context, res Resolver, d store.Domain, region string) ([]RecordStatus, error) {
	return lookup(ctx, res, d.Domain, ExpectedRecords(d, region))
}

func lookup(ctx context.Context, res Resolver, domain string, recs []Record) ([]RecordStatus, error) {
	var out []RecordStatus
	for _, r := range recs {
		st := RecordStatus{Record: r, Purpose: PurposeMailFrom}
		if r.Type == "CNAME" {
			st.Purpose, st.Required = PurposeDKIM, true
		}
		var err error
		switch r.Type {
		case "CNAME":
			var got string
			got, err = res.LookupCNAME(ctx, r.Name)
			switch missing, lerr := notFound(err); {
			case lerr != nil:
				return nil, lerr
			case missing:
				st.Status = RecordMissing
			case norm(got) == norm(r.Value):
				st.Status = RecordOK
			default:
				st.Status, st.Current = RecordDiffers, []string{norm(got)}
			}
		case "MX":
			var mxs []*net.MX
			mxs, err = res.LookupMX(ctx, r.Name)
			missing, lerr := notFound(err)
			if lerr != nil {
				return nil, lerr
			}
			st.Status = RecordMissing
			if !missing && len(mxs) > 0 {
				var hosts []string
				for _, mx := range mxs {
					hosts = append(hosts, mx.Host)
				}
				st.Status = RecordOK
				if foreign := foreignMX(hosts, r.Value); len(foreign) > 0 {
					st.Status, st.Current = RecordInUse, foreign
				}
			}
		case "TXT":
			var txts []string
			txts, err = res.LookupTXT(ctx, r.Name)
			missing, lerr := notFound(err)
			if lerr != nil {
				return nil, lerr
			}
			st.Status = RecordMissing
			if !missing {
				for _, t := range txts {
					n := norm(t)
					if strings.HasPrefix(n, "v=spf1") && strings.Contains(n, "include:amazonses.com") {
						st.Status = RecordOK
					}
				}
				if inUse := spfInUse(txts); len(inUse) > 0 {
					st.Status, st.Current = RecordInUse, inUse
				}
			}
		}
		out = append(out, st)
	}
	has, err := hasDMARC(ctx, res, domain)
	if err != nil {
		return nil, err
	}
	if !has {
		out = append(out, RecordStatus{Record: DMARCRecord(domain), Status: RecordMissing, Purpose: PurposeDMARC})
	}
	return out, nil
}

// hasDMARC looks for a DMARC policy at the domain and at each parent with two or more labels.
func hasDMARC(ctx context.Context, res Resolver, domain string) (bool, error) {
	labels := strings.Split(domain, ".")
	for i := 0; i+2 <= len(labels); i++ {
		txts, err := res.LookupTXT(ctx, "_dmarc."+strings.Join(labels[i:], "."))
		if missing, lerr := notFound(err); lerr != nil {
			return false, lerr
		} else if missing {
			continue
		}
		for _, t := range txts {
			if strings.HasPrefix(norm(t), "v=dmarc1") {
				return true, nil
			}
		}
	}
	return false, nil
}

// firstFailing is the first required record that is not ok, for a status detail ("dns_missing:<name>").
func firstFailing(recs []RecordStatus) string {
	for _, r := range recs {
		if r.Required && r.Status != RecordOK {
			return "dns_" + r.Status + ":" + r.Name
		}
	}
	return ""
}
