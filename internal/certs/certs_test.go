package certs_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/network"
	"github.com/testcontainers/testcontainers-go/wait"
	"golang.org/x/crypto/acme"

	"github.com/kodbrew/openoutbox/internal/certs"
	"github.com/kodbrew/openoutbox/internal/secretbox"
	"github.com/kodbrew/openoutbox/internal/store"
	"github.com/kodbrew/openoutbox/internal/testdb"
)

const (
	pebbleImage       = "ghcr.io/letsencrypt/pebble:2.8.0@sha256:d9080f68f6cb6af8d82134ab26de0aaaf312ac9cba42aecc6d3aede6cb63007b"
	challtestsrvImage = "ghcr.io/letsencrypt/pebble-challtestsrv:2.8.0@sha256:c6ea5f6193517b3c7a02431b928234caf9db29a7a8abca4c0b337403468b650d"
	domain            = "smtp.example.com"
)

// challDNS publishes TXT records through challtestsrv's management API (the DNS server Pebble asks).
type challDNS struct {
	api   string
	added []string
}

func (c *challDNS) post(ctx context.Context, path string, body any) error {
	b, _ := json.Marshal(body)
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, c.api+path, bytes.NewReader(b))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("challtestsrv %s: %d", path, res.StatusCode)
	}
	return nil
}

func (c *challDNS) Present(ctx context.Context, fqdn, value string) (func(context.Context) error, error) {
	if err := c.post(ctx, "/set-txt", map[string]string{"host": fqdn + ".", "value": value}); err != nil {
		return nil, err
	}
	c.added = append(c.added, fqdn)
	return func(ctx context.Context) error {
		return c.post(ctx, "/clear-txt", map[string]string{"host": fqdn + "."})
	}, nil
}

func startACME(t *testing.T) (dir string, roots *x509.CertPool, dns *challDNS) {
	t.Helper()
	if testing.Short() {
		t.Skip("starts Pebble and challtestsrv containers")
	}
	ctx := context.Background()
	nw, err := network.New(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = nw.Remove(context.Background()) })
	chall, err := testcontainers.Run(ctx, challtestsrvImage,
		network.WithNetwork([]string{"challtestsrv"}, nw),
		testcontainers.WithCmd("-defaultIPv6", "", "-defaultIPv4", "127.0.0.1", "-http01", "", "-https01", "", "-tlsalpn01", "", "-doh", ""),
		testcontainers.WithExposedPorts("8055/tcp"),
		testcontainers.WithWaitStrategy(wait.ForListeningPort("8055/tcp")),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = chall.Terminate(context.Background()) })
	pebble, err := testcontainers.Run(ctx, pebbleImage,
		network.WithNetwork([]string{"pebble"}, nw),
		testcontainers.WithEnv(map[string]string{"PEBBLE_VA_NOSLEEP": "1", "PEBBLE_WFE_NONCEREJECT": "0"}),
		testcontainers.WithCmd("-config", "test/config/pebble-config.json", "-dnsserver", "challtestsrv:8053"),
		testcontainers.WithExposedPorts("14000/tcp"),
		testcontainers.WithWaitStrategy(wait.ForLog("ACME directory available")),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pebble.Terminate(context.Background()) })
	// Trust Pebble's own test CA (shipped in the image) instead of skipping verification.
	rc, err := pebble.CopyFileFromContainer(ctx, "/test/certs/pebble.minica.pem")
	if err != nil {
		t.Fatal(err)
	}
	pemBytes, _ := io.ReadAll(rc)
	rc.Close()
	roots = x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pemBytes) {
		t.Fatal("pebble test CA not parsed")
	}
	ch, _ := chall.Host(ctx)
	cp, _ := chall.MappedPort(ctx, "8055/tcp")
	ph, _ := pebble.Host(ctx)
	pp, _ := pebble.MappedPort(ctx, "14000/tcp")
	return fmt.Sprintf("https://%s:%s/dir", ph, pp.Port()), roots, &challDNS{api: fmt.Sprintf("http://%s:%s", ch, cp.Port())}
}

