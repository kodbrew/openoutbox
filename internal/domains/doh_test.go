package domains

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// dohAnswer is what the test server answers for one question.
type dohAnswer struct {
	rcode dnsmessage.RCode
	add   func(b *dnsmessage.Builder, q dnsmessage.Question) error // the answer section
}

// dohServer is an RFC 8484 server over TLS that answers from answers (name + "/" + type, e.g. "a.example./TXT");
// any other question gets NXDOMAIN.
func dohServer(t *testing.T, answers map[string]dohAnswer) *httptest.Server {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodPost || req.Header.Get("Content-Type") != dnsMessageType ||
			req.Header.Get("Accept") != dnsMessageType {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		body, _ := io.ReadAll(req.Body)
		var p dnsmessage.Parser
		h, err := p.Start(body)
		if err != nil || h.ID != 0 || !h.RecursionDesired {
			http.Error(w, "bad message", http.StatusBadRequest)
			return
		}
		q, err := p.Question()
		if err != nil {
			http.Error(w, "no question", http.StatusBadRequest)
			return
		}
		a, ok := answers[strings.ToLower(q.Name.String())+"/"+strings.TrimPrefix(q.Type.String(), "Type")]
		if !ok {
			a = dohAnswer{rcode: dnsmessage.RCodeNameError}
		}
		b := dnsmessage.NewBuilder(nil, dnsmessage.Header{Response: true, RecursionDesired: true,
			RecursionAvailable: true, RCode: a.rcode})
		b.EnableCompression()
		must(t, b.StartQuestions())
		must(t, b.Question(q))
		must(t, b.StartAnswers())
		if a.add != nil {
			must(t, a.add(&b, q))
		}
		msg, err := b.Finish()
		must(t, err)
		w.Header().Set("Content-Type", dnsMessageType)
		_, _ = w.Write(msg)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Error(err)
	}
}

func rh(name string, typ dnsmessage.Type) dnsmessage.ResourceHeader {
	return dnsmessage.ResourceHeader{Name: dnsmessage.MustNewName(name), Type: typ, Class: dnsmessage.ClassINET, TTL: 60}
}

// testResolver is a DoHResolver for srv that trusts its certificate.
func testResolver(t *testing.T, srv *httptest.Server) *DoHResolver {
	t.Helper()
	r, err := newDoHResolver(srv.URL+"/dns-query", nil, srv.Client().Transport)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func isNotFound(err error) bool {
	var de *net.DNSError
	return errors.As(err, &de) && de.IsNotFound && !de.IsTimeout && !de.IsTemporary
}

func TestDoHTXTJoinsStringsOfOneRecord(t *testing.T) {
	srv := dohServer(t, map[string]dohAnswer{"acme.example./TXT": {add: func(b *dnsmessage.Builder, q dnsmessage.Question) error {
		if err := b.TXTResource(rh("acme.example.", dnsmessage.TypeTXT),
			dnsmessage.TXTResource{TXT: []string{"v=spf1 include:amazonses.com", " ~all"}}); err != nil {
			return err
		}
		// A CNAME in the answer is skipped.
		if err := b.CNAMEResource(rh("acme.example.", dnsmessage.TypeCNAME),
			dnsmessage.CNAMEResource{CNAME: dnsmessage.MustNewName("other.example.")}); err != nil {
			return err
		}
		return b.TXTResource(rh("acme.example.", dnsmessage.TypeTXT), dnsmessage.TXTResource{TXT: []string{"google-site-verification=abc"}})
	}}})
	r := testResolver(t, srv)
	var logs bytes.Buffer
	r.log = slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	got, err := r.LookupTXT(t.Context(), "acme.example")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"v=spf1 include:amazonses.com ~all", "google-site-verification=abc"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("LookupTXT = %q, want %q", got, want)
	}
	// One debug line per query, without the answers.
	line := logs.String()
	if !strings.Contains(line, `"level":"DEBUG"`) || !strings.Contains(line, `"event":"dns.doh_query"`) ||
		!strings.Contains(line, `"dns_type":"TXT"`) || !strings.Contains(line, `"rcode":"Success"`) ||
		!strings.Contains(line, `"answer_count":2`) || strings.Contains(line, "spf1") || strings.Contains(line, "verification") {
		t.Fatalf("log = %s", line)
	}
}

