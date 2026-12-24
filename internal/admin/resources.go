package admin

import (
	"errors"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kodbrew/openoutbox/internal/domains"
	"github.com/kodbrew/openoutbox/internal/obs"
	"github.com/kodbrew/openoutbox/internal/policy"
	"github.com/kodbrew/openoutbox/internal/store"
	"github.com/kodbrew/openoutbox/internal/token"
)

// ---- applications ----

type appView struct {
	Slug               string     `json:"slug"`
	Name               string     `json:"name"`
	MaxPriority        int        `json:"max_priority"`
	DefaultPriority    int        `json:"default_priority"`
	Weight             int        `json:"weight"`
	HourlyLimit        int        `json:"hourly_limit"`
	DailyLimit         int        `json:"daily_limit"`
	ActsFor            []string   `json:"acts_for"`
	DefaultFrom        string     `json:"default_from"`
	DefaultFromName    string     `json:"default_from_name"`
	ReplyToMode        string     `json:"reply_to_mode"`
	ReplyToDomains     []string   `json:"reply_to_domains"`
	SenderZones        []string   `json:"sender_zones"`
	SenderRules        []string   `json:"sender_rules"`
	Reserved           []string   `json:"reserved_addresses"`
	ReputationPaused   bool       `json:"reputation_paused"`
	ReputationReason   string     `json:"reputation_reason"`
	ReputationPausedAt *time.Time `json:"reputation_paused_at"`
	// ReputationSnapshot: the rates and thresholds when the gate stopped it (null when not stopped, or stopped before
	// snapshots were kept).
	ReputationSnapshot *store.ReputationSnapshot `json:"reputation_snapshot"`
	CreatedAt          time.Time                 `json:"created_at"`
	// Overlaps: this application's rules that match an address reserved for another one, and other applications'
	// rules that match an address reserved for this one. The reservation wins in both.
	Overlaps []policy.Overlap `json:"overlaps"`
	// DefaultFromIssue: the sender rules no longer allow the default From ("sender_not_allowed", "sender_reserved");
	// requests relying on it are refused with default_from_not_allowed. "" when they do.
	DefaultFromIssue string `json:"default_from_issue"`
	// RulePriorities: the priorities each sender rule allows (1 critical, 2 transactional, 3 bulk).
	RulePriorities map[string][]int `json:"rule_priorities"`
}

func viewApp(a store.AppInfo) appView {
	ov := a.Overlaps
	if ov == nil {
		ov = []policy.Overlap{}
	}
	rp := a.RulePriorities
	if rp == nil {
		rp = map[string][]int{}
	}
	return appView{Slug: a.Slug, Name: a.Name, MaxPriority: a.MaxPriority, DefaultPriority: a.DefaultPriority, Weight: a.Weight,
		HourlyLimit: a.HourlyLimit, DailyLimit: a.DailyLimit, ActsFor: a.ActsFor, DefaultFrom: a.DefaultFrom,
		DefaultFromName: a.DefaultFromName, ReplyToMode: a.ReplyToMode, ReplyToDomains: a.ReplyToDomains, SenderZones: a.SenderZones,
		SenderRules: a.Rules, Reserved: a.Reserved, ReputationPaused: a.ReputationPaused, ReputationReason: a.ReputationReason,
		ReputationPausedAt: a.ReputationPausedAt, ReputationSnapshot: a.ReputationSnapshot, CreatedAt: a.CreatedAt, Overlaps: ov, DefaultFromIssue: a.DefaultFromIssue,
		RulePriorities: rp}
}

func (s *Server) listApps(w http.ResponseWriter, r *http.Request) error {
	apps, err := s.Store.ListApps(r.Context())
	if err != nil {
		return err
	}
	out := make([]appView, 0, len(apps))
	for _, a := range apps {
		out = append(out, viewApp(a))
	}
	return ok(w, map[string]any{"apps": out})
}

func (s *Server) getApp(w http.ResponseWriter, r *http.Request) error {
	a, err := s.Store.AppInfoBySlug(r.Context(), r.PathValue("slug"))
	if errors.Is(err, store.ErrNotFound) {
		return errNotFound("application")
	}
	if err != nil {
		return err
	}
	return ok(w, map[string]any{"app": viewApp(a)})
}

// appBody is a create or a patch: absent fields keep their value (create: the CLI's defaults).
type appBody struct {
	Slug            string    `json:"slug"`
	Name            *string   `json:"name"`
	MaxPriority     *int      `json:"max_priority"`
	DefaultPriority *int      `json:"default_priority"`
	Weight          *int      `json:"weight"`
	HourlyLimit     *int      `json:"hourly_limit"`
	DailyLimit      *int      `json:"daily_limit"`
	ActsFor         *[]string `json:"acts_for"`
	DefaultFrom     *string   `json:"default_from"`
	DefaultFromName *string   `json:"default_from_name"`
	ReplyToMode     *string   `json:"reply_to_mode"`
	ReplyToDomains  *[]string `json:"reply_to_domains"`
}

func (b appBody) apply(a *store.App) {
	set := func(dst *int, v *int) {
		if v != nil {
			*dst = *v
		}
	}
	if b.Name != nil {
		a.Name = strings.TrimSpace(*b.Name)
	}
	set(&a.MaxPriority, b.MaxPriority)
	set(&a.DefaultPriority, b.DefaultPriority)
	set(&a.Weight, b.Weight)
	set(&a.HourlyLimit, b.HourlyLimit)
	set(&a.DailyLimit, b.DailyLimit)
	if b.ActsFor != nil {
		a.ActsFor = *b.ActsFor
	}
	if b.DefaultFrom != nil {
		a.DefaultFrom = strings.ToLower(strings.TrimSpace(*b.DefaultFrom))
	}
	if b.DefaultFromName != nil {
		a.DefaultFromName = strings.TrimSpace(*b.DefaultFromName)
	}
	if b.ReplyToMode != nil {
		a.ReplyToMode = *b.ReplyToMode
	}
	if b.ReplyToDomains != nil {
		a.ReplyToDomains = *b.ReplyToDomains
	}
}

