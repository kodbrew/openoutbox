// Package policy decides whether an application may send from an address.
package policy

import (
	"cmp"
	"errors"
	"net/mail"
	"slices"
	"strings"
)

var (
	ErrInvalidAddress    = errors.New("policy: invalid address")
	ErrSenderNotAllowed  = errors.New("policy: sender not allowed")
	ErrSenderReserved    = errors.New("policy: sender reserved for another application")
	ErrDomainNotReady    = errors.New("policy: sender domain not ready")
	ErrReplyToNotAllowed = errors.New("policy: reply-to not allowed")
	// ErrPriorityNotAllowed: the sender rule that decides for the From address does not allow the message's priority.
	ErrPriorityNotAllowed = errors.New("policy: priority not allowed for this sender")
)

// Priorities: 1 critical, 2 transactional, 3 bulk.
var Priorities = []int{1, 2, 3}

// NormalizePriorities returns the priorities sorted and without duplicates, or ErrInvalidPriorities when the list is
// empty or holds a value that is not a priority.
func NormalizePriorities(in []int) ([]int, error) {
	out := []int{}
	for _, p := range in {
		if !slices.Contains(Priorities, p) {
			return nil, ErrInvalidPriorities
		}
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return nil, ErrInvalidPriorities
	}
	slices.Sort(out)
	return out, nil
}

// ErrInvalidPriorities: a rule's priorities are one to three of 1, 2 and 3.
var ErrInvalidPriorities = errors.New("policy: a rule allows one or more of the priorities 1, 2 and 3")

// Reply-To modes: which Reply-To addresses an application may set.
const (
	ReplyToAny           = "any"            // any address
	ReplyToSenderDomains = "sender_domains" // addresses on the domains of its sender rules
	ReplyToDomains       = "domains"        // addresses on its own list of domains
	ReplyToNone          = "none"           // no Reply-To
)

// ReplyToModes are the modes in the order the panel offers them.
var ReplyToModes = []string{ReplyToSenderDomains, ReplyToDomains, ReplyToNone, ReplyToAny}

// MaxReplyToDomains bounds an application's list of Reply-To domains.
const MaxReplyToDomains = 50

// NormalizeDomains returns the domains in lower case, without duplicates, or ErrInvalidAddress for one that is not a
// valid domain name.
func NormalizeDomains(in []string) ([]string, error) {
	out := []string{}
	for _, d := range in {
		d = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(d)), ".")
		if !validDomain(d) {
			return nil, ErrInvalidAddress
		}
		if !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	return out, nil
}

// Rule allows one exact address (Address), every address of one domain (Domain; not its subdomains), or the addresses
// of one domain whose local part starts with Prefix (Domain and Prefix). Address is set alone, or Domain is.
// Priorities are the priorities mail from those addresses may use; empty allows every priority.
type Rule struct {
	Address    string
	Domain     string
	Prefix     string
	Priorities []int
}

// AllowsPriority reports whether mail matched by the rule may use priority p.
func (r Rule) AllowsPriority(p int) bool {
	return len(r.Priorities) == 0 || slices.Contains(r.Priorities, p)
}

// specificity orders the rules matching one address: an exact address first, then the prefix rule with the longest
// prefix, the domain rule last (its prefix is empty).
func (r Rule) specificity() int {
	if r.Domain == "" {
		return 1 << 10
	}
	return len(r.Prefix)
}

// String returns the rule in the form ParseRule reads.
func (r Rule) String() string {
	if r.Domain != "" {
		return r.Prefix + "*@" + r.Domain
	}
	return r.Address
}

// RuleDomain is the domain the rule allows addresses of.
func (r Rule) RuleDomain() string {
	if r.Domain != "" {
		return r.Domain
	}
	return DomainOf(r.Address)
}

// Matches reports whether the rule allows addr, a normalized address (NormalizeAddress).
func (r Rule) Matches(addr string) bool {
	if r.Domain == "" {
		return r.Address == addr
	}
	local, domain, ok := strings.Cut(addr, "@")
	return ok && domain == r.Domain && strings.HasPrefix(local, r.Prefix)
}

// maxPrefix bounds a prefix rule's prefix (a local part has at most 64 characters).
const maxPrefix = 63

