// Package policy decides whether an application may send from an address.
package policy

import (
	"errors"
	"net/mail"
	"strings"
)

var (
	ErrInvalidAddress   = errors.New("policy: invalid address")
	ErrSenderNotAllowed = errors.New("policy: sender not allowed")
	ErrSenderReserved   = errors.New("policy: sender reserved for another application")
	ErrDomainNotReady   = errors.New("policy: sender domain not ready")
)

// Rule allows one exact address or every address of one domain (not its subdomains). Exactly one field is set.
type Rule struct {
	Address string
	Domain  string
}

// String returns the rule in the form ParseRule reads.
func (r Rule) String() string {
	if r.Domain != "" {
		return "*@" + r.Domain
	}
	return r.Address
}

// NormalizeAddress returns the bare address in lower case, or ErrInvalidAddress. A display name, angle brackets,
// whitespace or control characters are refused: the caller passes the display name separately.
func NormalizeAddress(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" || strings.ContainsAny(s, " <>\"\r\n\t") {
		return "", ErrInvalidAddress
	}
	a, err := mail.ParseAddress(s)
	if err != nil || a.Name != "" || a.Address != s {
		return "", ErrInvalidAddress
	}
	local, domain, ok := strings.Cut(s, "@")
	if !ok || local == "" || !validDomain(domain) {
		return "", ErrInvalidAddress
	}
	return s, nil
}

func validDomain(d string) bool {
	if len(d) > 253 || !strings.Contains(d, ".") {
		return false
	}
	for _, label := range strings.Split(d, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

// ParseRule reads "local@domain" or "*@domain".
func ParseRule(s string) (Rule, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if d, ok := strings.CutPrefix(s, "*@"); ok {
		if !validDomain(d) {
			return Rule{}, ErrInvalidAddress
		}
		return Rule{Domain: d}, nil
	}
	a, err := NormalizeAddress(s)
	if err != nil {
		return Rule{}, err
	}
	return Rule{Address: a}, nil
}

// DomainOf returns the lower-case domain of an address, or "" when it has none.
func DomainOf(addr string) string {
	_, d, ok := strings.Cut(strings.ToLower(strings.TrimSpace(addr)), "@")
	if !ok || !validDomain(d) {
		return ""
	}
	return d
}

// Sender is one application's sending policy.
type Sender struct {
	App      string            // application slug the policy belongs to
	Rules    []Rule            // allowed senders
	Reserved map[string]string // address → owning application; nobody else may send from it
	Ready    func(domain string) bool
}

// Check returns nil when App may send from addr.
func (p Sender) Check(addr string) error {
	a, err := NormalizeAddress(addr)
	if err != nil {
		return err
	}
	if owner, ok := p.Reserved[a]; ok && owner != p.App {
		return ErrSenderReserved
	}
	domain := DomainOf(a)
	allowed := false
	for _, r := range p.Rules {
		if r.Address == a || (r.Domain != "" && r.Domain == domain) {
			allowed = true
			break
		}
	}
	if !allowed {
		return ErrSenderNotAllowed
	}
	if p.Ready == nil || !p.Ready(domain) {
		return ErrDomainNotReady
	}
	return nil
}