// checkReplyTo validates the Reply-To policy and normalizes its domains. The list belongs to the "domains" mode
// (at least one domain there); with any other mode it is emptied.
func checkReplyTo(a *store.App) error {
	if a.ReplyToMode == "" {
		a.ReplyToMode = policy.ReplyToSenderDomains
	}
	if !slices.Contains(policy.ReplyToModes, a.ReplyToMode) {
		return newErr(http.StatusBadRequest, "invalid_reply_to_mode", "reply_to_mode must be one of %s",
			strings.Join(policy.ReplyToModes, ", "))
	}
	if a.ReplyToMode != policy.ReplyToDomains {
		a.ReplyToDomains = []string{}
		return nil
	}
	ds, err := policy.NormalizeDomains(a.ReplyToDomains)
	switch {
	case err != nil:
		return newErr(http.StatusBadRequest, "invalid_reply_to_domains", "every Reply-To domain must be a domain name, like example.com")
	case len(ds) == 0:
		return newErr(http.StatusBadRequest, "invalid_reply_to_domains", "list at least one Reply-To domain")
	case len(ds) > policy.MaxReplyToDomains:
		return newErr(http.StatusBadRequest, "invalid_reply_to_domains", "at most %d Reply-To domains", policy.MaxReplyToDomains)
	}
	a.ReplyToDomains = ds
	return nil
}

// maxFromName is the longest display name, as the send API allows.
const maxFromName = 100

// ValidFromName reports whether name can be an application's default display name: one line of at most 100 characters.
func ValidFromName(name string) bool {
	return utf8.ValidString(name) && !strings.ContainsAny(name, "\r\n\x00") && utf8.RuneCountInString(name) <= maxFromName
}

// checkDefaultFrom: a default From address is a bare address the application's sender rules allow (not one reserved
// for another application); the display name is one line of at most 100 characters. Only a changed value is checked,
// so a rule removed later does not block other edits (sending from the default then fails with sender_not_allowed).
func checkDefaultFrom(r *http.Request, tx *store.Store, before, a store.App) error {
	if a.DefaultFromName != before.DefaultFromName && !ValidFromName(a.DefaultFromName) {
		return newErr(http.StatusBadRequest, "invalid_default_from_name", "the display name is one line of at most %d characters", maxFromName)
	}
	if a.DefaultFrom == "" || a.DefaultFrom == before.DefaultFrom {
		return nil
	}
	if _, err := policy.NormalizeAddress(a.DefaultFrom); err != nil {
		return newErr(http.StatusBadRequest, "invalid_default_from", "the default From must be a bare address, like noreply@example.com")
	}
	pol, err := tx.SenderPolicy(r.Context(), a.Slug)
	if err != nil {
		return err
	}
	switch err := pol.Allows(a.DefaultFrom); {
	case errors.Is(err, policy.ErrSenderReserved):
		return newErr(http.StatusBadRequest, "default_from_not_allowed", "%s is reserved for another application", a.DefaultFrom)
	case err != nil:
		return newErr(http.StatusBadRequest, "default_from_not_allowed", "no sender rule of this application allows %s", a.DefaultFrom)
	}
	return nil
}

// checkActsFor: every application named must exist and not be the application itself.
func checkActsFor(r *http.Request, tx *store.Store, slug string, actsFor []string) error {
	for _, o := range actsFor {
		if o == slug {
			return errInvalid("an application cannot act for itself")
		}
		if _, err := tx.AppBySlug(r.Context(), o); errors.Is(err, store.ErrNotFound) {
			return errInvalid("acts_for: no application %q", o)
		} else if err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) createApp(w http.ResponseWriter, r *http.Request) error {
	var b appBody
	if err := decode(r, &b); err != nil {
		return err
	}
	var out store.AppInfo
	err := s.change(r, func(tx *store.Store) (audit, error) {
		var a store.App
		b.apply(&a)
		a.Slug = b.Slug
		if err := checkActsFor(r, tx, a.Slug, a.ActsFor); err != nil {
			return audit{}, err
		}
		if err := checkDefaultFrom(r, tx, store.App{Slug: a.Slug}, a); err != nil {
			return audit{}, err
		}
		if err := checkReplyTo(&a); err != nil { // new applications: sender_domains unless the body says otherwise
			return audit{}, err
		}
		if _, err := tx.CreateApp(r.Context(), a); err != nil {
			return audit{}, err
		}
		var err error
		out, err = tx.AppInfoBySlug(r.Context(), a.Slug)
		return audit{action: "app.create", target: a.Slug, after: viewApp(out)}, err
	})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, map[string]any{"app": viewApp(out)})
	return nil
}

func (s *Server) updateApp(w http.ResponseWriter, r *http.Request) error {
	var b appBody
	if err := decode(r, &b); err != nil {
		return err
	}
	if b.Slug != "" && b.Slug != r.PathValue("slug") {
		return errInvalid("the slug cannot be changed")
	}
	var out store.AppInfo
	err := s.change(r, func(tx *store.Store) (audit, error) {
		before, err := tx.AppInfoBySlug(r.Context(), r.PathValue("slug"))
		if err != nil {
			return audit{}, err
		}
		a := before.App
		b.apply(&a)
		if err := checkActsFor(r, tx, a.Slug, a.ActsFor); err != nil {
			return audit{}, err
		}
		if err := checkDefaultFrom(r, tx, before.App, a); err != nil {
			return audit{}, err
		}
		if err := checkReplyTo(&a); err != nil {
			return audit{}, err
		}
		if err := tx.UpdateApp(r.Context(), a); err != nil {
			return audit{}, err
		}
		out, err = tx.AppInfoBySlug(r.Context(), a.Slug)
		return audit{action: "app.update", target: a.Slug, before: viewApp(before), after: viewApp(out)}, err
	})
	if err != nil {
		return err
	}
	return ok(w, map[string]any{"app": viewApp(out)})
}