func TestDoHCNAMEFollowsTheChain(t *testing.T) {
	srv := dohServer(t, map[string]dohAnswer{"tok._domainkey.acme.example./CNAME": {add: func(b *dnsmessage.Builder, q dnsmessage.Question) error {
		if err := b.CNAMEResource(rh("tok._domainkey.acme.example.", dnsmessage.TypeCNAME),
			dnsmessage.CNAMEResource{CNAME: dnsmessage.MustNewName("mid.example.")}); err != nil {
			return err
		}
		return b.CNAMEResource(rh("MID.example.", dnsmessage.TypeCNAME),
			dnsmessage.CNAMEResource{CNAME: dnsmessage.MustNewName("tok.dkim.amazonses.com.")})
	}}})
	got, err := testResolver(t, srv).LookupCNAME(t.Context(), "tok._domainkey.acme.example")
	if err != nil || got != "tok.dkim.amazonses.com." {
		t.Fatalf("LookupCNAME = %q, %v", got, err)
	}
	// A name with an answer but no CNAME record is not found.
	if _, err := testResolver(t, dohServer(t, map[string]dohAnswer{"plain.example./CNAME": {}})).
		LookupCNAME(t.Context(), "plain.example"); !isNotFound(err) {
		t.Fatalf("no CNAME: err = %v", err)
	}
}

func TestDoHMXByPreference(t *testing.T) {
	srv := dohServer(t, map[string]dohAnswer{"send.acme.example./MX": {add: func(b *dnsmessage.Builder, q dnsmessage.Question) error {
		if err := b.MXResource(rh("send.acme.example.", dnsmessage.TypeMX),
			dnsmessage.MXResource{Pref: 20, MX: dnsmessage.MustNewName("backup.example.")}); err != nil {
			return err
		}
		return b.MXResource(rh("send.acme.example.", dnsmessage.TypeMX),
			dnsmessage.MXResource{Pref: 10, MX: dnsmessage.MustNewName("feedback-smtp.eu-central-1.amazonses.com.")})
	}}})
	got, err := testResolver(t, srv).LookupMX(t.Context(), "send.acme.example")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Pref != 10 || got[0].Host != "feedback-smtp.eu-central-1.amazonses.com." ||
		got[1].Host != "backup.example." {
		t.Fatalf("LookupMX = %+v %+v", got[0], got[1])
	}
}

func TestDoHNXDOMAINAndNoAnswerAreNotFound(t *testing.T) {
	r := testResolver(t, dohServer(t, map[string]dohAnswer{"empty.example./TXT": {}, "empty.example./MX": {}}))
	ctx := t.Context()
	if _, err := r.LookupTXT(ctx, "missing.example"); !isNotFound(err) {
		t.Fatalf("NXDOMAIN TXT: err = %v", err)
	}
	if _, err := r.LookupCNAME(ctx, "missing.example"); !isNotFound(err) {
		t.Fatalf("NXDOMAIN CNAME: err = %v", err)
	}
	if _, err := r.LookupTXT(ctx, "empty.example"); !isNotFound(err) {
		t.Fatalf("no answer TXT: err = %v", err)
	}
	if _, err := r.LookupMX(ctx, "empty.example"); !isNotFound(err) {
		t.Fatalf("no answer MX: err = %v", err)
	}
	// What the record lookup makes of it: missing ("not set"), not a failed lookup.
	if missing, err := notFound(func() error { _, err := r.LookupMX(ctx, "missing.example"); return err }()); !missing || err != nil {
		t.Fatalf("notFound = %v, %v", missing, err)
	}
	recs, err := LookupRecords(ctx, r, "acme.example", "eu-central-1", []string{"tok1", "tok2", "tok3"})
	if err != nil {
		t.Fatal(err)
	}
	for _, rec := range recs {
		if rec.Status != RecordMissing {
			t.Fatalf("%s %s: status %q, want missing", rec.Type, rec.Name, rec.Status)
		}
	}
}

func TestDoHServfailIsALookupFailure(t *testing.T) {
	r := testResolver(t, dohServer(t, map[string]dohAnswer{"broken.example./TXT": {rcode: dnsmessage.RCodeServerFailure},
		"refused.example./TXT": {rcode: dnsmessage.RCodeRefused}}))
	_, err := r.LookupTXT(t.Context(), "broken.example")
	var de *net.DNSError
	if !errors.As(err, &de) || !de.IsTemporary || de.IsNotFound {
		t.Fatalf("SERVFAIL: err = %#v", err)
	}
	if missing, lerr := notFound(err); missing || lerr == nil {
		t.Fatalf("SERVFAIL counted as missing: %v %v", missing, lerr)
	}
	if _, err := r.LookupTXT(t.Context(), "refused.example"); err == nil || isNotFound(err) {
		t.Fatalf("REFUSED: err = %v", err)
	}
	if missing, lerr := notFound(func() error { _, err := r.LookupTXT(t.Context(), "refused.example"); return err }()); missing || lerr == nil {
		t.Fatalf("REFUSED counted as missing: %v %v", missing, lerr)
	}
}

