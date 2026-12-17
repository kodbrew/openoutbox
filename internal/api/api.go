// Package api implements openoutbox.v1.MailService and DomainService (gRPC, gRPC-Web and Connect JSON on one handler;
// the legacy name kodbrew.mail.v1 is still answered).
package api

import (
	"context"
	"errors"
	"log/slog"
	"mime"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	mailv1 "github.com/kodbrew/openoutbox/gen/openoutbox/v1"
	"github.com/kodbrew/openoutbox/gen/openoutbox/v1/mailv1connect"
	"github.com/kodbrew/openoutbox/internal/obs"
	"github.com/kodbrew/openoutbox/internal/policy"
	"github.com/kodbrew/openoutbox/internal/sendctl"
	"github.com/kodbrew/openoutbox/internal/ses"
	"github.com/kodbrew/openoutbox/internal/store"
	"github.com/kodbrew/openoutbox/internal/token"
)

const (
	maxRecipients     = 50
	maxBodyBytes      = 1 << 20 // html + text
	maxAttachBytes    = 5 << 20
	maxAttachments    = 10
	maxTags           = 10
	maxSubjectRunes   = 400
	maxNameRunes      = 100
	defaultEventLimit = 100
	// MaxRequestBytes caps one request, decompressed: attachments, body and envelope (base64 in JSON grows by a third).
	MaxRequestBytes = 9 << 20
	maxEventLimit   = 500
)

var (
	idemRe    = regexp.MustCompile(`^[\x21-\x7e]{1,128}$`)
	tagKeyRe  = regexp.MustCompile(`^[a-z0-9_]{1,32}$`)
	ctypeRe   = regexp.MustCompile(`^[a-z0-9.+-]+/[a-z0-9.+-]+$`)
	charsetRe = regexp.MustCompile(`^[a-z0-9._-]{1,40}$`)
)

// Server is the MailService handler.
type Server struct {
	Store *store.Store
	Log   *slog.Logger
	// TestAllow lists addresses a test-mode token really sends to (see TestAllow).
	TestAllow map[string]bool
	Metrics   obs.Metrics // zero value: no-op
	// Sender and ConfigSetFor serve the SMTP relay, which hands a message to SES during the transaction (relay.go).
	Sender       ses.Sender
	ConfigSetFor func(app string) string
	// RelayRate is the relay's share of the SES account rate in recipients per second (the shared "relay" bucket);
	// 0 turns the check off (tests).
	RelayRate float64
	// Control is the sending state shared with the queue sender (send_control): a paused or unreadable state defers
	// relay mail (451), a warmup scales RelayRate, the relay's daily share is Control.Shares.RelayDaily, and SES
	// throttles seen here pause every replica. nil turns these checks off (tests).
	Control *sendctl.Shared

	relayHighLogged atomic.Int64 // unix seconds of the last relay.quota_high line (one per 10 minutes)
}

var _ mailv1connect.MailServiceHandler = (*Server)(nil)

// Handler returns the route and handler with the request size caps: Connect checks the decompressed message
// (ReadMaxBytes) and the HTTP layer the wire body, so neither a large nor a compressed body is read past the cap.
func Handler(s *Server) (string, http.Handler) {
	path, h := mailv1connect.NewMailServiceHandler(s, connect.WithReadMaxBytes(MaxRequestBytes))
	return path, http.MaxBytesHandler(h, MaxRequestBytes)
}

// Service names of earlier releases (proto package kodbrew.mail.v1). Requests under them reach the same handlers, so
// clients built against the old name keep working; new clients use mailv1connect.MailServiceName and DomainServiceName.
const (
	LegacyMailService   = "kodbrew.mail.v1.MailService"
	LegacyDomainService = "kodbrew.mail.v1.DomainService"
)

// Mount registers MailService and DomainService on mux, under their names and under the legacy ones.
func Mount(mux *http.ServeMux, s *Server) {
	for _, svc := range []struct {
		legacy string
		mk     func(*Server) (string, http.Handler)
	}{{LegacyMailService, Handler}, {LegacyDomainService, DomainHandler}} {
		path, h := svc.mk(s)
		mux.Handle(path, h)
		old := "/" + svc.legacy + "/"
		mux.Handle(old, alias(old, path, h))
	}
}