func TestObtainServeAndRenew(t *testing.T) {
	dir, roots, dns := startACME(t)
	ctx := context.Background()
	st := store.New(testdb.New(t), []byte("test-pepper-test-pepper-test-pep"))
	box, err := secretbox.New([]byte("test-pepper-test-pepper-test-pep"), "acme")
	if err != nil {
		t.Fatal(err)
	}
	// Pebble's certificate is for 127.0.0.1, but on the self-hosted CI runner the Docker host is reached at another
	// address (the Docker bridge). Verify the chain against Pebble's test CA, skip only the address check (test-only client).
	pebbleClient := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: true, // replaced by VerifyConnection below: chain verified, host name not
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return errors.New("no peer certificate")
			}
			inter := x509.NewCertPool()
			for _, c := range cs.PeerCertificates[1:] {
				inter.AddCert(c)
			}
			_, err := cs.PeerCertificates[0].Verify(x509.VerifyOptions{Roots: roots, Intermediates: inter})
			return err
		},
	}}}
	now := time.Now()
	m := &certs.Manager{
		Domain: domain, Store: st, Box: box, DNS: dns, Log: slog.New(slog.NewJSONHandler(io.Discard, nil)),
		Client: &acme.Client{DirectoryURL: dir, HTTPClient: pebbleClient}, Propagate: time.Millisecond,
		Now: func() time.Time { return now },
	}
	if err := m.Ensure(ctx); err != nil {
		t.Fatalf("obtain: %v", err)
	}
	src := &certs.Source{Domain: domain, Store: st, Box: box}
	c, err := src.GetCertificate(nil)
	if err != nil || c.Leaf == nil || c.Leaf.DNSNames[0] != domain {
		t.Fatalf("served certificate = %+v, %v", c, err)
	}
	if len(dns.added) != 1 || dns.added[0] != "_acme-challenge."+domain {
		t.Fatalf("dns records = %v", dns.added)
	}
	first := c.Leaf.SerialNumber

	// Not due: nothing happens.
	if err := m.Ensure(ctx); err != nil || len(dns.added) != 1 {
		t.Fatalf("second Ensure obtained again (%d records): %v", len(dns.added), err)
	}
	// In the last third of its lifetime (whatever the CA's lifetime is): renewed with the same stored account.
	life := c.Leaf.NotAfter.Sub(c.Leaf.NotBefore)
	now = c.Leaf.NotAfter.Add(-life / 4)
	if err := m.Ensure(ctx); err != nil {
		t.Fatalf("renew: %v", err)
	}
	src2 := &certs.Source{Domain: domain, Store: st, Box: box}
	c2, err := src2.GetCertificate(nil)
	if err != nil || c2.Leaf.SerialNumber.Cmp(first) == 0 {
		t.Fatalf("renewed certificate not served: %v", err)
	}
}

func TestSourceWithoutCertificate(t *testing.T) {
	st := store.New(testdb.New(t), []byte("test-pepper-test-pepper-test-pep"))
	box, _ := secretbox.New([]byte("test-pepper-test-pepper-test-pep"), "acme")
	src := &certs.Source{Domain: domain, Store: st, Box: box}
	if _, err := src.GetCertificate(nil); err == nil {
		t.Fatal("a certificate was served before one existed")
	}
}

// A name added to AltNames (an endpoint answering under an old and a new host name) makes Ensure obtain a certificate
// for every name at once, although the current one is not due; every replica then serves it.
func TestAltNamesAreOnTheCertificate(t *testing.T) {
	dir, roots, dns := startACME(t)
	ctx := context.Background()
	st := store.New(testdb.New(t), []byte("test-pepper-test-pepper-test-pep"))
	box, err := secretbox.New([]byte("test-pepper-test-pepper-test-pep"), "acme")
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: true, // chain verified below, host name not (see TestObtainServeAndRenew)
		VerifyConnection: func(cs tls.ConnectionState) error {
			_, err := cs.PeerCertificates[0].Verify(x509.VerifyOptions{Roots: roots})
			return err
		},
	}}}
	m := &certs.Manager{
		Domain: domain, Store: st, Box: box, DNS: dns, Log: slog.New(slog.NewJSONHandler(io.Discard, nil)),
		Client: &acme.Client{DirectoryURL: dir, HTTPClient: client}, Propagate: time.Millisecond,
	}
	if err := m.Ensure(ctx); err != nil {
		t.Fatalf("obtain: %v", err)
	}
	m.AltNames = []string{" Old-SMTP.example.com ", domain, ""}
	if got := m.Names(); len(got) != 2 || got[0] != domain || got[1] != "old-smtp.example.com" {
		t.Fatalf("Names = %v", got)
	}
	if err := m.Ensure(ctx); err != nil {
		t.Fatalf("obtain with alt names: %v", err)
	}
	c, err := (&certs.Source{Domain: domain, Store: st, Box: box}).GetCertificate(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{domain, "old-smtp.example.com"} {
		if err := c.Leaf.VerifyHostname(host); err != nil {
			t.Errorf("certificate does not cover %s: %v", host, err)
		}
	}
	n := len(dns.added)
	if err := m.Ensure(ctx); err != nil || len(dns.added) != n {
		t.Fatalf("covered and not due, but obtained again: %v", err)
	}
}
