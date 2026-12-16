// Package certs obtains and renews the SMTP endpoint's certificate from an ACME CA (Let's Encrypt) with the DNS-01
// challenge, and serves it to every replica.
//
// The certificate covers Domain and the AltNames (e.g. an old and a new host name of the same endpoint). Only the leader
// obtains (Ensure, called from its loop); the certificate and its sealed key live in Postgres, so the
// other replica picks the same certificate up (Source). A certificate is renewed in the last third of its lifetime; a failed
// renewal keeps the current one and is retried on the next call.
package certs

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/acme"

	"github.com/kodbrew/openoutbox/internal/secretbox"
	"github.com/kodbrew/openoutbox/internal/store"
)

// LetsEncrypt is the production ACME directory.
const LetsEncrypt = "https://acme-v02.api.letsencrypt.org/directory"

// A certificate is renewed once it enters the last third of its lifetime (30 days before expiry for a 90-day
// certificate): a fixed margin would renew a short-lived certificate (Let's Encrypt is shortening lifetimes; test CAs
// issue days-long ones) on every check and run into rate limits.
func renewAt(certPEM []byte, notAfter time.Time) time.Time {
	block, _ := pem.Decode(certPEM)
	if block == nil {
		return notAfter.Add(-30 * 24 * time.Hour)
	}
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return notAfter.Add(-30 * 24 * time.Hour)
	}
	life := leaf.NotAfter.Sub(leaf.NotBefore)
	return leaf.NotAfter.Add(-life / 3)
}

// DNS publishes and removes the _acme-challenge TXT record.
type DNS interface {
	// Present creates the TXT record fqdn = value and returns a function that removes it.
	Present(ctx context.Context, fqdn, value string) (cleanup func(context.Context) error, err error)
}

type Store interface {
	AccountKey(ctx context.Context) ([]byte, error)
	SaveAccountKey(ctx context.Context, sealed []byte) error
	Cert(ctx context.Context, domain string) ([]byte, []byte, time.Time, error)
	SaveCert(ctx context.Context, domain string, certPEM, sealedKey []byte, notAfter time.Time) error
}

type Manager struct {
	Domain string // the primary name: the stored certificate's key and its common name
	// AltNames are further names on the same certificate. Adding one makes Ensure obtain a new certificate.
	AltNames   []string
	Store      Store
	Box        *secretbox.Box
	DNS        DNS
	Client     *acme.Client // DirectoryURL and HTTPClient set; Key is filled in from the stored account key
	Log        *slog.Logger
	Propagate  time.Duration // wait after publishing the TXT record before asking the CA to validate (default 20s)
	AuthzWait  time.Duration // limit for one validation (default 3 min)
	Now        func() time.Time
	ContactURI []string // optional mailto: contacts
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

// Names returns Domain and the AltNames, lower-case, without empty entries or repeats.
func (m *Manager) Names() []string {
	var out []string
	seen := map[string]bool{}
	for _, n := range append([]string{m.Domain}, m.AltNames...) {
		if n = strings.ToLower(strings.TrimSpace(n)); n != "" && !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	return out
}

// covers reports whether the certificate's leaf lists every one of names.
func covers(certPEM []byte, names []string) bool {
	block, _ := pem.Decode(certPEM)
	if block == nil {
		return false
	}
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return false
	}
	for _, n := range names {
		if !slices.Contains(leaf.DNSNames, n) {
			return false
		}
	}
	return true
}

// Ensure obtains a certificate when none is stored, the stored one is in the last third of its lifetime, or it does
// not cover every configured name.
func (m *Manager) Ensure(ctx context.Context) error {
	names := m.Names()
	certPEM, _, notAfter, err := m.Store.Cert(ctx, m.Domain)
	if err == nil && m.now().Before(renewAt(certPEM, notAfter)) && covers(certPEM, names) {
		return nil
	}
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	m.Log.Info("obtaining smtp certificate", slog.String("domain", m.Domain), slog.String("names", strings.Join(names, ",")),
		slog.String("event", "cert.obtain"))
	certPEM, keyDER, notAfter, err := m.obtain(ctx)
	if err != nil {
		m.Log.Error("smtp certificate not obtained", slog.Any("err", err), slog.String("domain", m.Domain), slog.String("event", "cert.obtain_failed"))
		return err
	}
	if err := m.Store.SaveCert(ctx, m.Domain, certPEM, m.Box.Seal(keyDER), notAfter); err != nil {
		return err
	}
	m.Log.Info("smtp certificate stored", slog.String("domain", m.Domain), slog.Time("not_after", notAfter), slog.String("event", "cert.stored"))
	return nil
}

func (m *Manager) accountKey(ctx context.Context) (crypto.Signer, error) {
	sealed, err := m.Store.AccountKey(ctx)
	if errors.Is(err, store.ErrNotFound) {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return nil, err
		}
		der, err := x509.MarshalECPrivateKey(k)
		if err != nil {
			return nil, err
		}
		if err := m.Store.SaveAccountKey(ctx, m.Box.Seal(der)); err != nil {
			return nil, err
		}
		if sealed, err = m.Store.AccountKey(ctx); err != nil { // a concurrent replica may have stored first
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	der, err := m.Box.Open(sealed)
	if err != nil {
		return nil, err
	}
	return x509.ParseECPrivateKey(der)
}

func (m *Manager) obtain(ctx context.Context) ([]byte, []byte, time.Time, error) {
	key, err := m.accountKey(ctx)
	if err != nil {
		return nil, nil, time.Time{}, fmt.Errorf("account key: %w", err)
	}
	c := m.Client
	c.Key = key
	if _, err := c.Register(ctx, &acme.Account{Contact: m.ContactURI}, acme.AcceptTOS); err != nil && !errors.Is(err, acme.ErrAccountAlreadyExists) {
		return nil, nil, time.Time{}, fmt.Errorf("register: %w", err)
	}
	names := m.Names()
	order, err := c.AuthorizeOrder(ctx, acme.DomainIDs(names...))
	if err != nil {
		return nil, nil, time.Time{}, fmt.Errorf("order: %w", err)
	}
	for _, u := range order.AuthzURLs {
		if err := m.authorize(ctx, c, u); err != nil {
			return nil, nil, time.Time{}, err
		}
	}
	if order, err = c.WaitOrder(ctx, order.URI); err != nil {
		return nil, nil, time.Time{}, fmt.Errorf("wait order: %w", err)
	}
	certKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, time.Time{}, err
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: m.Domain}, DNSNames: names,
	}, certKey)
	if err != nil {
		return nil, nil, time.Time{}, err
	}
	ders, _, err := c.CreateOrderCert(ctx, order.FinalizeURL, csr, true)
	if err != nil {
		return nil, nil, time.Time{}, fmt.Errorf("finalize: %w", err)
	}
	leaf, err := x509.ParseCertificate(ders[0])
	if err != nil {
		return nil, nil, time.Time{}, err
	}
	var chain []byte
	for _, d := range ders {
		chain = append(chain, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: d})...)
	}
	keyDER, err := x509.MarshalECPrivateKey(certKey)
	if err != nil {
		return nil, nil, time.Time{}, err
	}
	return chain, keyDER, leaf.NotAfter, nil
}

