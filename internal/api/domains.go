package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"connectrpc.com/connect"

	mailv1 "github.com/kodbrew/openoutbox/gen/openoutbox/v1"
	"github.com/kodbrew/openoutbox/gen/openoutbox/v1/mailv1connect"
	"github.com/kodbrew/openoutbox/internal/policy"
	"github.com/kodbrew/openoutbox/internal/store"
)

var _ mailv1connect.DomainServiceHandler = (*Server)(nil)

// DomainHandler returns the DomainService route with the same size cap as the mail handler.
func DomainHandler(s *Server) (string, http.Handler) {
	path, h := mailv1connect.NewDomainServiceHandler(s, connect.WithReadMaxBytes(64<<10))
	return path, http.MaxBytesHandler(h, 64<<10)
}

var domainStatus = map[string]mailv1.DomainStatus{
	store.DomainPending: mailv1.DomainStatus_DOMAIN_STATUS_PENDING, store.DomainVerifying: mailv1.DomainStatus_DOMAIN_STATUS_VERIFYING,
	store.DomainReady: mailv1.DomainStatus_DOMAIN_STATUS_READY, store.DomainBroken: mailv1.DomainStatus_DOMAIN_STATUS_BROKEN,
	store.DomainExternal: mailv1.DomainStatus_DOMAIN_STATUS_EXTERNAL,
}

func senderOf(v store.SenderView) *mailv1.Sender {
	out := &mailv1.Sender{Address: v.Address, Domain: v.Domain.Domain, Status: domainStatus[v.Status], Detail: v.Detail}
	if v.CheckedAt != nil {
		out.CheckedAt = rfc3339(*v.CheckedAt)
	}
	return out
}

// RegisterSender implements DomainService.RegisterSender (scope domains:write).
func (s *Server) RegisterSender(ctx context.Context, req *connect.Request[mailv1.RegisterSenderRequest]) (*connect.Response[mailv1.RegisterSenderResponse], error) {
	p, err := s.auth(ctx, req.Header(), "domains:write")
	if err != nil {
		return nil, err
	}
	v, err := s.Store.RegisterSender(ctx, p.AppSlug, req.Msg.GetAddress())
	switch {
	case errors.Is(err, policy.ErrInvalidAddress):
		return nil, reason(connect.CodeInvalidArgument, "invalid_address")
	case errors.Is(err, store.ErrZoneNotAllowed):
		return nil, reason(connect.CodePermissionDenied, "zone_not_allowed")
	case errors.Is(err, policy.ErrSenderReserved):
		return nil, reason(connect.CodePermissionDenied, "sender_reserved")
	case err != nil:
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("store unavailable"))
	}
	s.Log.InfoContext(ctx, "sender registered", slog.String("event", "domain.sender_registered"), slog.String("app", p.AppSlug),
		slog.String("domain", v.Domain.Domain), slog.String("status", v.Status))
	return connect.NewResponse(&mailv1.RegisterSenderResponse{Sender: senderOf(v)}), nil
}

// GetSender implements DomainService.GetSender (scope read).
func (s *Server) GetSender(ctx context.Context, req *connect.Request[mailv1.GetSenderRequest]) (*connect.Response[mailv1.GetSenderResponse], error) {
	p, err := s.auth(ctx, req.Header(), "read")
	if err != nil {
		return nil, err
	}
	v, err := s.Store.GetSender(ctx, p.AppSlug, req.Msg.GetAddress())
	switch {
	case errors.Is(err, policy.ErrInvalidAddress):
		return nil, reason(connect.CodeInvalidArgument, "invalid_address")
	case errors.Is(err, store.ErrNotFound):
		return nil, reason(connect.CodeNotFound, "sender_not_found")
	case err != nil:
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("store unavailable"))
	}
	return connect.NewResponse(&mailv1.GetSenderResponse{Sender: senderOf(v)}), nil
}

// ListSenders implements DomainService.ListSenders (scope read).
func (s *Server) ListSenders(ctx context.Context, req *connect.Request[mailv1.ListSendersRequest]) (*connect.Response[mailv1.ListSendersResponse], error) {
	p, err := s.auth(ctx, req.Header(), "read")
	if err != nil {
		return nil, err
	}
	vs, err := s.Store.ListSenders(ctx, p.AppSlug)
	if err != nil {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("store unavailable"))
	}
	out := &mailv1.ListSendersResponse{}
	for _, v := range vs {
		out.Senders = append(out.Senders, senderOf(v))
	}
	return connect.NewResponse(out), nil
}