// alias serves a request under the path prefix from as if it had been sent under to. The message types are the same,
// and neither the gRPC nor the Connect protocol carries the package name anywhere but in the path.
func alias(from, to string, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r2 := r.Clone(r.Context())
		r2.URL.Path = to + strings.TrimPrefix(r.URL.Path, from)
		r2.URL.RawPath = ""
		h.ServeHTTP(w, r2)
	})
}

// TestAllow returns the test-mode allowlist: the SES mailbox simulator addresses plus extra (an operator's own test
// mailbox, OPENOUTBOX_TEST_ALLOW). A test token really sends only when every recipient is on it; otherwise it records.
func TestAllow(extra ...string) map[string]bool {
	m := map[string]bool{
		"success@simulator.amazonses.com":         true,
		"bounce@simulator.amazonses.com":          true,
		"complaint@simulator.amazonses.com":       true,
		"suppressionlist@simulator.amazonses.com": true,
	}
	for _, a := range extra {
		if a = strings.ToLower(strings.TrimSpace(a)); a != "" {
			m[a] = true
		}
	}
	return m
}

func reason(code connect.Code, r string) *connect.Error { return connect.NewError(code, errors.New(r)) }

func (s *Server) auth(ctx context.Context, h interface{ Get(string) string }, scope string) (store.Principal, error) {
	authz := h.Get("Authorization")
	secret, ok := strings.CutPrefix(authz, "Bearer ")
	if !ok {
		return store.Principal{}, reason(connect.CodeUnauthenticated, "missing_token")
	}
	p, err := s.Store.Authenticate(ctx, strings.TrimSpace(secret), "")
	if errors.Is(err, store.ErrUnauthenticated) {
		return p, reason(connect.CodeUnauthenticated, "invalid_token")
	}
	if err != nil {
		return p, connect.NewError(connect.CodeUnavailable, errors.New("store unavailable"))
	}
	if !p.Has(scope) {
		return p, reason(connect.CodePermissionDenied, "missing_scope_"+scope)
	}
	return p, nil
}

func cleanText(s string, maxRunes int) bool {
	return utf8.ValidString(s) && !strings.ContainsAny(s, "\r\n\x00") && utf8.RuneCountInString(s) <= maxRunes
}

// Send implements MailService.Send.
func (s *Server) Send(ctx context.Context, req *connect.Request[mailv1.SendRequest]) (*connect.Response[mailv1.SendResponse], error) {
	p, err := s.auth(ctx, req.Header(), "send")
	if err != nil {
		return nil, err
	}
	res, err := s.Submit(ctx, p, req.Msg)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(res), nil
}

// Submit validates and queues a message for an authenticated caller. The SMTP submission endpoint uses it too, so both
// entry points apply the same rules. Errors are *connect.Error whose message is the machine-readable reason.
func (s *Server) Submit(ctx context.Context, p store.Principal, m *mailv1.SendRequest) (*mailv1.SendResponse, error) {
	return s.SubmitWith(ctx, s.Store, p, m)
}