func TestDoHTimeout(t *testing.T) {
	block := make(chan struct{})
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		select {
		case <-block:
		case <-req.Context().Done():
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(block) })
	r := testResolver(t, srv)
	r.timeout = 200 * time.Millisecond
	start := time.Now()
	_, err := r.LookupTXT(t.Context(), "slow.example")
	var de *net.DNSError
	if !errors.As(err, &de) || !de.IsTimeout || de.IsNotFound {
		t.Fatalf("timeout: err = %#v", err)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("the query took %v", d)
	}
	if missing, lerr := notFound(err); missing || lerr == nil {
		t.Fatalf("timeout counted as missing: %v %v", missing, lerr)
	}
}

func TestDoHRefusesRedirects(t *testing.T) {
	target := dohServer(t, map[string]dohAnswer{"acme.example./TXT": {add: func(b *dnsmessage.Builder, q dnsmessage.Question) error {
		return b.TXTResource(rh("acme.example.", dnsmessage.TypeTXT), dnsmessage.TXTResource{TXT: []string{"v=spf1 -all"}})
	}}})
	var hits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		hits.Add(1)
		http.Redirect(w, req, target.URL+"/dns-query", http.StatusTemporaryRedirect)
	}))
	t.Cleanup(srv.Close)
	r := testResolver(t, srv)
	_, err := r.LookupTXT(t.Context(), "acme.example")
	if err == nil || !errors.Is(err, errDoHRedirect) || isNotFound(err) {
		t.Fatalf("redirect: err = %v", err)
	}
	if n := hits.Load(); n != 1 {
		t.Fatalf("server hit %d times", n)
	}
}

func TestDoHBadAnswers(t *testing.T) {
	cases := map[string]http.HandlerFunc{
		"status": func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "no", http.StatusBadGateway) },
		"type": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>proxy error</html>"))
		},
		"too large": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", dnsMessageType)
			_, _ = w.Write(make([]byte, DoHMaxAnswer+1))
		},
		"garbage": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", dnsMessageType)
			_, _ = w.Write([]byte{1, 2, 3})
		},
	}
	for name, h := range cases {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewTLSServer(h)
			t.Cleanup(srv.Close)
			_, err := testResolver(t, srv).LookupTXT(t.Context(), "acme.example")
			if err == nil || isNotFound(err) {
				t.Fatalf("err = %v", err)
			}
			if missing, lerr := notFound(err); missing || lerr == nil {
				t.Fatalf("counted as missing: %v %v", missing, lerr)
			}
		})
	}
}

func TestParseDoHURL(t *testing.T) {
	for _, bad := range []string{"http://cloudflare-dns.com/dns-query", "cloudflare-dns.com/dns-query", "https://",
		"https://user:pw@dns.example/dns-query", "https://dns.example/dns-query#x", "://bad", "ftp://dns.example"} {
		if _, err := ParseDoHURL(bad); err == nil {
			t.Errorf("ParseDoHURL(%q) accepted", bad)
		}
	}
	if _, err := ParseDoHURL("https://cloudflare-dns.com/dns-query"); err != nil {
		t.Fatal(err)
	}
}

// Without a DoH URL the domain checks keep the system resolver.
func TestResolverFromURL(t *testing.T) {
	for _, raw := range []string{"", "  "} {
		res, err := ResolverFromURL(raw, nil)
		if err != nil || res != Resolver(net.DefaultResolver) {
			t.Fatalf("ResolverFromURL(%q) = %T, %v", raw, res, err)
		}
	}
	res, err := ResolverFromURL("https://cloudflare-dns.com/dns-query", nil)
	if err != nil {
		t.Fatal(err)
	}
	doh, ok := res.(*DoHResolver)
	if !ok || doh.Host() != "cloudflare-dns.com" {
		t.Fatalf("ResolverFromURL = %T", res)
	}
	if _, err := ResolverFromURL("http://cloudflare-dns.com/dns-query", nil); err == nil {
		t.Fatal("http accepted")
	}
}

// The production transport takes the proxy from the environment (HTTPS_PROXY, NO_PROXY).
func TestDoHTransportUsesTheEnvironmentProxy(t *testing.T) {
	tr := dohTransport()
	if tr.Proxy == nil {
		t.Fatal("no proxy function")
	}
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "https://cloudflare-dns.com/dns-query", nil)
	// http.ProxyFromEnvironment reads the environment once per process, so only check that it answers.
	if _, err := tr.Proxy(req); err != nil {
		t.Fatal(err)
	}
}

func TestDoHErrorsHideURL(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	addr := srv.URL
	tr := srv.Client().Transport
	srv.Close() // nothing listens any more: the request fails in the transport
	r, err := newDoHResolver(addr+"/dns-query/secret-token?key=hidden-key", nil, tr)
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.LookupTXT(t.Context(), "acme.example")
	if err == nil {
		t.Fatal("want an error from a closed server")
	}
	for _, s := range []string{"secret-token", "hidden-key", "/dns-query"} {
		if strings.Contains(err.Error(), s) {
			t.Fatalf("error leaks %q: %v", s, err)
		}
	}
}
