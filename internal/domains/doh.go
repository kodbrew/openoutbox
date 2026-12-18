package domains

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/kodbrew/openoutbox/internal/obs"
)

// DoH limits: one query (connection, TLS, answer) takes at most DoHTimeout, and an answer larger than DoHMaxAnswer
// bytes is refused (a DNS message is at most 65535 bytes).
const (
	DoHTimeout   = 5 * time.Second
	DoHMaxAnswer = 65535
)

const dnsMessageType = "application/dns-message"

// errDoHRedirect: a DoH server's redirect is never followed.
var errDoHRedirect = errors.New("doh: the server answered with a redirect, which is not followed")

// DoHResolver is a Resolver that asks a DNS-over-HTTPS server (RFC 8484, POST with application/dns-message). It is
// for hosts without direct DNS to the internet: the request goes through HTTPS_PROXY (NO_PROXY honoured) like every
// other outgoing call. A missing name (NXDOMAIN) or a name without a record of the type is a *net.DNSError with
// IsNotFound, as from net.Resolver, so the record shows as missing; SERVFAIL and a timeout are temporary
// *net.DNSErrors, and every other failure is a plain error, so the record's status is kept.
type DoHResolver struct {
	url     string
	host    string
	client  *http.Client
	log     *slog.Logger
	timeout time.Duration // per query
}

// ParseDoHURL checks a DoH server URL: absolute, https, with a host and without user info.
func ParseDoHURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, errors.New("is not a valid URL")
	}
	switch {
	case u.Scheme == "":
		return nil, errors.New("must be an absolute https URL")
	case u.Scheme != "https":
		return nil, fmt.Errorf("must use https, not %s", u.Scheme)
	}
	if u.Host == "" || u.Hostname() == "" {
		return nil, errors.New("has no host")
	}
	if u.User != nil {
		return nil, errors.New("must not carry a user name or password")
	}
	if u.Fragment != "" {
		return nil, errors.New("must not have a fragment")
	}
	return u, nil
}

// NewDoHResolver returns a DoHResolver for the server at rawURL (see ParseDoHURL), with its own transport: the proxy
// from the environment, the outgoing-call telemetry of obs.Transport, no redirects and DoHTimeout per query.
func NewDoHResolver(rawURL string, log *slog.Logger) (*DoHResolver, error) {
	return newDoHResolver(rawURL, log, dohTransport())
}

// dohTransport is the DoH resolver's own transport (not http.DefaultTransport, whose settings anything may change).
func dohTransport() *http.Transport {
	return &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: DoHTimeout, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          4,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   DoHTimeout,
		ResponseHeaderTimeout: DoHTimeout,
	}
}

func newDoHResolver(rawURL string, log *slog.Logger, base http.RoundTripper) (*DoHResolver, error) {
	u, err := ParseDoHURL(rawURL)
	if err != nil {
		return nil, err
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &DoHResolver{
		url:     u.String(),
		host:    strings.ToLower(u.Hostname()),
		log:     log,
		timeout: DoHTimeout,
		client: &http.Client{
			Transport: obs.Transport(base),
			Timeout:   DoHTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return errDoHRedirect
			},
		},
	}, nil
}

// ResolverFromURL is the resolver of the domain checks: a DoHResolver for rawURL, or net.DefaultResolver (the
// system's resolver, as before) when rawURL is empty.
func ResolverFromURL(rawURL string, log *slog.Logger) (Resolver, error) {
	if strings.TrimSpace(rawURL) == "" {
		return net.DefaultResolver, nil
	}
	return NewDoHResolver(rawURL, log)
}

// Host is the DoH server's host name (for the start line; the URL's path can identify an account).
func (r *DoHResolver) Host() string { return r.host }