// SubmitWith is Submit on st: the admin panel's test send passes a store bound to its transaction, so the message and
// the audit row of the send commit together.
func (s *Server) SubmitWith(ctx context.Context, st *store.Store, p store.Principal, m *mailv1.SendRequest) (*mailv1.SendResponse, error) {
	if !p.Has("send") {
		return nil, reason(connect.CodePermissionDenied, "missing_scope_send")
	}
	var err error
	if !idemRe.MatchString(m.GetIdempotencyKey()) {
		return nil, reason(connect.CodeInvalidArgument, "invalid_idempotency_key")
	}
	// The caller's sending policy: its sender rules and its default sender (also with on_behalf_of: the rules are the
	// token's application's).
	pol, err := st.SenderPolicy(ctx, p.AppSlug)
	if err != nil {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("store unavailable"))
	}
	// No From address: the application's default one. No display name: the default one.
	fromAddr, fromName := m.GetFrom().GetEmail(), m.GetFrom().GetName()
	defaulted := strings.TrimSpace(fromAddr) == "" && pol.DefaultFrom != ""
	if defaulted {
		fromAddr = pol.DefaultFrom
	}
	if fromName == "" {
		fromName = pol.DefaultFromName
	}
	from, err := policy.NormalizeAddress(fromAddr)
	if err != nil {
		return nil, reason(connect.CodeInvalidArgument, "invalid_from")
	}
	if !cleanText(fromName, maxNameRunes) {
		return nil, reason(connect.CodeInvalidArgument, "invalid_from_name")
	}
	if len(m.GetTo()) == 0 || len(m.GetTo()) > maxRecipients {
		return nil, reason(connect.CodeInvalidArgument, "invalid_recipient_count")
	}
	seen := map[string]bool{}
	var to []string
	for _, a := range m.GetTo() {
		r, err := policy.NormalizeAddress(a.GetEmail())
		if err != nil {
			return nil, reason(connect.CodeInvalidArgument, "invalid_to")
		}
		if !seen[r] {
			seen[r] = true
			to = append(to, r)
		}
	}
	replyTo := ""
	if m.GetReplyTo().GetEmail() != "" {
		if replyTo, err = policy.NormalizeAddress(m.GetReplyTo().GetEmail()); err != nil {
			return nil, reason(connect.CodeInvalidArgument, "invalid_reply_to")
		}
	}
	if m.GetSubject() == "" || !cleanText(m.GetSubject(), maxSubjectRunes) {
		return nil, reason(connect.CodeInvalidArgument, "invalid_subject")
	}
	if m.GetHtml() == "" && m.GetText() == "" {
		return nil, reason(connect.CodeInvalidArgument, "missing_body")
	}
	if len(m.GetHtml())+len(m.GetText()) > maxBodyBytes || !utf8.ValidString(m.GetHtml()) || !utf8.ValidString(m.GetText()) {
		return nil, reason(connect.CodeInvalidArgument, "invalid_body")
	}
	if len(m.GetAttachments()) > maxAttachments {
		return nil, reason(connect.CodeInvalidArgument, "too_many_attachments")
	}
	var atts []store.Attachment
	total := 0
	for _, a := range m.GetAttachments() {
		total += len(a.GetContent())
		ctype, ok := attachmentType(a.GetContentType())
		if a.GetFilename() == "" || !cleanText(a.GetFilename(), 200) || strings.ContainsAny(a.GetFilename(), "/\\\"") || !ok {
			return nil, reason(connect.CodeInvalidArgument, "invalid_attachment")
		}
		atts = append(atts, store.Attachment{Filename: a.GetFilename(), ContentType: ctype, Content: a.GetContent()})
	}
	if total > maxAttachBytes {
		return nil, reason(connect.CodeInvalidArgument, "attachments_too_large")
	}
	if len(m.GetTags()) > maxTags {
		return nil, reason(connect.CodeInvalidArgument, "too_many_tags")
	}
	for k, v := range m.GetTags() {
		if !tagKeyRe.MatchString(k) || !cleanText(v, 128) {
			return nil, reason(connect.CodeInvalidArgument, "invalid_tag")
		}
	}

	// Owner application: on_behalf_of only for a token whose application may act for it (a platform application).
	owner := store.App{ID: p.AppID, Slug: p.AppSlug}
	if obo := m.GetOnBehalfOf(); obo != "" && obo != p.AppSlug {
		allowed := false
		for _, a := range p.ActsFor {
			if a == obo {
				allowed = true
			}
		}
		if !allowed {
			return nil, reason(connect.CodePermissionDenied, "on_behalf_of_not_allowed")
		}
		if owner, err = st.AppBySlug(ctx, obo); err != nil {
			return nil, reason(connect.CodePermissionDenied, "on_behalf_of_not_allowed")
		}
	} else if owner, err = st.AppBySlug(ctx, p.AppSlug); err != nil {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("store unavailable"))
	}

	// The effective From passes the sender rules, also the default one: the rules may have changed since it was set.
	if err := pol.Check(from); err != nil {
		switch {
		case defaulted && (errors.Is(err, policy.ErrSenderReserved) || errors.Is(err, policy.ErrSenderNotAllowed)):
			return nil, reason(connect.CodePermissionDenied, "default_from_not_allowed")
		case errors.Is(err, policy.ErrSenderReserved):
			return nil, reason(connect.CodePermissionDenied, "sender_reserved")
		case errors.Is(err, policy.ErrDomainNotReady):
			return nil, reason(connect.CodeFailedPrecondition, "domain_not_ready")
		default:
			return nil, reason(connect.CodePermissionDenied, "sender_not_allowed")
		}
	}
	// The application's Reply-To policy (any, its sender domains, its own list, none).
	if err := pol.CheckReplyTo(replyTo); err != nil {
		return nil, reason(connect.CodePermissionDenied, "reply_to_not_allowed")
	}

	prio := int(m.GetPriority())
	if prio == 0 {
		prio = p.DefaultPriority
	}
	tags := map[string]string{}
	for k, v := range m.GetTags() {
		tags[k] = v
	}
	if prio < p.MaxPriority { // 1 is the highest class: a smaller number above the ceiling is lowered to it
		tags[ses.TagPriorityLowered] = strconv.Itoa(prio)
		prio = p.MaxPriority
	}
	// The sender rule deciding for the From address may limit the priorities (the one the message gets, after the
	// ceiling above).
	if err := pol.CheckPriority(from, prio); err != nil {
		return nil, reason(connect.CodePermissionDenied, "priority_not_allowed_for_sender")
	}

	headers, err := extraHeaders(m.GetHeaders())
	if err != nil {
		return nil, err
	}
	if m.GetBypassSuppression() && prio != 1 {
		return nil, reason(connect.CodeInvalidArgument, "bypass_requires_critical")
	}

	recordOnly := false
	if p.Mode == token.Test {
		for _, r := range to {
			if !s.TestAllow[r] {
				recordOnly = true
			}
		}
	}

	fingerprint, err := proto.MarshalOptions{Deterministic: true}.Marshal(m)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, errors.New("marshal"))
	}
	res, err := st.Enqueue(ctx, store.NewMessage{
		AppID: p.AppID, ForAppID: owner.ID, TokenID: p.TokenID, Mode: string(p.Mode), IdempotencyKey: m.GetIdempotencyKey(),
		RequestHash: store.HashRequest(fingerprint), Priority: prio, RecordOnly: recordOnly, TraceCarrier: obs.Inject(ctx),
		FromAddr: from, FromName: fromName, ReplyTo: replyTo, Recipients: to, Subject: m.GetSubject(),
		HTML: m.GetHtml(), Text: m.GetText(), Tags: tags, Attachments: atts, Headers: headers,
		BypassSuppression: m.GetBypassSuppression(), HourlyLimit: owner.HourlyLimit, DailyLimit: owner.DailyLimit,
	})
	switch {
	case errors.Is(err, store.ErrIdempotencyConflict):
		return nil, reason(connect.CodeAlreadyExists, "idempotency_key_reused")
	case errors.Is(err, store.ErrHourlyLimit):
		s.Log.Warn("application hourly limit reached", slog.String("app", owner.Slug), slog.String("event", "rate.app_hourly_exceeded"))
		return nil, reason(connect.CodeResourceExhausted, "hourly_limit")
	case errors.Is(err, store.ErrDailyLimit):
		s.Log.Warn("application daily limit reached", slog.String("app", owner.Slug), slog.String("event", "rate.app_daily_exceeded"))
		return nil, reason(connect.CodeResourceExhausted, "daily_limit")
	case err != nil:
		s.Log.Error("enqueue failed", obs.Err(err), slog.String("app", owner.Slug), slog.String("event", "message.enqueue_error"))
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("store unavailable"))
	}
	if !res.Existing {
		s.Metrics.Message(ctx, owner.Slug, prio, res.Status)
		s.Log.InfoContext(ctx, "message queued", slog.String("event", "message."+res.Status), slog.String("message_id", res.ID.String()),
			slog.String("app", owner.Slug), slog.String("caller", p.AppSlug), slog.Int("priority", prio),
			slog.String("rcpt_domain", policy.DomainOf(to[0])), slog.Int("rcpt_count", len(to)), slog.String("token", token.Redact(p.TokenID)))
	}
	return &mailv1.SendResponse{MessageId: res.ID.String(), Status: statusOf(res.Status), Priority: mailv1.Priority(res.Priority)}, nil
}

