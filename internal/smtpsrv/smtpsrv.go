// Package smtpsrv is the service's SMTP submission endpoint for applications that cannot use the SDK (SSO).
//
// STARTTLS is required before AUTH (go-smtp refuses AUTH on a plain connection). AUTH PLAIN: the user name is the
// token id (oobk_..., or kbmk_... from earlier releases), the password the token secret (oobs_... or kbms_...). The
// envelope sender (MAIL FROM) and the From header must be the same address; recipients come from the envelope (RCPT TO). The message is parsed and goes through the
// same Submit path as the gRPC API, so every rule (sender policy, limits, test mode, idempotency) is shared.
//
// Every envelope recipient must also be in the To or Cc header: the rebuilt message lists all recipients in To, so a
// Bcc recipient would be disclosed to the others. Bcc is refused (550); SSO sends one recipient per message.
//
// Relay (a token with the relay scope: a mail server's outgoing human mail) is a different path. The message is not parsed
// or rebuilt: it goes to SES byte for byte, to the envelope recipients (Bcc works), during the DATA command, and the
// answer is SES's: 250 sent, 554 refused (the client returns it to the sender), 451 try later. Nothing is queued or
// stored. The envelope sender (or, for a null reverse-path, the From header) and the From header must be addresses the
// application's sender rules allow, and each Reply-To, Mail-Reply-To and Mail-Followup-To address one its Reply-To
// policy allows; a recipient with a permanent suppression is refused at RCPT TO (550 5.1.1).
package smtpsrv

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net/mail"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/emersion/go-sasl"
	"github.com/emersion/go-smtp"

	mailv1 "github.com/kodbrew/openoutbox/gen/openoutbox/v1"
	"github.com/kodbrew/openoutbox/internal/api"
	"github.com/kodbrew/openoutbox/internal/mimeparse"
	"github.com/kodbrew/openoutbox/internal/obs"
	"github.com/kodbrew/openoutbox/internal/policy"
	"github.com/kodbrew/openoutbox/internal/ses"
	"github.com/kodbrew/openoutbox/internal/store"
	"github.com/kodbrew/openoutbox/internal/token"
)

// MaxAuthFailures closes a connection after this many failed AUTH attempts.
const MaxAuthFailures = 3

// Backend wires the SMTP server to authentication and submission.
type Backend struct {
	// Auth checks a token id and secret.
	Auth func(ctx context.Context, id, secret string) (store.Principal, error)
	// Submit queues a parsed message (api.Server.Submit).
	Submit func(ctx context.Context, p store.Principal, m *mailv1.SendRequest) (*mailv1.SendResponse, error)
	Log    *slog.Logger
	// Timeout bounds one AUTH or DATA backend call.
	Timeout time.Duration
	Metrics obs.Metrics // zero value: no-op

	// Relay entry points (api.Server); nil turns the relay off (a relay token is then refused at MAIL FROM).
	RelaySender func(ctx context.Context, p store.Principal, addr string) error
	// RelayReplyTo returns the check of each Reply-To address against the application's Reply-To policy, or a nil
	// check when the policy accepts any (the reply fields are then not parsed); a nil RelayReplyTo skips the check.
	RelayReplyTo func(ctx context.Context, p store.Principal) (func(addr string) error, error)
	RelayBlocked func(ctx context.Context, from, rcpt string) (bool, error)
	Relay        func(ctx context.Context, p store.Principal, m api.RelayMessage) (api.RelayResult, error)
	// RelayMaxRcpts caps the recipients of one relay transaction (default RelayMaxRcpts): one SES call is one burst of
	// that many recipients against the shared account rate. The client sends the rest in later transactions.
	RelayMaxRcpts int
}

func (b *Backend) relayMaxRcpts() int {
	if b.RelayMaxRcpts > 0 {
		return min(b.RelayMaxRcpts, MaxRecipients)
	}
	return RelayMaxRcpts
}

func (b *Backend) NewSession(c *smtp.Conn) (smtp.Session, error) {
	return &session{b: b, conn: c}, nil
}

type session struct {
	b         *Backend
	conn      *smtp.Conn
	p         *store.Principal
	failures  int
	from      string
	mailSeen  bool // MAIL FROM accepted (from is empty for a relay's null reverse-path)
	rcpts     []string
	rcptSeen  map[string]bool
	submitted int
}

var _ smtp.AuthSession = (*session)(nil)