// appChange runs one change to an application's rules or reserved addresses and answers with the application.
func (s *Server) appChange(w http.ResponseWriter, r *http.Request, action string, value string, fn func(tx *store.Store, a store.App) error) error {
	var out store.AppInfo
	err := s.change(r, func(tx *store.Store) (audit, error) {
		before, err := tx.AppInfoBySlug(r.Context(), r.PathValue("slug"))
		if err != nil {
			return audit{}, err
		}
		if err := fn(tx, before.App); err != nil {
			return audit{}, err
		}
		out, err = tx.AppInfoBySlug(r.Context(), before.Slug)
		return audit{action: action, target: before.Slug,
			before: map[string]any{"sender_rules": before.Rules, "reserved_addresses": before.Reserved},
			after:  map[string]any{"value": value, "sender_rules": out.Rules, "reserved_addresses": out.Reserved}}, err
	})
	if err != nil {
		return err
	}
	return ok(w, map[string]any{"app": viewApp(out)})
}

func (s *Server) addRule(w http.ResponseWriter, r *http.Request) error {
	var b struct {
		Rule string `json:"rule"`
	}
	if err := decode(r, &b); err != nil {
		return err
	}
	rule, err := policy.ParseRule(b.Rule)
	if err != nil {
		return newErr(http.StatusBadRequest, "invalid_rule",
			"a rule is local@domain, *@domain for the whole domain, or prefix*@domain (e.g. noreply-*@example.com)")
	}
	return s.appChange(w, r, "app.rule_add", rule.String(), func(tx *store.Store, a store.App) error {
		// An exact address reserved for another application could never be used by this one: refused, as the API's
		// RegisterSender does. A domain or prefix rule that matches such an address is fine; the address stays
		// reserved and the application view lists the overlap. The address lock, which reserve takes too, keeps a
		// concurrent reservation from landing between the check and the insert.
		if rule.Address != "" {
			if err := tx.LockSenderAddress(r.Context(), rule.Address); err != nil {
				return err
			}
			if owner, err := tx.ReservedOwner(r.Context(), rule.Address); err != nil {
				return err
			} else if owner != "" && owner != a.Slug {
				return newErr(http.StatusConflict, "sender_reserved", "%s is reserved for the application %s", rule.Address, owner)
			}
		}
		return tx.AddSenderRule(r.Context(), a.ID, rule.String())
	})
}

// setRulePriorities limits the priorities a sender rule allows: {"priorities": [2, 3]}. A message whose From address
// the rule decides for (the most specific matching rule) must use one of them (priority_not_allowed_for_sender).
func (s *Server) setRulePriorities(w http.ResponseWriter, r *http.Request) error {
	var b struct {
		Priorities []int `json:"priorities"`
	}
	if err := decode(r, &b); err != nil {
		return err
	}
	ps, err := policy.NormalizePriorities(b.Priorities)
	if err != nil {
		return newErr(http.StatusBadRequest, "invalid_priorities",
			"allow at least one priority: 1 (critical), 2 (transactional) or 3 (bulk)")
	}
	rule := strings.ToLower(strings.TrimSpace(r.PathValue("rule")))
	var out store.AppInfo
	err = s.change(r, func(tx *store.Store) (audit, error) {
		before, err := tx.AppInfoBySlug(r.Context(), r.PathValue("slug"))
		if err != nil {
			return audit{}, err
		}
		prev, found := before.RulePriorities[rule]
		if !found {
			return audit{}, errNotFound("sender rule")
		}
		if err := tx.SetRulePriorities(r.Context(), before.ID, rule, ps); err != nil {
			return audit{}, err
		}
		out, err = tx.AppInfoBySlug(r.Context(), before.Slug)
		return audit{action: "app.rule_priorities", target: before.Slug,
			before: map[string]any{"rule": rule, "priorities": prev},
			after:  map[string]any{"rule": rule, "priorities": ps}}, err
	})
	if err != nil {
		return err
	}
	return ok(w, map[string]any{"app": viewApp(out)})
}

func (s *Server) removeRule(w http.ResponseWriter, r *http.Request) error {
	rule := r.PathValue("rule")
	return s.appChange(w, r, "app.rule_remove", rule, func(tx *store.Store, a store.App) error {
		return tx.RemoveSenderRule(r.Context(), a.ID, rule)
	})
}

func (s *Server) reserve(w http.ResponseWriter, r *http.Request) error {
	var b struct {
		Address string `json:"address"`
	}
	if err := decode(r, &b); err != nil {
		return err
	}
	return s.appChange(w, r, "app.reserve", b.Address, func(tx *store.Store, a store.App) error {
		// An address reserved for another application is not taken over silently, also by a concurrent request:
		// release it there first.
		if owner, err := tx.ClaimSender(r.Context(), a.ID, b.Address); err != nil {
			return err
		} else if owner != "" {
			return newErr(http.StatusConflict, "reserved_by_other", "the address is reserved for the application %s; release it there first", owner)
		}
		return nil
	})
}

func (s *Server) unreserve(w http.ResponseWriter, r *http.Request) error {
	addr := r.PathValue("address")
	return s.appChange(w, r, "app.unreserve", addr, func(tx *store.Store, a store.App) error {
		return tx.UnreserveSender(r.Context(), a.ID, addr)
	})
}

func (s *Server) resetReputation(w http.ResponseWriter, r *http.Request) error {
	slug := r.PathValue("slug")
	err := s.change(r, func(tx *store.Store) (audit, error) {
		before, err := tx.AppInfoBySlug(r.Context(), slug)
		if err != nil {
			return audit{}, err
		}
		if err := tx.ResetReputation(r.Context(), slug); err != nil {
			return audit{}, err
		}
		return audit{action: "app.reputation_reset", target: slug,
			before: map[string]any{"paused": before.ReputationPaused, "reason": before.ReputationReason},
			after:  map[string]any{"paused": false}}, nil
	})
	if err != nil {
		return err
	}
	return ok(w, map[string]any{"ok": true})
}