func statusOf(s string) mailv1.Status {
	return map[string]mailv1.Status{
		store.StatusQueued: mailv1.Status_STATUS_QUEUED, store.StatusSending: mailv1.Status_STATUS_SENDING,
		store.StatusSent: mailv1.Status_STATUS_SENT, store.StatusDelivered: mailv1.Status_STATUS_DELIVERED,
		store.StatusBounced: mailv1.Status_STATUS_BOUNCED, store.StatusComplained: mailv1.Status_STATUS_COMPLAINED,
		store.StatusSuppressed: mailv1.Status_STATUS_SUPPRESSED, store.StatusRejected: mailv1.Status_STATUS_REJECTED,
		store.StatusFailed: mailv1.Status_STATUS_FAILED, store.StatusTest: mailv1.Status_STATUS_TEST,
	}[s]
}

func rfc3339(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func eventOf(e store.Event) *mailv1.Event {
	return &mailv1.Event{EventId: strconv.FormatInt(e.ID, 10), MessageId: e.MessageID.String(), Type: e.Type, Detail: e.Detail, OccurredAt: rfc3339(e.OccurredAt)}
}

// GetMessage implements MailService.GetMessage.
func (s *Server) GetMessage(ctx context.Context, req *connect.Request[mailv1.GetMessageRequest]) (*connect.Response[mailv1.GetMessageResponse], error) {
	p, err := s.auth(ctx, req.Header(), "read")
	if err != nil {
		return nil, err
	}
	id, err := uuid.Parse(req.Msg.GetMessageId())
	if err != nil {
		return nil, reason(connect.CodeInvalidArgument, "invalid_message_id")
	}
	v, err := s.Store.GetMessage(ctx, p.AppID, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, reason(connect.CodeNotFound, "message_not_found")
	}
	if err != nil {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("store unavailable"))
	}
	out := &mailv1.Message{
		MessageId: v.ID.String(), Status: statusOf(v.Status), Priority: mailv1.Priority(v.Priority), From: v.FromAddr,
		RecipientDomain: v.RecipientDomain, OnBehalfOf: v.ForAppSlug, Tags: v.Tags, CreatedAt: rfc3339(v.CreatedAt),
		SesMessageId: v.SESMessageID,
	}
	if v.ForAppSlug == p.AppSlug {
		out.OnBehalfOf = ""
	}
	if v.SentAt != nil {
		out.SentAt = rfc3339(*v.SentAt)
	}
	for _, e := range v.Events {
		out.Events = append(out.Events, eventOf(e))
	}
	return connect.NewResponse(&mailv1.GetMessageResponse{Message: out}), nil
}

