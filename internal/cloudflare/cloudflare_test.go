package cloudflare

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestAllowed(t *testing.T) {
	ok := [][2]string{
		{"CNAME", "abc123._domainkey.acme.example"},
		{"MX", "send.acme.example"},
		{"TXT", "send.acme.example"},
		{"TXT", "_dmarc.acme.example"},
		{"TXT", "_acme-challenge.smtp.example.com"},
		{"TXT", "_acme-challenge.example.com"},
		{"MX", "bounce.acme.example"}, // a MAIL FROM label other than send
		{"TXT", "mail-from.acme.example"},
	}
	for _, c := range ok {
		if !Allowed(c[0], c[1]) {
			t.Errorf("refused %s %s", c[0], c[1])
		}
	}
	bad := [][2]string{
		{"A", "send.acme.example"},
		{"MX", "acme.example"},  // root MX: never
		{"TXT", "acme.example"}, // root SPF: never
		{"CNAME", "www.acme.example"},
		{"CNAME", "_domainkey.acme.example"},
		{"CNAME", "_x._domainkey.acme.example"},
		{"TXT", "_mail.acme.example"},
		{"MX", "_x.acme.example"},
		{"MX", "-x.acme.example"},
		{"MX", "send.com"},
		{"AAAA", "_acme-challenge.example.com"},
		{"NS", "send.acme.example"},
	}
	for _, c := range bad {
		if Allowed(c[0], c[1]) {
			t.Errorf("allowed %s %s", c[0], c[1])
		}
	}
}

// Whatever the MAIL FROM label, only SES's MAIL FROM records can be written there; Delete stays as narrow as before.
func TestAllowedRecordContent(t *testing.T) {
	prio := 10
	ok := []Record{
		{Type: "MX", Name: "bounce.acme.example", Content: "feedback-smtp.eu-central-1.amazonses.com", Priority: &prio},
		{Type: "TXT", Name: "bounce.acme.example", Content: "v=spf1 include:amazonses.com ~all"},
		{Type: "TXT", Name: "send.acme.example", Content: `"v=spf1 include:amazonses.com ~all"`},
		{Type: "TXT", Name: "_dmarc.acme.example", Content: "v=DMARC1; p=none;"},
		{Type: "CNAME", Name: "t._domainkey.acme.example", Content: "t.dkim.amazonses.com"},
		{Type: "CNAME", Name: "t._domainkey.mail.acme.example", Content: "t.dkim.af-south-1.amazonses.com."},
		{Type: "MX", Name: "send.mail.acme.example", Content: "feedback-smtp.us-east-1.amazonses.com", Priority: &prio},
		{Type: "TXT", Name: "_acme-challenge.smtp.acme.example", Content: "challenge"},
	}
	for _, r := range ok {
		if !AllowedRecord("acme.example", r) {
			t.Errorf("refused %+v", r)
		}
	}
	bad := []Record{
		{Type: "MX", Name: "mail.acme.example", Content: "mx.evil.example"},
		{Type: "MX", Name: "send.acme.example", Content: "amazonses.com.evil.example"},
		{Type: "TXT", Name: "www.acme.example", Content: "google-site-verification=x"},
		{Type: "TXT", Name: "bounce.acme.example", Content: "v=spf1 include:evil.example ~all"},
		// Only the exact values: no look-alike hosts or extra SPF mechanisms.
		{Type: "TXT", Name: "send.acme.example", Content: "v=spf1 include:amazonses.com.evil.tld ~all"},
		{Type: "TXT", Name: "send.acme.example", Content: "v=spf1 include:amazonses.com include:evil.example ~all"},
		{Type: "MX", Name: "send.acme.example", Content: "feedback-smtp.eu-central-1.amazonses.com.evil.tld"},
		{Type: "MX", Name: "send.acme.example", Content: "feedback-smtp.x.y.amazonses.com"},
		{Type: "CNAME", Name: "t._domainkey.acme.example", Content: "t.dkim.amazonses.com.evil.tld"},
		{Type: "CNAME", Name: "t._domainkey.acme.example", Content: "other.dkim.amazonses.com"},
		{Type: "TXT", Name: "_dmarc.acme.example", Content: "v=spf1 include:amazonses.com ~all"},
		// Outside the zone, or at its apex.
		{Type: "TXT", Name: "send.elsewhere.example", Content: "v=spf1 include:amazonses.com ~all"},
		{Type: "TXT", Name: "send.notacme.example", Content: "v=spf1 include:amazonses.com ~all"},
	}
	for _, r := range bad {
		if AllowedRecord("acme.example", r) {
			t.Errorf("allowed %+v", r)
		}
	}
	// A MAIL FROM label never lands on a zone's apex: in the zone example.co.uk, "example.co.uk" is refused although it
	// has three labels.
	apex := Record{Type: "TXT", Name: "example.co.uk", Content: "v=spf1 include:amazonses.com ~all"}
	if AllowedRecord("example.co.uk", apex) {
		t.Errorf("apex of the zone allowed: %+v", apex)
	}
	if AllowedRecord("", Record{Type: "TXT", Name: "send.acme.example", Content: "v=spf1 include:amazonses.com ~all"}) {
		t.Error("allowed without a zone")
	}
	if deletable("MX", "bounce.acme.example") || deletable("TXT", "www.acme.example") || !deletable("TXT", "_acme-challenge.acme.example") ||
		!deletable("TXT", "send.acme.example") {
		t.Error("deletable")
	}
}