// ---- domains ----

type domainView struct {
	Domain     string     `json:"domain"`
	Status     string     `json:"status"`
	Detail     string     `json:"detail"`
	DNSMode    string     `json:"dns_mode"` // auto, manual, or "" (decided at the next check)
	CheckedAt  *time.Time `json:"checked_at"`
	ReadySince *time.Time `json:"ready_since"`
	Identity   bool       `json:"ses_identity"` // DKIM tokens known: the SES identity exists
	// MailFrom is the MAIL FROM domain the records are for: the identity's own once it was read ("" when it has none),
	// the setting's before.
	MailFrom string `json:"mail_from"`
	// MailFromLabel is the MAIL FROM setting: <label>.<domain>, or "" for no custom MAIL FROM.
	MailFromLabel string `json:"mail_from_label"`
	// IdentityExisting: the SES identity existed before OpenOutbox's first check; a manual domain's is never changed.
	IdentityExisting bool `json:"identity_existing"`
	// MailFromStatus is SES's state of the custom MAIL FROM (pending, success, failed, temporary_failure, or ""). It
	// never holds the domain back: until it succeeds SES sends with its own MAIL FROM domain.
	MailFromStatus string `json:"mail_from_status"`
	// MailFromConflict lists records at the MAIL FROM name OpenOutbox does not own (another MX or SPF record), as the
	// last check found them; "" when there are none.
	MailFromConflict string `json:"mail_from_conflict"`
	// Purpose: what the domain sends, as an admin said it (transactional, marketing, mixed; "" when not said).
	Purpose string `json:"purpose"`
	// CheckOnly: the domain was ready before this release, or was set ready by hand; OpenOutbox only checks it and
	// never creates or changes its SES identity or writes a record for it.
	CheckOnly bool `json:"check_only"`
	// IdentityParent: the domain has no SES identity of its own and sends under a verified parent domain's.
	IdentityParent bool `json:"identity_parent"`
	// DKIMExternal: the identity signs with its own DKIM key (BYODKIM); SES alone checks its TXT record.
	DKIMExternal bool `json:"dkim_external"`
}

func viewDomain(d store.Domain) domainView {
	mf := domains.WantedMailFrom(d)
	if d.MailFrom != nil {
		mf = *d.MailFrom
	}
	return domainView{Domain: d.Domain, Status: d.Status, Detail: d.Detail, DNSMode: d.DNSMode, CheckedAt: d.CheckedAt,
		ReadySince: d.ReadySince, Identity: len(d.DKIMTokens) > 0, MailFrom: mf, MailFromLabel: d.MailFromLabel,
		IdentityExisting: d.IdentityOrigin == store.IdentityExisting, MailFromStatus: d.MailFromStatus,
		MailFromConflict: d.MailFromConflict, Purpose: d.Purpose, CheckOnly: d.CheckOnly,
		IdentityParent: d.IdentityOrigin == store.IdentityParent, DKIMExternal: d.DKIMOrigin == domains.DKIMExternal}
}

func (s *Server) listDomains(w http.ResponseWriter, r *http.Request) error {
	ds, err := s.Store.ListDomains(r.Context())
	if err != nil {
		return err
	}
	out := make([]domainView, 0, len(ds))
	for _, d := range ds {
		out = append(out, viewDomain(d))
	}
	return ok(w, map[string]any{"domains": out})
}

var domainStatuses = []string{store.DomainPending, store.DomainVerifying, store.DomainReady, store.DomainBroken, store.DomainExternal}

// setDomainStatus sets a status by hand (admin domain-set), creating the domain when it is new.
func (s *Server) setDomainStatus(w http.ResponseWriter, r *http.Request) error {
	var b struct {
		Status string `json:"status"`
	}
	if err := decode(r, &b); err != nil {
		return err
	}
	if !slices.Contains(domainStatuses, b.Status) {
		return errInvalid("status must be one of %s", strings.Join(domainStatuses, ", "))
	}
	name := strings.ToLower(r.PathValue("domain"))
	if policy.DomainOf("x@"+name) == "" {
		return errInvalid("not a valid domain")
	}
	var out store.Domain
	err := s.change(r, func(tx *store.Store) (audit, error) {
		var before any
		if d, err := tx.DomainByName(r.Context(), name); err == nil {
			before = viewDomain(d)
		} else if !errors.Is(err, store.ErrNotFound) {
			return audit{}, err
		}
		if err := tx.SetDomainStatus(r.Context(), name, b.Status, "set by admin"); err != nil {
			return audit{}, err
		}
		var err error
		out, err = tx.DomainByName(r.Context(), name)
		return audit{action: "domain.status", target: name, before: before, after: viewDomain(out)}, err
	})
	if err != nil {
		return err
	}
	return ok(w, map[string]any{"domain": viewDomain(out)})
}

func (s *Server) resolver() domains.Resolver {
	if s.Resolver != nil {
		return s.Resolver
	}
	return net.DefaultResolver
}

// domainDNS lists the records the domain needs with what public DNS has for each (the manual mode's to-do list).
func (s *Server) domainDNS(w http.ResponseWriter, r *http.Request) error {
	d, err := s.Store.DomainByName(r.Context(), r.PathValue("domain"))
	if errors.Is(err, store.ErrNotFound) {
		return errNotFound("domain")
	}
	if err != nil {
		return err
	}
	recs, err := domains.LookupDomain(r.Context(), s.resolver(), d, s.Region)
	if err != nil {
		s.Log.WarnContext(r.Context(), "domain dns lookup failed", slog.String("event", "domain.dns_lookup_failed"),
			obs.Err(err))
		return newErr(http.StatusBadGateway, "dns_lookup_failed", "the DNS lookup failed; try again")
	}
	return ok(w, map[string]any{"domain": viewDomain(d), "records": recs,
		"automation": s.Domains != nil, "checked_now": time.Now().UTC()})
}