// ListEvents implements MailService.ListEvents.
func (s *Server) ListEvents(ctx context.Context, req *connect.Request[mailv1.ListEventsRequest]) (*connect.Response[mailv1.ListEventsResponse], error) {
	p, err := s.auth(ctx, req.Header(), "read")
	if err != nil {
		return nil, err
	}
	var after int64
	if a := req.Msg.GetAfter(); a != "" {
		if after, err = strconv.ParseInt(a, 10, 64); err != nil || after < 0 {
			return nil, reason(connect.CodeInvalidArgument, "invalid_cursor")
		}
	}
	limit := int(req.Msg.GetLimit())
	if limit == 0 {
		limit = defaultEventLimit
	}
	if limit < 1 || limit > maxEventLimit {
		return nil, reason(connect.CodeInvalidArgument, "invalid_limit")
	}
	evs, err := s.Store.ListEvents(ctx, p.AppID, after, limit)
	if err != nil {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("store unavailable"))
	}
	out := &mailv1.ListEventsResponse{NextCursor: req.Msg.GetAfter()}
	for _, e := range evs {
		out.Events = append(out.Events, eventOf(e))
		out.NextCursor = strconv.FormatInt(e.ID, 10)
	}
	return connect.NewResponse(out), nil
}

// allowedHeaders are the extra headers an application may set, in their canonical spelling.
var allowedHeaders = map[string]string{
	"list-unsubscribe":      "List-Unsubscribe",
	"list-unsubscribe-post": "List-Unsubscribe-Post",
	"list-id":               "List-Id",
}