// validPrefix: a prefix rule's prefix is non-empty and uses a safe part of the local-part characters: lower-case
// letters, digits and . _ + -, starting with a letter or a digit, without "..".
func validPrefix(p string) bool {
	if p == "" || len(p) > maxPrefix || strings.Contains(p, "..") {
		return false
	}
	for i, c := range p {
		switch {
		case c >= 'a' && c <= 'z' || c >= '0' && c <= '9':
		case i > 0 && (c == '.' || c == '_' || c == '+' || c == '-'):
		default:
			return false
		}
	}
	return true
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

// ParseRule reads "local@domain", "*@domain" or "prefix*@domain" (e.g. "noreply-*@acme.example": every address of
// acme.example whose local part starts with "noreply-"). A "*" anywhere else is refused.
func ParseRule(s string) (Rule, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if local, d, ok := strings.Cut(s, "@"); ok && strings.Contains(local, "*") {
		prefix, star := strings.CutSuffix(local, "*")
		if !star || strings.Contains(d, "@") || !validDomain(d) || (prefix != "" && !validPrefix(prefix)) {
			return Rule{}, ErrInvalidAddress
		}
		return Rule{Domain: d, Prefix: prefix}, nil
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
	// DefaultFrom and DefaultFromName stand in for a request's missing From address or display name ("" = none).
	DefaultFrom     string
	DefaultFromName string
	// ReplyToMode decides which Reply-To addresses App may set ("" acts as ReplyToAny); ReplyToDomains is the list
	// of the ReplyToDomains mode.
	ReplyToMode    string
	ReplyToDomains []string
}

// AnyReplyTo reports whether App may set any Reply-To address (mode any, or no mode).
func (p Sender) AnyReplyTo() bool { return p.ReplyToMode == ReplyToAny || p.ReplyToMode == "" }

// CheckReplyTo returns nil when App may set addr as the Reply-To ("" = none: always allowed), or
// ErrReplyToNotAllowed. Domains match exactly (a subdomain is another domain), as sender rules do.
func (p Sender) CheckReplyTo(addr string) error {
	// Mode any does not read addr: existing applications were migrated to it so that nothing they sent before the
	// policy (an IDN domain, a quoted local part) is refused now.
	if addr == "" || p.AnyReplyTo() {
		return nil
	}
	a, err := NormalizeAddress(addr)
	if err != nil {
		return err
	}
	domain := DomainOf(a)
	switch p.ReplyToMode {
	case ReplyToSenderDomains:
		for _, r := range p.Rules {
			if r.RuleDomain() == domain {
				return nil
			}
		}
	case ReplyToDomains:
		if slices.Contains(p.ReplyToDomains, domain) {
			return nil
		}
	}
	return ErrReplyToNotAllowed
}

// Allows returns nil when App's rules allow addr and no other application reserved it; the domain's readiness is not
// looked at (Check does). A reserved address belongs to its owner whatever rule of another application matches it:
// exact, domain or prefix.
func (p Sender) Allows(addr string) error {
	a, err := NormalizeAddress(addr)
	if err != nil {
		return err
	}
	if owner, ok := p.Reserved[a]; ok && owner != p.App {
		return ErrSenderReserved
	}
	for _, r := range p.Rules {
		if r.Matches(a) {
			return nil
		}
	}
	return ErrSenderNotAllowed
}

// Deciding returns the rule that decides for addr, a normalized address: of the rules matching it, the most specific
// one (an exact address, then the longest prefix, then the domain rule). ok is false when no rule matches.
func (p Sender) Deciding(addr string) (Rule, bool) {
	var best Rule
	found := false
	for _, r := range p.Rules {
		if r.Matches(addr) && (!found || r.specificity() > best.specificity()) {
			best, found = r, true
		}
	}
	return best, found
}

// CheckPriority returns ErrPriorityNotAllowed when the rule deciding for addr (Deciding) does not allow priority prio,
// nil otherwise. The most specific rule decides alone: "news-*@example.com" limited to bulk holds even next to
// "*@example.com" with every priority. An address no rule matches is Allows's to refuse.
func (p Sender) CheckPriority(addr string, prio int) error {
	a, err := NormalizeAddress(addr)
	if err != nil {
		return err
	}
	if r, ok := p.Deciding(a); ok && !r.AllowsPriority(prio) {
		return ErrPriorityNotAllowed
	}
	return nil
}

// Check returns nil when App may send from addr now: Allows, and the address's domain is ready.
func (p Sender) Check(addr string) error {
	if err := p.Allows(addr); err != nil {
		return err
	}
	if p.Ready == nil || !p.Ready(DomainOf(addr)) {
		return ErrDomainNotReady
	}
	return nil
}

// Overlap is a sender rule of one application that matches an address reserved for another: the rule does not allow
// that address (the reservation wins).
type Overlap struct {
	App     string `json:"app"`     // the application with the rule
	Rule    string `json:"rule"`    // the rule
	Address string `json:"address"` // the reserved address it matches
	Owner   string `json:"owner"`   // the application the address is reserved for
}

// Overlaps lists every rule (by application) that matches an address reserved for another application.
func Overlaps(rules map[string][]Rule, reserved map[string]string) []Overlap {
	var out []Overlap
	for app, rs := range rules {
		for _, r := range rs {
			for addr, owner := range reserved {
				if owner != app && r.Matches(addr) {
					out = append(out, Overlap{App: app, Rule: r.String(), Address: addr, Owner: owner})
				}
			}
		}
	}
	slices.SortFunc(out, func(a, b Overlap) int {
		return cmp.Or(cmp.Compare(a.App, b.App), cmp.Compare(a.Rule, b.Rule), cmp.Compare(a.Address, b.Address))
	})
	return out
}