func smtpErr(code int, enh smtp.EnhancedCode, msg string) *smtp.SMTPError {
	return &smtp.SMTPError{Code: code, EnhancedCode: enh, Message: msg}
}

func (s *session) ctx() (context.Context, context.CancelFunc) {
	t := s.b.Timeout
	if t == 0 {
		t = 30 * time.Second
	}
	return context.WithTimeout(context.Background(), t)
}

func (s *session) AuthMechanisms() []string { return []string{sasl.Plain} }

func (s *session) Auth(mech string) (sasl.Server, error) {
	if mech != sasl.Plain {
		return nil, smtp.ErrAuthUnknownMechanism
	}
	return sasl.NewPlainServer(func(identity, username, password string) error {
		if identity != "" && identity != username {
			return smtp.ErrAuthFailed
		}
		ctx, cancel := s.ctx()
		defer cancel()
		p, err := s.b.Auth(ctx, username, password)
		if err != nil {
			s.failures++
			tok := "invalid"
			if _, perr := token.ParseID(username); perr == nil {
				tok = token.Redact(username)
			}
			s.b.Log.Warn("smtp auth failed", slog.String("event", "smtp.auth_failed"), slog.String("token", tok),
				slog.Int("failures", s.failures))
			if s.failures >= MaxAuthFailures {
				go func() { time.Sleep(100 * time.Millisecond); _ = s.conn.Close() }()
			}
			if errors.Is(err, store.ErrUnauthenticated) {
				return smtp.ErrAuthFailed
			}
			return smtpErr(454, smtp.EnhancedCode{4, 7, 0}, "Temporary authentication failure")
		}
		s.p = &p
		return nil
	}), nil
}

func (s *session) relay() bool { return s.p != nil && s.p.Has("relay") }

func (s *session) Mail(from string, _ *smtp.MailOptions) error {
	if s.p == nil {
		return smtp.ErrAuthRequired
	}
	if s.relay() {
		return s.relayMail(from)
	}
	a, err := policy.NormalizeAddress(from)
	if err != nil {
		s.log("smtp sender refused", "invalid_mail_from", "")
		return smtpErr(553, smtp.EnhancedCode{5, 1, 7}, "Invalid sender address")
	}
	s.from, s.mailSeen = a, true
	return nil
}

func (s *session) Rcpt(to string, _ *smtp.RcptOptions) error {
	if !s.mailSeen {
		return smtpErr(503, smtp.EnhancedCode{5, 5, 1}, "MAIL FROM first")
	}
	a, err := policy.NormalizeAddress(to)
	if err != nil {
		s.log("smtp recipient refused", "invalid_rcpt", "")
		return smtpErr(553, smtp.EnhancedCode{5, 1, 3}, "Invalid recipient address")
	}
	if s.relay() && s.from != "" {
		if err := s.relayRcpt(a); err != nil {
			return err
		}
	}
	if s.relay() && len(s.rcpts) >= s.b.relayMaxRcpts() && !s.rcptSeen[a] {
		return smtpErr(452, smtp.EnhancedCode{4, 5, 3}, "Too many recipients in one transaction, send the rest later")
	}
	if s.rcptSeen == nil {
		s.rcptSeen = map[string]bool{}
	}
	if !s.rcptSeen[a] {
		s.rcptSeen[a] = true
		s.rcpts = append(s.rcpts, a)
	}
	return nil
}

func idempotencyKey(tokenID, messageID string) string {
	if messageID == "" {
		b := make([]byte, 16)
		_, _ = rand.Read(b)
		return "smtp-" + hex.EncodeToString(b)
	}
	sum := sha256.Sum256([]byte(tokenID + "\x00" + messageID))
	return "smtp-" + hex.EncodeToString(sum[:16])
}

