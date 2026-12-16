// Package cloudflare is the narrow Cloudflare DNS client the service uses: it can only write the records listed below.
// The token can edit every record of its zones; this package is the limit:
//
//	<selector>._domainkey.<domain>  CNAME  (SES Easy DKIM: <selector>.<SES DKIM zone>)
//	send.<domain>                   MX, TXT (custom MAIL FROM: SES's feedback host, its SPF record)
//	_dmarc.<domain>                 TXT    (only when none exists)
//	_acme-challenge.<host>          TXT    (SMTP certificate, removed after validation)
//
// Every record must be strictly inside the zone it is written to (never its apex). Every other name, type or content
// is refused before any request is made.
package cloudflare

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/kodbrew/openoutbox/internal/obs"
)

var ErrNotAllowed = errors.New("cloudflare: record not allowed for this service")

// Allowed reports whether the service may write a record of type typ named name: a DKIM CNAME, the MX and TXT records of
// a MAIL FROM domain (one LDH label under a domain with at least two labels: send.<domain> by default, another label
// when the domain's MAIL FROM setting says so; never a domain's apex), _dmarc and _acme-challenge TXT records. Create
// also checks the content (AllowedRecord); Delete allows only the names the service wrote before MAIL FROM labels
// (deletable).
func Allowed(typ, name string) bool {
	name = strings.ToLower(strings.TrimSuffix(name, "."))
	labels := strings.Split(name, ".")
	if len(labels) < 3 {
		return false
	}
	switch typ {
	case "CNAME":
		return len(labels) >= 4 && labels[1] == "_domainkey" && labels[0] != "" && !strings.HasPrefix(labels[0], "_")
	case "MX":
		return ldhLabel(labels[0])
	case "TXT":
		return ldhLabel(labels[0]) || labels[0] == "_dmarc" || labels[0] == "_acme-challenge"
	}
	return false
}

// ldhLabel: letters, digits and inner hyphens, 1 to 63 characters (a MAIL FROM label; no underscore names).
func ldhLabel(l string) bool {
	if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
		return false
	}
	for _, c := range l {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

// SPFValue is the one SPF record the service writes at a MAIL FROM name.
const SPFValue = "v=spf1 include:amazonses.com ~all"

var (
	feedbackHostRe = regexp.MustCompile(`^feedback-smtp\.[a-z0-9-]+\.amazonses\.com$`)
	dkimTargetRe   = regexp.MustCompile(`^[a-z0-9-]+(\.[a-z0-9-]+)*\.amazonses\.com$`)
)

// AllowedRecord is Allowed plus the zone and the content. The name must be strictly inside zone (the zone the record is
// written to; never its apex, so a MAIL FROM label can never land on a registrable domain such as example.co.uk). An
// MX record may only be SES's feedback host of a region, a TXT record on a MAIL FROM name only exactly SPFValue, and a
// DKIM CNAME only <selector>.<a zone under amazonses.com>. So whatever the label, the service can write nothing but
// SES's records there.
func AllowedRecord(zone string, r Record) bool {
	if !Allowed(r.Type, r.Name) {
		return false
	}
	name := strings.ToLower(strings.TrimSuffix(r.Name, "."))
	zone = strings.ToLower(strings.TrimSuffix(zone, "."))
	if zone == "" || !strings.HasSuffix(name, "."+zone) {
		return false
	}
	first, _, _ := strings.Cut(name, ".")
	content := strings.ToLower(strings.Trim(strings.TrimSpace(r.Content), `"`))
	content = strings.TrimSuffix(content, ".")
	switch {
	case r.Type == "MX":
		return feedbackHostRe.MatchString(content)
	case r.Type == "TXT" && ldhLabel(first):
		return content == SPFValue
	case r.Type == "TXT" && first == "_dmarc":
		return strings.HasPrefix(content, "v=dmarc1;")
	case r.Type == "CNAME":
		return strings.HasPrefix(content, first+".") && dkimTargetRe.MatchString(content)
	}
	return true // _acme-challenge TXT: the challenge value
}

// deletable: the names Delete may remove (the ACME challenge cleanup), as narrow as before MAIL FROM labels.
func deletable(typ, name string) bool {
	first, _, _ := strings.Cut(strings.ToLower(name), ".")
	return Allowed(typ, name) && (typ == "CNAME" || first == "send" || strings.HasPrefix(first, "_"))
}

type Record struct {
	ID       string `json:"id,omitempty"`
	Type     string `json:"type"`
	Name     string `json:"name"`
	Content  string `json:"content"`
	TTL      int    `json:"ttl"`
	Priority *int   `json:"priority,omitempty"`
	Proxied  *bool  `json:"proxied,omitempty"`
}

type Client struct {
	Token   string
	BaseURL string // default https://api.cloudflare.com/client/v4
	HTTP    *http.Client
	// Log receives one line per write and delete (event dns.record_written / dns.record_deleted / dns.record_refused):
	// the token may be shared with other tools (a reverse proxy's ACME, say), so every change the service makes is auditable.
	Log *slog.Logger
}

func (c *Client) audit(ctx context.Context, level slog.Level, event, zoneID string, r Record, err error) {
	if c.Log == nil {
		return
	}
	attrs := []any{slog.String("event", event), slog.String("actor", obs.App), slog.String("zone_id", zoneID),
		slog.String("record_type", r.Type), slog.String("record_name", strings.ToLower(r.Name))}
	if r.ID != "" {
		attrs = append(attrs, slog.String("record_id", r.ID))
	}
	if err != nil {
		attrs = append(attrs, slog.Any("err", err))
		level = slog.LevelError
	}
	c.Log.Log(ctx, level, "cloudflare dns change", attrs...)
}

type envelope struct {
	Success bool `json:"success"`
	Errors  []struct {
		Code    int
		Message string
	} `json:"errors"`
	Result json.RawMessage `json:"result"`
}

func (c *Client) do(ctx context.Context, method, path string, body any, out any) error {
	base := c.BaseURL
	if base == "" {
		base = "https://api.cloudflare.com/client/v4"
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Content-Type", "application/json")
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	res, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("cloudflare: %s %s: %w", method, strings.SplitN(path, "?", 2)[0], err)
	}
	defer res.Body.Close()
	var env envelope
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&env); err != nil {
		return fmt.Errorf("cloudflare: %s: status %d", method, res.StatusCode)
	}
	if !env.Success {
		if len(env.Errors) > 0 {
			return fmt.Errorf("cloudflare: %s: %d %s", method, env.Errors[0].Code, env.Errors[0].Message)
		}
		return fmt.Errorf("cloudflare: %s: status %d", method, res.StatusCode)
	}
	if out != nil {
		return json.Unmarshal(env.Result, out)
	}
	return nil
}