type fakeCF struct {
	mu      sync.Mutex
	created []Record
	deleted []string
	auth    string
}

func (f *fakeCF) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.auth = r.Header.Get("Authorization")
	reply := func(v any) {
		b, _ := json.Marshal(v)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": json.RawMessage(b)})
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/zones":
		if r.URL.Query().Get("name") == "example.com" {
			reply([]map[string]string{{"id": "z1", "name": "example.com"}})
			return
		}
		reply([]any{})
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/dns_records"):
		var rec Record
		_ = json.NewDecoder(r.Body).Decode(&rec)
		rec.ID = "r1"
		f.created = append(f.created, rec)
		reply(rec)
	case r.Method == http.MethodDelete:
		f.deleted = append(f.deleted, r.URL.Path)
		reply(map[string]string{"id": "r1"})
	default:
		w.WriteHeader(404)
		_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "errors": []map[string]any{{"code": 7003, "message": "no route"}}})
	}
}

func TestClient(t *testing.T) {
	f := &fakeCF{}
	srv := httptest.NewServer(f)
	defer srv.Close()
	var logBuf bytes.Buffer
	c := &Client{Token: "cf-test-token", BaseURL: srv.URL, Log: slog.New(slog.NewJSONHandler(&logBuf, nil))}
	ctx := context.Background()
	zid, zone, err := c.ZoneID(ctx, "_acme-challenge.smtp.example.com")
	if err != nil || zid != "z1" || zone != "example.com" {
		t.Fatalf("zone = %s %s %v", zid, zone, err)
	}
	id, err := c.Create(ctx, zid, zone, Record{Type: "TXT", Name: "_acme-challenge.smtp.example.com", Content: "abc", TTL: 60})
	if err != nil || id != "r1" {
		t.Fatalf("create = %s %v", id, err)
	}
	if f.auth != "Bearer cf-test-token" {
		t.Fatalf("auth header = %q", f.auth)
	}
	if err := c.Delete(ctx, zid, Record{ID: id, Type: "TXT", Name: "_acme-challenge.smtp.example.com"}); err != nil {
		t.Fatal(err)
	}
	// A record outside the allowed set never reaches Cloudflare.
	if _, err := c.Create(ctx, zid, zone, Record{Type: "MX", Name: "example.com", Content: "evil.example"}); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("root MX: %v", err)
	}
	if err := c.Delete(ctx, zid, Record{ID: "x", Type: "A", Name: "example.com"}); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("delete A: %v", err)
	}
	if len(f.created) != 1 || len(f.deleted) != 1 {
		t.Fatalf("requests: created %d deleted %d", len(f.created), len(f.deleted))
	}
	if _, _, err := c.ZoneID(ctx, "x.notours.example"); err == nil {
		t.Fatal("zone outside the account found")
	}
	logs := logBuf.String()
	for _, want := range []string{`"event":"dns.record_written"`, `"event":"dns.record_deleted"`, `"event":"dns.record_refused"`,
		`"record_name":"_acme-challenge.smtp.example.com"`, `"zone_id":"z1"`} {
		if !strings.Contains(logs, want) {
			t.Errorf("audit log lacks %s:\n%s", want, logs)
		}
	}
	if strings.Contains(logs, "cf-test-token") {
		t.Fatal("token in the log")
	}
}