// reply maps a Submit reason to an SMTP answer.
func reply(reason string) *smtp.SMTPError {
	switch {
	case reason == "hourly_limit" || reason == "daily_limit":
		return smtpErr(451, smtp.EnhancedCode{4, 7, 1}, "Sending limit reached, try again later")
	case reason == "domain_not_ready":
		return smtpErr(451, smtp.EnhancedCode{4, 3, 0}, "Sender domain not ready, try again later")
	case reason == "default_from_not_allowed":
		return smtpErr(550, smtp.EnhancedCode{5, 7, 1}, "The application's default From address is no longer allowed by its sender rules")
	case reason == "priority_not_allowed_for_sender":
		return smtpErr(550, smtp.EnhancedCode{5, 7, 1},
			"The sender rule for this address does not allow the application's priority for SMTP mail")
	case reason == "reply_to_not_allowed":
		return smtpErr(550, smtp.EnhancedCode{5, 7, 1}, "Reply-To address not allowed for this application")
	case reason == "sender_not_allowed" || reason == "sender_reserved" || reason == "on_behalf_of_not_allowed" ||
		strings.HasPrefix(reason, "missing_scope"):
		return smtpErr(550, smtp.EnhancedCode{5, 7, 1}, "Sender not allowed for this token")
	case reason == "idempotency_key_reused":
		return smtpErr(554, smtp.EnhancedCode{5, 6, 0}, "Message-ID reused with different content")
	case reason == "attachments_too_large":
		return smtpErr(552, smtp.EnhancedCode{5, 3, 4}, "Message too large")
	case strings.HasPrefix(reason, "invalid_") || reason == "missing_body" || strings.HasPrefix(reason, "too_many"):
		return smtpErr(554, smtp.EnhancedCode{5, 6, 0}, "Message refused: "+reason)
	}
	return smtpErr(451, smtp.EnhancedCode{4, 3, 0}, "Temporary failure, try again later")
}

func (s *session) Data(r io.Reader) error {
	if s.p == nil {
		return smtp.ErrAuthRequired
	}
	if !s.mailSeen || len(s.rcpts) == 0 {
		return smtpErr(503, smtp.EnhancedCode{5, 5, 1}, "MAIL FROM and RCPT TO first")
	}
	if s.relay() {
		return s.relayData(r)
	}
	cr := &countReader{r: r}
	msg, err := mimeparse.Parse(cr)
	_, _ = io.Copy(io.Discard, cr) // r must be consumed before Data returns
	if cr.n > MaxMessageBytes {
		s.log("smtp message refused", "too_large", "")
		return smtpErr(552, smtp.EnhancedCode{5, 3, 4}, "Message too large")
	}
	if err != nil {
		s.log("smtp message refused", "parse", "")
		return smtpErr(554, smtp.EnhancedCode{5, 6, 0}, "Message refused: "+err.Error())
	}
	if hf, err := policy.NormalizeAddress(msg.FromAddr); err != nil || hf != s.from {
		s.log("smtp message refused", "from_mismatch", "")
		return smtpErr(550, smtp.EnhancedCode{5, 7, 1}, "From header must match the envelope sender")
	}
	inHeaders := map[string]bool{}
	for _, a := range msg.HeaderRcpts {
		inHeaders[a] = true
	}
	for _, rc := range s.rcpts {
		if !inHeaders[rc] {
			s.log("smtp message refused", "bcc_not_supported", "")
			return smtpErr(550, smtp.EnhancedCode{5, 7, 1}, "Bcc is not supported: every recipient must be in To or Cc")
		}
	}
	req := &mailv1.SendRequest{
		IdempotencyKey: idempotencyKey(s.p.TokenID, msg.MessageID),
		From:           &mailv1.Address{Email: s.from, Name: msg.FromName},
		Subject:        msg.Subject, Text: msg.Text, Html: msg.HTML,
		Tags:    map[string]string{ses.TagVia: "smtp"},
		Headers: msg.Extra, // validated against the allow-list by Submit
	}
	if msg.ReplyTo != "" {
		req.ReplyTo = &mailv1.Address{Email: msg.ReplyTo}
	}
	for _, rc := range s.rcpts {
		req.To = append(req.To, &mailv1.Address{Email: rc})
	}
	for _, a := range msg.Attachments {
		req.Attachments = append(req.Attachments, &mailv1.Attachment{Filename: a.Filename, ContentType: a.ContentType, Content: a.Content})
	}
	ctx, cancel := s.ctx()
	defer cancel()
	res, err := s.b.Submit(ctx, *s.p, req)
	if err != nil {
		reason := "unavailable"
		var ce *connect.Error
		if errors.As(err, &ce) && ce.Code() != connect.CodeUnavailable && ce.Code() != connect.CodeInternal {
			reason = ce.Message()
		}
		s.log("smtp message refused", reason, "")
		return reply(reason)
	}
	s.submitted++
	s.log("smtp message accepted", "", res.MessageId)
	return nil
}

