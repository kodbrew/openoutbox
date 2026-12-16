package smtpsrv

import (
	"crypto/tls"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/emersion/go-smtp"
)

// Limits of the submission endpoint.
const (
	MaxMessageBytes = 10 << 20 // application submission (the message is parsed and rebuilt)
	// RelayMaxBytes is the SIZE the server announces: SES takes 40 MB after encoding; the margin covers what SES adds.
	RelayMaxBytes = 35 << 20
	MaxRecipients = 50 // SES's per-message limit; go-smtp answers 452 4.5.3 past it, the client sends the rest later
	// RelayMaxRcpts is the default recipients per relay transaction (Backend.RelayMaxRcpts).
	RelayMaxRcpts = 10
	// RelaySendTimeout bounds the SES call inside DATA (a 35 MB upload). It must stay well below the client's wait for
	// the DATA reply: a relaying MTA waits 10 minutes by default (RFC 5321 §4.5.3.2.6), checked in a test.
	RelaySendTimeout = 3 * time.Minute
)

// CertReloader serves a certificate pair from files and reloads it when a file changes (checked at most once a
// minute), so a renewed certificate (ACME, F3) is picked up without a restart.
type CertReloader struct {
	certFile, keyFile string
	mu                sync.Mutex
	cert              *tls.Certificate
	modCert, modKey   time.Time
	checked           time.Time
}

func NewCertReloader(certFile, keyFile string) (*CertReloader, error) {
	r := &CertReloader{certFile: certFile, keyFile: keyFile}
	if err := r.load(); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *CertReloader) load() error {
	ci, err := os.Stat(r.certFile)
	if err != nil {
		return err
	}
	ki, err := os.Stat(r.keyFile)
	if err != nil {
		return err
	}
	if r.cert != nil && ci.ModTime().Equal(r.modCert) && ki.ModTime().Equal(r.modKey) {
		return nil
	}
	c, err := tls.LoadX509KeyPair(r.certFile, r.keyFile)
	if err != nil {
		return fmt.Errorf("smtp certificate: %w", err)
	}
	r.cert, r.modCert, r.modKey = &c, ci.ModTime(), ki.ModTime()
	return nil
}

// GetCertificate implements tls.Config.GetCertificate. A failed reload keeps serving the previous certificate.
func (r *CertReloader) GetCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if time.Since(r.checked) > time.Minute {
		r.checked = time.Now()
		_ = r.load()
	}
	return r.cert, nil
}

// NewServer returns the submission server. domain is the name in the greeting and the certificate
// (OPENOUTBOX_SMTP_DOMAIN); getCert serves it (CertReloader for files, certs.Source for the ACME certificate).
func NewServer(addr, domain string, b *Backend, getCert func(*tls.ClientHelloInfo) (*tls.Certificate, error)) *smtp.Server {
	s := smtp.NewServer(b)
	s.Addr = addr
	s.Domain = domain
	s.MaxMessageBytes = RelayMaxBytes // application sessions are held to MaxMessageBytes in Data
	s.MaxRecipients = MaxRecipients
	s.ReadTimeout = 60 * time.Second
	s.WriteTimeout = 60 * time.Second
	s.AllowInsecureAuth = false // AUTH only after STARTTLS
	s.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: getCert}
	return s
}