// attachmentType accepts "type/subtype" with at most one parameter, charset (e.g. "text/html; charset=utf-8", so a text
// attachment keeps its encoding), and returns it normalized (lower case). Anything else is refused.
func attachmentType(v string) (string, bool) {
	if strings.ContainsAny(v, "\r\n\x00") {
		return "", false
	}
	mt, params, err := mime.ParseMediaType(v)
	if err != nil || !ctypeRe.MatchString(mt) {
		return "", false
	}
	switch len(params) {
	case 0:
		return mt, true
	case 1:
		cs, ok := params["charset"]
		cs = strings.ToLower(cs)
		if !ok || !charsetRe.MatchString(cs) {
			return "", false
		}
		return mime.FormatMediaType(mt, map[string]string{"charset": cs}), true
	}
	return "", false
}

// extraHeaders validates the request's extra headers against the allow-list (header injection: values are single
// lines; List-Unsubscribe-Post is fixed by RFC 8058).
func extraHeaders(in map[string]string) (map[string]string, error) {
	out := map[string]string{}
	for k, v := range in {
		name, ok := allowedHeaders[strings.ToLower(strings.TrimSpace(k))]
		if !ok {
			return nil, reason(connect.CodeInvalidArgument, "header_not_allowed")
		}
		if v == "" || !cleanText(v, 1000) {
			return nil, reason(connect.CodeInvalidArgument, "invalid_header_value")
		}
		if name == "List-Unsubscribe-Post" && v != "List-Unsubscribe=One-Click" {
			return nil, reason(connect.CodeInvalidArgument, "invalid_header_value")
		}
		out[name] = v
	}
	return out, nil
}

// RemoveSuppression implements MailService.RemoveSuppression: the user asked to resume delivery. It needs the
// dedicated scope suppressions:write (not in default tokens) and a live token; it lifts only bounce entries and only
// for sender domains no other application sends from (store.Unsuppress). Complaints are an operator's decision.
func (s *Server) RemoveSuppression(ctx context.Context, req *connect.Request[mailv1.RemoveSuppressionRequest]) (*connect.Response[mailv1.RemoveSuppressionResponse], error) {
	p, err := s.auth(ctx, req.Header(), "suppressions:write")
	if err != nil {
		return nil, err
	}
	if p.Mode != token.Live {
		return nil, reason(connect.CodePermissionDenied, "live_token_required")
	}
	addr, err := policy.NormalizeAddress(req.Msg.GetAddress())
	if err != nil {
		return nil, reason(connect.CodeInvalidArgument, "invalid_address")
	}
	n, err := s.Store.Unsuppress(ctx, p.AppSlug, addr)
	if err != nil {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("store unavailable"))
	}
	s.Log.InfoContext(ctx, "suppression removed", slog.String("event", "suppression.removed"), slog.String("app", p.AppSlug),
		slog.String("token", token.Redact(p.TokenID)), slog.String("rcpt_domain", policy.DomainOf(addr)), slog.Int("removed", n))
	return connect.NewResponse(&mailv1.RemoveSuppressionResponse{Removed: int32(n)}), nil
}

// GetSuppression implements MailService.GetSuppression: whether addr is suppressed for the caller's own sender
// domains, and why (an application's admin page shows it). Read-only, so scope read and any token mode. It sees only
// the domains RemoveSuppression may touch (store.Suppressions); a shared domain's or another application's entry is
// never returned, so the answer says nothing about the address elsewhere.
func (s *Server) GetSuppression(ctx context.Context, req *connect.Request[mailv1.GetSuppressionRequest]) (*connect.Response[mailv1.GetSuppressionResponse], error) {
	p, err := s.auth(ctx, req.Header(), "read")
	if err != nil {
		return nil, err
	}
	addr, err := policy.NormalizeAddress(req.Msg.GetAddress())
	if err != nil {
		return nil, reason(connect.CodeInvalidArgument, "invalid_address")
	}
	list, err := s.Store.Suppressions(ctx, p.AppSlug, addr)
	if err != nil {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("store unavailable"))
	}
	out := &mailv1.GetSuppressionResponse{}
	for _, e := range list {
		v := &mailv1.Suppression{SenderDomain: e.SenderDomain, Reason: e.Reason, CreatedAt: rfc3339(e.CreatedAt)}
		if e.ExpiresAt != nil {
			v.ExpiresAt = rfc3339(*e.ExpiresAt)
		}
		out.Suppressions = append(out.Suppressions, v)
	}
	return connect.NewResponse(out), nil
}