func (s *session) log(msg, reason, messageID string) {
	attrs := []any{slog.String("event", "smtp."+map[bool]string{true: "accepted", false: "refused"}[reason == ""]),
		slog.String("app", s.p.AppSlug), slog.String("token", token.Redact(s.p.TokenID)), slog.Int("rcpt_count", len(s.rcpts))}
	if len(s.rcpts) > 0 {
		attrs = append(attrs, slog.String("rcpt_domain", policy.DomainOf(s.rcpts[0])))
	}
	result := "accepted"
	if reason != "" {
		result = "refused"
	}
	s.b.Metrics.SMTP(context.Background(), result)
	if reason != "" {
		attrs = append(attrs, slog.String("reason", reason))
		s.b.Log.Warn(msg, attrs...)
		return
	}
	s.b.Log.Info(msg, append(attrs, slog.String("message_id", messageID))...)
}

func (s *session) Reset() {
	s.from, s.mailSeen, s.rcpts, s.rcptSeen = "", false, nil, nil
}

type countReader struct {
	r io.Reader
	n int64
}

func (c *countReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// relayMail checks the envelope sender of a relay transaction. A null reverse-path (DSN, auto-reply) is accepted; its
// From header is checked at DATA instead.
func (s *session) relayMail(from string) error {
	if s.b.Relay == nil {
		s.log("smtp sender refused", "relay_disabled", "")
		return smtpErr(550, smtp.EnhancedCode{5, 7, 1}, "Relay is not enabled")
	}
	a := ""
	if from != "" {
		var err error
		if a, err = policy.NormalizeAddress(from); err != nil {
			s.log("smtp sender refused", "invalid_mail_from", "")
			return smtpErr(553, smtp.EnhancedCode{5, 1, 7}, "Invalid sender address")
		}
		if err := s.relaySender(a); err != nil {
			return err
		}
	}
	s.from, s.mailSeen = a, true
	return nil
}

func (s *session) relaySender(addr string) error {
	ctx, cancel := s.ctx()
	defer cancel()
	if err := s.b.RelaySender(ctx, *s.p, addr); err != nil {
		r := "unavailable"
		var ce *connect.Error
		if errors.As(err, &ce) && ce.Code() != connect.CodeUnavailable {
			r = ce.Message()
		}
		s.log("smtp sender refused", r, "")
		return reply(r)
	}
	return nil
}

// relayReplyTo checks the addresses of the message's reply fields against the application's Reply-To policy.
func (s *session) relayReplyTo(h mail.Header) error {
	present := false
	for _, field := range replyFields {
		present = present || len(h[field]) > 0
	}
	if !present {
		return nil
	}
	ctx, cancel := s.ctx()
	defer cancel()
	refused := func(err error) error {
		r := "unavailable"
		var ce *connect.Error
		if errors.As(err, &ce) && ce.Code() != connect.CodeUnavailable {
			r = ce.Message()
		}
		s.log("smtp message refused", r, "")
		return reply(r)
	}
	check, err := s.b.RelayReplyTo(ctx, *s.p)
	if err != nil {
		return refused(err)
	}
	if check == nil { // mode any: the fields go out unread, as before the policy existed
		return nil
	}
	for _, field := range replyFields {
		for _, v := range h[field] {
			list, err := mail.ParseAddressList(v)
			if err != nil || len(list) == 0 {
				s.log("smtp message refused", "invalid_"+strings.ReplaceAll(strings.ToLower(field), "-", "_"), "")
				return smtpErr(554, smtp.EnhancedCode{5, 6, 0}, "Message refused: invalid "+field+" header")
			}
			for _, a := range list {
				if err := check(a.Address); err != nil {
					return refused(err)
				}
			}
		}
	}
	return nil
}

func (s *session) relayRcpt(rcpt string) error {
	ctx, cancel := s.ctx()
	defer cancel()
	blocked, err := s.b.RelayBlocked(ctx, s.from, rcpt)
	if err != nil {
		s.log("smtp recipient deferred", "unavailable", "")
		return smtpErr(451, smtp.EnhancedCode{4, 3, 0}, "Temporary failure, try again later")
	}
	if blocked {
		s.log("smtp recipient refused", "suppressed", "")
		return smtpErr(550, smtp.EnhancedCode{5, 1, 1},
			"Recipient suppressed after a hard bounce or a complaint; ask postmaster to lift it")
	}
	return nil
}

// replyFields are the header fields that direct replies, in their canonical spelling (net/textproto).
var replyFields = []string{"Reply-To", "Mail-Reply-To", "Mail-Followup-To"}

// relayData reads the message as it is, checks its From header and hands it to the relay.
func (s *session) relayData(r io.Reader) error {
	raw, err := io.ReadAll(r) // the server's MaxMessageBytes (SIZE) bounds it
	if err != nil {
		s.log("smtp message refused", "too_large", "")
		return smtpErr(552, smtp.EnhancedCode{5, 3, 4}, "Message too large")
	}
	hdr, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		s.log("smtp message refused", "parse", "")
		return smtpErr(554, smtp.EnhancedCode{5, 6, 0}, "Message refused: malformed header")
	}
	// One From field with one address, at most one Sender: a second field could be what a reader displays.
	if len(hdr.Header["From"]) != 1 || len(hdr.Header["Sender"]) > 1 {
		s.log("smtp message refused", "duplicate_header", "")
		return smtpErr(554, smtp.EnhancedCode{5, 6, 0}, "Message refused: one From and at most one Sender header")
	}
	froms, err := hdr.Header.AddressList("From")
	if err != nil || len(froms) != 1 {
		s.log("smtp message refused", "invalid_from", "")
		return smtpErr(554, smtp.EnhancedCode{5, 6, 0}, "Message refused: one From address is required")
	}
	headerFrom, err := policy.NormalizeAddress(froms[0].Address)
	if err != nil {
		s.log("smtp message refused", "invalid_from", "")
		return smtpErr(554, smtp.EnhancedCode{5, 6, 0}, "Message refused: invalid From address")
	}
	if headerFrom != s.from {
		if err := s.relaySender(headerFrom); err != nil {
			return err
		}
	}
	// Every other originator field a reader may be shown must pass the same rules.
	for _, field := range []string{"Sender", "Resent-From", "Resent-Sender"} {
		for _, v := range hdr.Header[field] {
			list, err := mail.ParseAddressList(v)
			if err != nil || len(list) == 0 {
				s.log("smtp message refused", "invalid_"+strings.ToLower(field), "")
				return smtpErr(554, smtp.EnhancedCode{5, 6, 0}, "Message refused: invalid "+field+" header")
			}
			for _, a := range list {
				n, err := policy.NormalizeAddress(a.Address)
				if err != nil {
					return smtpErr(554, smtp.EnhancedCode{5, 6, 0}, "Message refused: invalid "+field+" header")
				}
				if n != s.from && n != headerFrom {
					if err := s.relaySender(n); err != nil {
						return err
					}
				}
			}
		}
	}
	// Every address replies may be directed to (Reply-To, and the Mail-Reply-To and Mail-Followup-To fields mail
	// readers also honour) must pass the application's Reply-To policy, as in a submitted message.
	if s.b.RelayReplyTo != nil {
		if err := s.relayReplyTo(hdr.Header); err != nil {
			return err
		}
	}
	rcpts := s.rcpts
	if s.from == "" { // null reverse-path: recipients were not checked at RCPT TO
		s.from = headerFrom
		kept := rcpts[:0:0]
		for _, rc := range rcpts {
			if err := s.relayRcpt(rc); err == nil {
				kept = append(kept, rc)
			}
		}
		s.from = ""
		if len(kept) == 0 {
			return smtpErr(550, smtp.EnhancedCode{5, 1, 1}, "Every recipient is suppressed")
		}
		rcpts = kept
	}
	ctx, cancel := context.WithTimeout(context.Background(), RelaySendTimeout)
	defer cancel()
	res, err := s.b.Relay(ctx, *s.p, api.RelayMessage{EnvelopeFrom: s.from, HeaderFrom: headerFrom, Rcpts: rcpts,
		MessageID: strings.TrimSpace(hdr.Header.Get("Message-Id")), Raw: raw})
	if err != nil {
		s.b.Log.Error("relay error", obs.Err(err), slog.String("event", "relay.error"), slog.String("app", s.p.AppSlug))
	}
	switch res {
	case api.RelaySent:
		s.submitted++
		s.log("smtp message accepted", "", "")
		return nil
	case api.RelayRejected:
		s.log("smtp message refused", "ses_rejected", "")
		return smtpErr(554, smtp.EnhancedCode{5, 7, 1}, "Message refused by the sending service")
	case api.RelayTooLarge:
		s.log("smtp message refused", "too_many_for_daily_limit", "")
		return smtpErr(554, smtp.EnhancedCode{5, 5, 3}, "Too many recipients: more than the relay may send to in 24 hours")
	}
	s.log("smtp message deferred", "deferred", "")
	return smtpErr(451, smtp.EnhancedCode{4, 3, 0}, "Temporary failure, try again later")
}

func (s *session) Logout() error { return nil }