// checkDomain runs the domain's check now (SES identity, records, status) and records it in the audit log. The check
// can change SES (and Cloudflare with the automation), so the admin's role is re-checked under a lock and a
// domain.check_started row is written before it runs; then the result (domain.check) or the error
// (domain.check_failed).
func (s *Server) checkDomain(w http.ResponseWriter, r *http.Request) error {
	if s.Domains == nil {
		return newErr(http.StatusConflict, "automation_off",
			"the domain checks are off (they run with OPENOUTBOX_SENDER=ses)")
	}
	name := strings.ToLower(r.PathValue("domain"))
	before, err := s.Store.DomainByName(r.Context(), name)
	if errors.Is(err, store.ErrNotFound) {
		return errNotFound("domain")
	}
	if err != nil {
		return err
	}
	if err := s.change(r, func(*store.Store) (audit, error) {
		return audit{action: "domain.check_started", target: name, before: viewDomain(before)}, nil
	}); err != nil {
		return err
	}
	after, err := s.Domains.CheckNow(r.Context(), name)
	if err != nil {
		if aerr := s.change(r, func(*store.Store) (audit, error) {
			return audit{action: "domain.check_failed", target: name, after: map[string]string{"error": err.Error()}}, nil
		}); aerr != nil {
			s.Log.ErrorContext(r.Context(), "domain check audit failed", slog.String("event", "admin.audit_failed"),
				obs.Err(aerr))
		}
		return newErr(http.StatusBadGateway, "check_failed", "the check failed: %v", err)
	}
	if err := s.change(r, func(*store.Store) (audit, error) {
		return audit{action: "domain.check", target: name, before: viewDomain(before), after: viewDomain(after)}, nil
	}); err != nil {
		return err
	}
	return ok(w, map[string]any{"domain": viewDomain(after)})
}

// setMailFrom changes the domain's MAIL FROM setting: {"enabled": true, "label": "bounce"} for bounce.<domain>, or
// {"enabled": false} for no custom MAIL FROM. It is an explicit change, so it is applied to the SES identity at once,
// in every DNS mode (a manual domain's existing identity is changed only this way), with
// BehaviorOnMxFailure=USE_DEFAULT_VALUE. The setting, the SES call and the audit row are one transaction: a failed SES
// call changes nothing and leaves domain.mail_from_failed. Then the domain is checked (auto: the records are written).
func (s *Server) setMailFrom(w http.ResponseWriter, r *http.Request) error {
	if s.Domains == nil {
		return newErr(http.StatusConflict, "automation_off",
			"the MAIL FROM setting is applied by the domain checks, which are off (they run with OPENOUTBOX_SENDER=ses)")
	}
	var b struct {
		Enabled *bool  `json:"enabled"`
		Label   string `json:"label"`
	}
	if err := decode(r, &b); err != nil {
		return err
	}
	if b.Enabled == nil {
		return errInvalid("enabled is required")
	}
	name := strings.ToLower(r.PathValue("domain"))
	label := ""
	if *b.Enabled {
		label = strings.ToLower(strings.TrimSpace(b.Label))
		if !domains.ValidMailFromLabel(name, label) {
			return newErr(http.StatusBadRequest, "invalid_mail_from_label",
				"the label must be one DNS label: letters, digits and inner hyphens, up to 63 characters")
		}
		// A name that already has another MX (it receives mail, or SES's MAIL FROM would fail) or another SPF record is
		// refused before SES is touched.
		cur, err := s.Store.DomainByName(r.Context(), name)
		if errors.Is(err, store.ErrNotFound) {
			return errNotFound("domain")
		}
		if err != nil {
			return err
		}
		mf := domains.MailFromFor(name, label)
		inUse, err := s.Domains.MailFromInUse(r.Context(), cur, mf)
		if err != nil {
			return newErr(http.StatusBadGateway, "dns_lookup_failed", "the DNS lookup of %s failed; try again", mf)
		}
		if inUse != "" {
			return newErr(http.StatusConflict, "mail_from_name_in_use",
				"the name %s already has %s. A MAIL FROM domain needs exactly one MX record, SES's, and one SPF record, and must not "+
					"receive mail. Pick another label, or remove those records first", mf, inUse)
		}
	}
	var after store.Domain
	err := s.change(r, func(tx *store.Store) (audit, error) {
		before, err := tx.DomainByName(r.Context(), name)
		if errors.Is(err, store.ErrNotFound) {
			return audit{}, errNotFound("domain")
		}
		if err != nil {
			return audit{}, err
		}
		d := before
		d.MailFromLabel = label
		mf, applied, err := s.Domains.ApplyMailFrom(r.Context(), d)
		if err != nil {
			return audit{}, err
		}
		var now *string
		if applied {
			now = &mf
		}
		if err := tx.SetMailFromLabel(r.Context(), name, label, now); err != nil {
			return audit{}, err
		}
		if after, err = tx.DomainByName(r.Context(), name); err != nil {
			return audit{}, err
		}
		return audit{action: "domain.mail_from", target: name, before: viewDomain(before),
			after: map[string]any{"domain": viewDomain(after), "ses_changed": applied}}, nil
	})
	var ae *apiError
	if err != nil && !errors.As(err, &ae) && !errors.Is(err, store.ErrNotFound) {
		if aerr := s.change(r, func(*store.Store) (audit, error) {
			return audit{action: "domain.mail_from_failed", target: name,
				after: map[string]any{"label": label, "error": err.Error()}}, nil
		}); aerr != nil {
			s.Log.ErrorContext(r.Context(), "mail from audit failed", slog.String("event", "admin.audit_failed"), obs.Err(aerr))
		}
		return newErr(http.StatusBadGateway, "mail_from_failed", "SES refused the change: %v", err)
	}
	if err != nil {
		return err
	}
	// Check at once: the status follows SES again, and on Cloudflare the new records are written. A failure here only
	// delays that to the next scheduled check.
	if d, cerr := s.Domains.CheckNow(r.Context(), name); cerr == nil {
		after = d
	} else {
		s.Log.WarnContext(r.Context(), "domain check after a MAIL FROM change failed", slog.String("event", "domain.check_error"),
			slog.String("domain", name), obs.Err(cerr))
	}
	return ok(w, map[string]any{"domain": viewDomain(after)})
}