func (m *Manager) authorize(ctx context.Context, c *acme.Client, authzURL string) error {
	z, err := c.GetAuthorization(ctx, authzURL)
	if err != nil {
		return fmt.Errorf("authorization: %w", err)
	}
	if z.Status == acme.StatusValid {
		return nil
	}
	var chal *acme.Challenge
	for _, ch := range z.Challenges {
		if ch.Type == "dns-01" {
			chal = ch
		}
	}
	if chal == nil {
		return errors.New("no dns-01 challenge offered")
	}
	value, err := c.DNS01ChallengeRecord(chal.Token)
	if err != nil {
		return err
	}
	fqdn := "_acme-challenge." + z.Identifier.Value
	cleanup, err := m.DNS.Present(ctx, fqdn, value)
	if err != nil {
		return fmt.Errorf("dns present: %w", err)
	}
	defer func() {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if err := cleanup(cctx); err != nil {
			m.Log.Warn("acme challenge record not removed", slog.Any("err", err), slog.String("event", "cert.cleanup_failed"))
		}
	}()
	wait := m.Propagate
	if wait == 0 {
		wait = 20 * time.Second
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(wait):
	}
	if _, err := c.Accept(ctx, chal); err != nil {
		return fmt.Errorf("accept: %w", err)
	}
	limit := m.AuthzWait
	if limit == 0 {
		limit = 3 * time.Minute
	}
	wctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	if _, err := c.WaitAuthorization(wctx, z.URI); err != nil {
		return fmt.Errorf("validation: %w", err)
	}
	return nil
}

// Source serves the stored certificate to the TLS stack, reloading it from Postgres at most once a minute. Until a
// certificate exists, a handshake fails (the SMTP client retries later).
type Source struct {
	Domain string
	Store  Store
	Box    *secretbox.Box

	mu       sync.Mutex
	cert     *tls.Certificate
	notAfter time.Time
	checked  time.Time
}

func (s *Source) reload(ctx context.Context) error {
	certPEM, sealed, notAfter, err := s.Store.Cert(ctx, s.Domain)
	if err != nil {
		return err
	}
	if s.cert != nil && notAfter.Equal(s.notAfter) {
		return nil
	}
	keyDER, err := s.Box.Open(sealed)
	if err != nil {
		return err
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	c, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return err
	}
	s.cert, s.notAfter = &c, notAfter
	return nil
}

// GetCertificate implements tls.Config.GetCertificate.
func (s *Source) GetCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cert == nil || time.Since(s.checked) > time.Minute {
		s.checked = time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := s.reload(ctx)
		cancel()
		if err != nil && s.cert == nil {
			return nil, fmt.Errorf("smtp certificate not available yet: %w", err)
		}
	}
	return s.cert, nil
}