// LookupTXT returns the TXT records of name, the strings of one record joined (as net.Resolver does).
func (r *DoHResolver) LookupTXT(ctx context.Context, name string) ([]string, error) {
	var txts []string
	err := r.query(ctx, name, dnsmessage.TypeTXT, func(p *dnsmessage.Parser, _ dnsmessage.ResourceHeader) error {
		rec, err := p.TXTResource()
		if err != nil {
			return err
		}
		txts = append(txts, strings.Join(rec.TXT, ""))
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(txts) == 0 {
		return nil, r.notFound(name)
	}
	return txts, nil
}

// LookupMX returns the MX records of name by preference, the hosts with a trailing dot (as net.Resolver does).
func (r *DoHResolver) LookupMX(ctx context.Context, name string) ([]*net.MX, error) {
	var mxs []*net.MX
	err := r.query(ctx, name, dnsmessage.TypeMX, func(p *dnsmessage.Parser, _ dnsmessage.ResourceHeader) error {
		rec, err := p.MXResource()
		if err != nil {
			return err
		}
		mxs = append(mxs, &net.MX{Host: rec.MX.String(), Pref: rec.Pref})
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(mxs) == 0 {
		return nil, r.notFound(name)
	}
	sort.SliceStable(mxs, func(i, j int) bool { return mxs[i].Pref < mxs[j].Pref })
	return mxs, nil
}

// LookupCNAME returns the canonical name of host: the end of the CNAME chain in the answer, with a trailing dot. A
// host without a CNAME record is not found.
func (r *DoHResolver) LookupCNAME(ctx context.Context, host string) (string, error) {
	targets := map[string]string{} // owner → target, lower case
	err := r.query(ctx, host, dnsmessage.TypeCNAME, func(p *dnsmessage.Parser, h dnsmessage.ResourceHeader) error {
		rec, err := p.CNAMEResource()
		if err != nil {
			return err
		}
		targets[strings.ToLower(h.Name.String())] = rec.CNAME.String()
		return nil
	})
	if err != nil {
		return "", err
	}
	cur := fqdn(host)
	for range len(targets) {
		next, ok := targets[strings.ToLower(cur)]
		if !ok {
			break
		}
		cur = next
	}
	if strings.EqualFold(cur, fqdn(host)) {
		return "", r.notFound(host)
	}
	return cur, nil
}

func fqdn(name string) string {
	if strings.HasSuffix(name, ".") {
		return name
	}
	return name + "."
}

func (r *DoHResolver) notFound(name string) error {
	return &net.DNSError{Err: "no such host", Name: name, Server: r.host, IsNotFound: true}
}

// query sends one question and calls each for every answer of type qtype. NXDOMAIN is not found; SERVFAIL and a
// timeout are temporary; other answer codes and every HTTP or format problem are plain errors.
func (r *DoHResolver) query(ctx context.Context, name string, qtype dnsmessage.Type,
	each func(*dnsmessage.Parser, dnsmessage.ResourceHeader) error) (err error) {
	start := time.Now()
	rcode, answers := "", 0
	defer func() {
		attrs := []any{slog.String("event", "dns.doh_query"), slog.String("dns_type", typeName(qtype)),
			slog.String("rcode", rcode), slog.Int("answer_count", answers),
			slog.Float64("duration_ms", float64(time.Since(start))/float64(time.Millisecond))}
		if err != nil {
			attrs = append(attrs, obs.Err(err))
		}
		// Debug only: the answers themselves are never logged.
		r.log.DebugContext(ctx, "dns over https query", attrs...)
	}()

	qname, err := dnsmessage.NewName(fqdn(name))
	if err != nil {
		return fmt.Errorf("doh: lookup %s: %w", name, err)
	}
	// RFC 8484 §4.1: ID 0, for HTTP caches.
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{RecursionDesired: true})
	if err := b.StartQuestions(); err != nil {
		return err
	}
	if err := b.Question(dnsmessage.Question{Name: qname, Type: qtype, Class: dnsmessage.ClassINET}); err != nil {
		return err
	}
	msg, err := b.Finish()
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.url, bytes.NewReader(msg))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", dnsMessageType)
	req.Header.Set("Accept", dnsMessageType)
	resp, err := r.client.Do(req)
	if err != nil {
		return r.transportErr(ctx, name, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, DoHMaxAnswer))
		return fmt.Errorf("doh: lookup %s on %s: HTTP status %d", name, r.host, resp.StatusCode)
	}
	if mt, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); mt != dnsMessageType {
		return fmt.Errorf("doh: lookup %s on %s: answer is %q, not %s", name, r.host, mt, dnsMessageType)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, DoHMaxAnswer+1))
	if err != nil {
		return r.transportErr(ctx, name, err)
	}
	if len(body) > DoHMaxAnswer {
		return fmt.Errorf("doh: lookup %s on %s: answer larger than %d bytes", name, r.host, DoHMaxAnswer)
	}

	var p dnsmessage.Parser
	h, err := p.Start(body)
	if err != nil {
		return fmt.Errorf("doh: lookup %s on %s: bad answer: %w", name, r.host, err)
	}
	rcode = strings.TrimPrefix(h.RCode.String(), "RCode")
	switch {
	case !h.Response || h.ID != 0:
		return fmt.Errorf("doh: lookup %s on %s: the answer does not match the query", name, r.host)
	case h.RCode == dnsmessage.RCodeNameError:
		return r.notFound(name)
	case h.RCode == dnsmessage.RCodeServerFailure:
		return &net.DNSError{Err: "server misbehaving", Name: name, Server: r.host, IsTemporary: true}
	case h.RCode != dnsmessage.RCodeSuccess:
		return fmt.Errorf("doh: lookup %s on %s: answer code %s", name, r.host, rcode)
	}
	if err := p.SkipAllQuestions(); err != nil {
		return fmt.Errorf("doh: lookup %s on %s: bad answer: %w", name, r.host, err)
	}
	for {
		ah, err := p.AnswerHeader()
		if errors.Is(err, dnsmessage.ErrSectionDone) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("doh: lookup %s on %s: bad answer: %w", name, r.host, err)
		}
		if ah.Type != qtype || ah.Class != dnsmessage.ClassINET {
			if err := p.SkipAnswer(); err != nil {
				return fmt.Errorf("doh: lookup %s on %s: bad answer: %w", name, r.host, err)
			}
			continue
		}
		if err := each(&p, ah); err != nil {
			return fmt.Errorf("doh: lookup %s on %s: bad answer: %w", name, r.host, err)
		}
		answers++
	}
}

// transportErr: a timeout (the query's own or the caller's deadline) is a temporary *net.DNSError; anything else,
// such as a refused redirect or a cancelled request, stays a plain error.
func (r *DoHResolver) transportErr(ctx context.Context, name string, err error) error {
	// A *url.Error carries the whole DoH URL, which may hold a provider token in its path or
	// query; keep only the cause, so errors and logs name the host alone.
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	var ne net.Error
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) ||
		(errors.As(err, &ne) && ne.Timeout()) {
		return &net.DNSError{Err: "i/o timeout", Name: name, Server: r.host, IsTimeout: true, IsTemporary: true,
			UnwrapErr: err}
	}
	return fmt.Errorf("doh: lookup %s on %s: %w", name, r.host, err)
}

func typeName(t dnsmessage.Type) string { return strings.TrimPrefix(t.String(), "Type") }