// retryMailFrom starts the SES setup of the domain's custom MAIL FROM again after SES gave up on it (failed: SES stops
// checking after 72 hours). It sets the identity's MAIL FROM domain once more (domain.mail_from_retry in the audit
// log, or domain.mail_from_retry_failed), then checks the domain.
func (s *Server) retryMailFrom(w http.ResponseWriter, r *http.Request) error {
	if s.Domains == nil {
		return newErr(http.StatusConflict, "automation_off",
			"the MAIL FROM setup is run by the domain checks, which are off (they run with OPENOUTBOX_SENDER=ses)")
	}
	name := strings.ToLower(r.PathValue("domain"))
	var after store.Domain
	err := s.change(r, func(tx *store.Store) (audit, error) {
		before, err := tx.DomainByName(r.Context(), name)
		if errors.Is(err, store.ErrNotFound) {
			return audit{}, errNotFound("domain")
		}
		if err != nil {
			return audit{}, err
		}
		if before.MailFromStatus != store.MailFromFailed {
			return audit{}, newErr(http.StatusConflict, "mail_from_not_failed",
				"SES has not given up on this MAIL FROM domain; there is nothing to retry")
		}
		mf, err := s.Domains.RetryMailFrom(r.Context(), before)
		if err != nil {
			return audit{}, err
		}
		if err := tx.SetMailFromStatus(r.Context(), name, store.MailFromPending); err != nil {
			return audit{}, err
		}
		if after, err = tx.DomainByName(r.Context(), name); err != nil {
			return audit{}, err
		}
		return audit{action: "domain.mail_from_retry", target: name, before: viewDomain(before),
			after: map[string]any{"domain": viewDomain(after), "mail_from": mf}}, nil
	})
	var ae *apiError
	if err != nil && !errors.As(err, &ae) {
		if aerr := s.change(r, func(*store.Store) (audit, error) {
			return audit{action: "domain.mail_from_retry_failed", target: name, after: map[string]any{"error": err.Error()}}, nil
		}); aerr != nil {
			s.Log.ErrorContext(r.Context(), "mail from audit failed", slog.String("event", "admin.audit_failed"), obs.Err(aerr))
		}
		return newErr(http.StatusBadGateway, "mail_from_failed", "SES refused the retry: %v", err)
	}
	if err != nil {
		return err
	}
	if d, cerr := s.Domains.CheckNow(r.Context(), name); cerr == nil {
		after = d
	} else {
		s.Log.WarnContext(r.Context(), "domain check after a MAIL FROM retry failed", slog.String("event", "domain.check_error"),
			slog.String("domain", name), obs.Err(cerr))
	}
	return ok(w, map[string]any{"domain": viewDomain(after)})
}

// setDomainPurpose records what the domain sends: {"purpose": "transactional" | "marketing" | "mixed" | ""}. It is a
// hint for the panel's guidance and changes nothing in sending.
func (s *Server) setDomainPurpose(w http.ResponseWriter, r *http.Request) error {
	var b struct {
		Purpose *string `json:"purpose"`
	}
	if err := decode(r, &b); err != nil {
		return err
	}
	if b.Purpose == nil || (*b.Purpose != "" && !slices.Contains(store.Purposes, *b.Purpose)) {
		return newErr(http.StatusBadRequest, "invalid_purpose", "purpose must be one of %s, or empty",
			strings.Join(store.Purposes, ", "))
	}
	name := strings.ToLower(r.PathValue("domain"))
	var out store.Domain
	err := s.change(r, func(tx *store.Store) (audit, error) {
		before, err := tx.DomainByName(r.Context(), name)
		if errors.Is(err, store.ErrNotFound) {
			return audit{}, errNotFound("domain")
		}
		if err != nil {
			return audit{}, err
		}
		if err := tx.SetDomainPurpose(r.Context(), name, *b.Purpose); err != nil {
			return audit{}, err
		}
		if out, err = tx.DomainByName(r.Context(), name); err != nil {
			return audit{}, err
		}
		return audit{action: "domain.purpose", target: name, before: map[string]string{"purpose": before.Purpose},
			after: map[string]string{"purpose": out.Purpose}}, nil
	})
	if err != nil {
		return err
	}
	return ok(w, map[string]any{"domain": viewDomain(out)})
}

// domainRates is the domain's reputation sample, counted as the gate counts an application's: live mail from the
// domain sent in the last 24 hours, bounced and complained among it, with the gate's lines for comparison. The gate
// stops applications, not domains.
func (s *Server) domainRates(w http.ResponseWriter, r *http.Request) error {
	name := strings.ToLower(r.PathValue("domain"))
	if _, err := s.Store.DomainByName(r.Context(), name); errors.Is(err, store.ErrNotFound) {
		return errNotFound("domain")
	} else if err != nil {
		return err
	}
	x, err := s.Store.DomainRates(r.Context(), name)
	if err != nil {
		return err
	}
	t := s.Thresholds
	return ok(w, map[string]any{"domain": name, "window_hours": int(store.ReputationWindow.Hours()), "sent": x.Sent,
		"bounced": x.Bounced, "complained": x.Complained, "bounce_rate": x.BounceRate(), "complaint_rate": x.ComplaintRate(),
		"thresholds": thresholdsView(t)})
}

