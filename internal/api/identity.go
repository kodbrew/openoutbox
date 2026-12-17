package api

import (
	"context"
	"errors"

	"connectrpc.com/connect"

	mailv1 "github.com/kodbrew/openoutbox/gen/openoutbox/v1"
	"github.com/kodbrew/openoutbox/internal/policy"
	"github.com/kodbrew/openoutbox/internal/store"
)

// detailNotRegistered is a sender's detail when its rule's domain has no domains row: no setup was ever started for it.
const detailNotRegistered = "domain_not_registered"

// GetIdentity implements MailService.GetIdentity: who the calling token is and which senders its application may use
// (an integration's settings page lets an operator pick one). Read-only, so scope read and any token mode; nothing in
// the answer depends on the mode but the mode itself. It reads only the caller's own application.
func (s *Server) GetIdentity(ctx context.Context, req *connect.Request[mailv1.GetIdentityRequest]) (*connect.Response[mailv1.GetIdentityResponse], error) {
	p, err := s.auth(ctx, req.Header(), "read")
	if err != nil {
		return nil, err
	}
	app, err := s.Store.AppBySlug(ctx, p.AppSlug)
	if err != nil {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("store unavailable"))
	}
	pol, err := s.Store.SenderPolicy(ctx, p.AppSlug)
	if err != nil {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("store unavailable"))
	}
	views, err := s.Store.SenderRuleViews(ctx, p.AppSlug)
	if err != nil {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("store unavailable"))
	}
	out := &mailv1.GetIdentityResponse{
		App:     &mailv1.App{Slug: app.Slug, Name: app.Name},
		Mode:    string(p.Mode),
		Scopes:  append([]string{}, p.Scopes...),
		Senders: identitySenders(pol, views),
	}
	if app.DefaultFrom != "" || app.DefaultFromName != "" {
		out.DefaultFrom = &mailv1.DefaultFrom{Address: app.DefaultFrom, Name: app.DefaultFromName}
	}
	return connect.NewResponse(out), nil
}

// identitySenders turns the application's rules into GetIdentity's senders, with Send's own decision (policy.Sender's
// Check: the rules and the reserved addresses, then the domain's readiness):
//   - an exact address reserved for another application is left out: Send refuses it (sender_reserved) whatever the
//     rule says, and the reservation is another application's;
//   - an exact address is sendable when pol.Allows it and its domain is ready;
//   - a domain or prefix rule is sendable when its domain is ready. Single addresses under it that another
//     application reserved stay refused by Send; the rule itself is not an address, so it is listed.
//
// Readiness is the status in views (the same domains row the status comes from), so status and sendable never
// disagree within one answer. A reputation stop or a paused sender does not refuse Send (the message is queued and
// held), so neither makes a sender unsendable here.
func identitySenders(pol policy.Sender, views []store.RuleView) []*mailv1.IdentitySender {
	out := []*mailv1.IdentitySender{}
	for _, v := range views {
		r, err := policy.ParseRule(v.Rule)
		if err != nil {
			continue // a rule the store would not have accepted; SenderPolicy refuses it too
		}
		ready := v.Status == store.DomainReady
		sendable := ready
		if r.Domain == "" {
			err := pol.Allows(r.Address)
			if errors.Is(err, policy.ErrSenderReserved) {
				continue
			}
			sendable = ready && err == nil
		}
		x := &mailv1.IdentitySender{Pattern: r.String(), Domain: r.RuleDomain(), Status: domainStatus[v.Status], Detail: v.Detail, Sendable: sendable}
		if v.Status == "" {
			x.Detail = detailNotRegistered
		}
		out = append(out, x)
	}
	return out
}