// ZoneID finds the zone holding name by trying its parent domains (longest first).
func (c *Client) ZoneID(ctx context.Context, name string) (string, string, error) {
	labels := strings.Split(strings.ToLower(strings.TrimSuffix(name, ".")), ".")
	for i := 0; i < len(labels)-1; i++ {
		zone := strings.Join(labels[i:], ".")
		var zones []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		if err := c.do(ctx, http.MethodGet, "/zones?name="+url.QueryEscape(zone), nil, &zones); err != nil {
			return "", "", err
		}
		if len(zones) == 1 && zones[0].Name == zone {
			return zones[0].ID, zone, nil
		}
	}
	return "", "", fmt.Errorf("cloudflare: no zone for %s in this account", name)
}

// Find returns the records of type typ named name.
func (c *Client) Find(ctx context.Context, zoneID, typ, name string) ([]Record, error) {
	var out []Record
	q := url.Values{"type": {typ}, "name": {strings.ToLower(strings.TrimSuffix(name, "."))}}
	err := c.do(ctx, http.MethodGet, "/zones/"+zoneID+"/dns_records?"+q.Encode(), nil, &out)
	return out, err
}

// Create writes an allowed record (DNS only, never proxied) into the zone zoneID named zone and returns its id.
func (c *Client) Create(ctx context.Context, zoneID, zone string, r Record) (string, error) {
	if !AllowedRecord(zone, r) {
		c.audit(ctx, slog.LevelWarn, "dns.record_refused", zoneID, r, nil)
		return "", fmt.Errorf("%w: %s %s", ErrNotAllowed, r.Type, r.Name)
	}
	if r.TTL == 0 {
		r.TTL = 300
	}
	if r.Type != "MX" && r.Type != "TXT" { // proxied applies to CNAME / A only; always grey cloud
		f := false
		r.Proxied = &f
	}
	var out Record
	if err := c.do(ctx, http.MethodPost, "/zones/"+zoneID+"/dns_records", r, &out); err != nil {
		c.audit(ctx, slog.LevelError, "dns.record_written", zoneID, r, err)
		return "", err
	}
	r.ID = out.ID
	c.audit(ctx, slog.LevelInfo, "dns.record_written", zoneID, r, nil)
	return out.ID, nil
}

// Delete removes a record by id after checking that it is one the service may write.
func (c *Client) Delete(ctx context.Context, zoneID string, r Record) error {
	if !deletable(r.Type, r.Name) || r.ID == "" {
		c.audit(ctx, slog.LevelWarn, "dns.record_refused", zoneID, r, nil)
		return fmt.Errorf("%w: %s %s", ErrNotAllowed, r.Type, r.Name)
	}
	err := c.do(ctx, http.MethodDelete, "/zones/"+zoneID+"/dns_records/"+url.PathEscape(r.ID), nil, nil)
	c.audit(ctx, slog.LevelInfo, "dns.record_deleted", zoneID, r, err)
	return err
}

// ACMEDNS publishes the DNS-01 challenge record (certs.DNS).
type ACMEDNS struct{ Client *Client }

// Present creates the TXT record fqdn = value (TTL 60) and returns its cleanup.
func (a ACMEDNS) Present(ctx context.Context, fqdn, value string) (func(context.Context) error, error) {
	zoneID, zone, err := a.Client.ZoneID(ctx, fqdn)
	if err != nil {
		return nil, err
	}
	rec := Record{Type: "TXT", Name: fqdn, Content: value, TTL: 60}
	id, err := a.Client.Create(ctx, zoneID, zone, rec)
	if err != nil {
		return nil, err
	}
	rec.ID = id
	return func(ctx context.Context) error { return a.Client.Delete(ctx, zoneID, rec) }, nil
}