// ---- tokens ----

// Scopes a token may have (see the API's checks).
var tokenScopes = []string{"send", "read", "relay", "domains:write", "suppressions:write"}

type tokenView struct {
	ID         string     `json:"id"`
	App        string     `json:"app"`
	Mode       string     `json:"mode"`
	Scopes     []string   `json:"scopes"`
	Label      string     `json:"label"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
	ExpiresAt  *time.Time `json:"expires_at"`
	RevokedAt  *time.Time `json:"revoked_at"`
}

func viewToken(t store.TokenInfo) tokenView {
	return tokenView{ID: t.ID, App: t.App, Mode: t.Mode, Scopes: t.Scopes, Label: t.Label, CreatedAt: t.CreatedAt,
		LastUsedAt: t.LastUsedAt, ExpiresAt: t.ExpiresAt, RevokedAt: t.RevokedAt}
}

func (s *Server) listTokens(w http.ResponseWriter, r *http.Request) error {
	ts, err := s.Store.ListTokens(r.Context(), r.URL.Query().Get("app"))
	if err != nil {
		return err
	}
	out := make([]tokenView, 0, len(ts))
	for _, t := range ts {
		out = append(out, viewToken(t))
	}
	return ok(w, map[string]any{"tokens": out})
}

// createToken creates a token and returns its secret once, in this response only: it is not stored (only its HMAC)
// and never logged or audited.
func (s *Server) createToken(w http.ResponseWriter, r *http.Request) error {
	var b struct {
		App    string   `json:"app"`
		Mode   string   `json:"mode"`
		Scopes []string `json:"scopes"`
		Label  string   `json:"label"`
	}
	if err := decode(r, &b); err != nil {
		return err
	}
	if b.Mode != string(token.Live) && b.Mode != string(token.Test) {
		return errInvalid("mode must be live or test")
	}
	if len(b.Scopes) == 0 {
		b.Scopes = []string{"send", "read"}
	}
	for _, sc := range b.Scopes {
		if !slices.Contains(tokenScopes, sc) {
			return errInvalid("scope %q is not one of %s", sc, strings.Join(tokenScopes, ", "))
		}
	}
	if len(b.Label) > 200 {
		return errInvalid("label is too long")
	}
	var secret string
	var out store.TokenInfo
	err := s.change(r, func(tx *store.Store) (audit, error) {
		a, err := tx.AppBySlug(r.Context(), b.App)
		if errors.Is(err, store.ErrNotFound) {
			return audit{}, errInvalid("no application %q", b.App)
		}
		if err != nil {
			return audit{}, err
		}
		var id string
		if id, secret, err = tx.CreateToken(r.Context(), a.ID, token.Mode(b.Mode), b.Scopes, strings.TrimSpace(b.Label), nil); err != nil {
			return audit{}, err
		}
		out, err = tx.TokenByID(r.Context(), id)
		return audit{action: "token.create", target: id, after: viewToken(out)}, err
	})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, map[string]any{"token": viewToken(out), "secret": secret})
	return nil
}

func (s *Server) revokeToken(w http.ResponseWriter, r *http.Request) error {
	id := r.PathValue("id")
	var out store.TokenInfo
	err := s.change(r, func(tx *store.Store) (audit, error) {
		before, err := tx.TokenByID(r.Context(), id)
		if err != nil {
			return audit{}, err
		}
		if before.RevokedAt != nil {
			return audit{}, newErr(http.StatusConflict, "already_revoked", "the token is revoked already")
		}
		if err := tx.RevokeToken(r.Context(), id); err != nil {
			return audit{}, err
		}
		out, err = tx.TokenByID(r.Context(), id)
		return audit{action: "token.revoke", target: id, before: viewToken(before), after: viewToken(out)}, err
	})
	if err != nil {
		return err
	}
	return ok(w, map[string]any{"token": viewToken(out)})
}

// ---- feedback ----

func (s *Server) feedbackSummary(w http.ResponseWriter, r *http.Request) error {
	daysBack, err := queryInt(r, "days", 30, 1, 90)
	if err != nil {
		return err
	}
	sum, err := s.Store.FeedbackSummary(r.Context(), s.now().Add(-time.Duration(daysBack)*24*time.Hour))
	if err != nil {
		return err
	}
	type row struct {
		SenderDomain string         `json:"sender_domain"`
		Suppressions map[string]int `json:"suppressions"`
		Bounces      int            `json:"bounces"`
		Complaints   int            `json:"complaints"`
	}
	out := make([]row, 0, len(sum))
	for _, d := range sum {
		out = append(out, row{d.SenderDomain, d.Suppressions, d.Bounces, d.Complaints})
	}
	return ok(w, map[string]any{"days": daysBack, "domains": out})
}

func (s *Server) feedbackEvents(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	typ := q.Get("type")
	if typ != "" && typ != "bounced" && typ != "complained" {
		return errInvalid("type must be bounced or complained")
	}
	offset, err := queryInt(r, "offset", 0, 0, 1_000_000)
	if err != nil {
		return err
	}
	limit, err := queryInt(r, "limit", 50, 1, 200)
	if err != nil {
		return err
	}
	from, err := queryTime(r, "from")
	if err != nil {
		return err
	}
	to, err := queryTime(r, "to")
	if err != nil {
		return err
	}
	evs, err := s.Store.ListFeedbackEvents(r.Context(), store.FeedbackEventFilter{Domain: q.Get("domain"), Type: typ,
		From: from, To: to, Offset: offset, Limit: limit})
	if err != nil {
		return err
	}
	type row struct {
		ID           int64     `json:"id"`
		MessageID    string    `json:"message_id"`
		App          string    `json:"app"`
		SenderDomain string    `json:"sender_domain"`
		Type         string    `json:"type"`
		Detail       string    `json:"detail"`
		OccurredAt   time.Time `json:"occurred_at"`
	}
	out := make([]row, 0, len(evs))
	for _, e := range evs {
		out = append(out, row{e.ID, e.MessageID.String(), e.App, e.SenderDomain, e.Type, e.Detail, e.OccurredAt})
	}
	return ok(w, map[string]any{"events": out, "offset": offset, "limit": limit})
}

type suppressionView struct {
	SenderDomain string     `json:"sender_domain"`
	Masked       string     `json:"masked"`
	Reason       string     `json:"reason"`
	CreatedAt    time.Time  `json:"created_at"`
	LastAt       *time.Time `json:"last_at"`
	ExpiresAt    *time.Time `json:"expires_at"`
}

// searchSuppressions lists suppressions; an exact address (in the body, not the URL) is matched through its HMAC.
// A search by address is limited per user (limitSearches per 10 minutes) and audited.
func (s *Server) searchSuppressions(w http.ResponseWriter, r *http.Request) error {
	var b struct {
		Domain  string `json:"domain"`
		Reason  string `json:"reason"`
		Address string `json:"address"`
		Offset  int    `json:"offset"`
		Limit   int    `json:"limit"`
	}
	if err := decode(r, &b); err != nil {
		return err
	}
	if b.Address != "" {
		a, err := policy.NormalizeAddress(b.Address)
		if err != nil {
			return errInvalid("address is not valid")
		}
		b.Address = a
	}
	b.Limit = clampLimit(b.Limit, 50, 200)
	b.Offset = max(0, b.Offset)
	filter := store.SuppressionFilter{Domain: b.Domain, Reason: b.Reason, Address: b.Address, Offset: b.Offset, Limit: b.Limit}
	if b.Address != "" && !s.searches.allow(actorOf(r).user.ID.String()) {
		return errTooManySearches()
	}
	var list []store.Suppression
	var total int
	err := s.Store.InTx(r.Context(), func(tx *store.Store) error {
		var err error
		if list, total, err = tx.ListSuppressions(r.Context(), filter); err != nil || b.Address == "" {
			return err
		}
		// A search by address is audited for every role, in the same transaction as the read, with the fact that an
		// address was searched for, never the address.
		return s.changeIn(r, tx, func(*store.Store) (audit, error) {
			return audit{action: "suppression.search_address", after: map[string]any{"filters": map[string]any{
				"domain": b.Domain, "reason": b.Reason, "address": true, "offset": b.Offset}, "count": len(list)}}, nil
		})
	})
	if err != nil {
		return err
	}
	out := make([]suppressionView, 0, len(list))
	for _, x := range list {
		out = append(out, suppressionView{x.SenderDomain, x.Masked, x.Reason, x.CreatedAt, x.LastAt, x.ExpiresAt})
	}
	return ok(w, map[string]any{"suppressions": out, "total": total, "offset": b.Offset, "limit": b.Limit})
}

// unsuppress removes an address's suppressions for a sender domain, any reason (admin unsuppress). The audit row
// keeps the masked address only.
func (s *Server) unsuppress(w http.ResponseWriter, r *http.Request) error {
	var b struct {
		Domain  string `json:"domain"`
		Address string `json:"address"`
	}
	if err := decode(r, &b); err != nil {
		return err
	}
	addr, err := policy.NormalizeAddress(b.Address)
	if err != nil || policy.DomainOf("x@"+strings.ToLower(b.Domain)) == "" {
		return errInvalid("address and domain must be valid")
	}
	var n int
	err = s.change(r, func(tx *store.Store) (audit, error) {
		var err error
		if n, err = tx.UnsuppressAny(r.Context(), addr, b.Domain); err != nil {
			return audit{}, err
		}
		if n == 0 {
			return audit{}, errNotFound("suppression")
		}
		return audit{action: "suppression.remove", target: strings.ToLower(b.Domain),
			before: map[string]any{"masked": store.Mask(addr)}, after: map[string]any{"removed": n}}, nil
	})
	if err != nil {
		return err
	}
	return ok(w, map[string]any{"removed": n})
}

// ---- reputation ----

func (s *Server) reputation(w http.ResponseWriter, r *http.Request) error {
	rates, err := s.Store.ReputationRates(r.Context())
	if err != nil {
		return err
	}
	type row struct {
		App           string     `json:"app"`
		Sent          int        `json:"sent"`
		Bounced       int        `json:"bounced"`
		Complained    int        `json:"complained"`
		BounceRate    float64    `json:"bounce_rate"`
		ComplaintRate float64    `json:"complaint_rate"`
		Paused        bool       `json:"paused"`
		Reason        string     `json:"reason"`
		PausedAt      *time.Time `json:"paused_at"`
		AutoResumedAt *time.Time `json:"auto_resumed_at"`
		// Snapshot: what the gate saw at the stop (null when not stopped, or stopped before snapshots were kept).
		Snapshot *store.ReputationSnapshot `json:"snapshot"`
	}
	out := make([]row, 0, len(rates))
	for _, x := range rates {
		out = append(out, row{x.App, x.Sent, x.Bounced, x.Complained, x.BounceRate(), x.ComplaintRate(), x.Paused, x.Reason,
			x.PausedAt, x.AutoResumedAt, x.Snapshot})
	}
	return ok(w, map[string]any{"window_hours": int(store.ReputationWindow.Hours()), "apps": out,
		"thresholds": thresholdsView(s.Thresholds)})
}

// thresholdsView is the reputation gate's lines as the panel reads them.
func thresholdsView(t store.ReputationPolicy) map[string]any {
	return map[string]any{
		"min_sent": t.MinSent, "bounce_stop": t.BounceStop, "complaint_stop": t.ComplaintStop,
		"bounce_resume": t.BounceClean, "complaint_resume": t.ComplaintClean,
		"min_paused_minutes": int(t.MinPaused.Minutes()), "auto_resume_every_hours": int(t.AutoResumeEvery.Hours()),
	}
}
