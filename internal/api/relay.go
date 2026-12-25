package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"slices"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"

	"github.com/kodbrew/openoutbox/internal/obs"
	"github.com/kodbrew/openoutbox/internal/policy"
	"github.com/kodbrew/openoutbox/internal/ses"
	"github.com/kodbrew/openoutbox/internal/store"
	"github.com/kodbrew/openoutbox/internal/token"
)

// RelayMessage is one SMTP relay transaction (a mail server's outgoing human mail, e.g. Stalwart): the envelope and the message exactly as
// received. It is sent to SES during the transaction and never stored.
type RelayMessage struct {
	EnvelopeFrom string   // normalised; empty for a null reverse-path (a DSN or an auto-reply)
	HeaderFrom   string   // normalised From header address (exactly one)
	Rcpts        []string // normalised envelope recipients (at most 50: go-smtp answers 452 past the limit)
	MessageID    string   // Message-ID header, for idempotency of SMTP retries
	Raw          []byte
}

// RelayResult tells the SMTP layer how to answer DATA.
type RelayResult int

const (
	RelaySent     RelayResult = iota // 250: SES took it (or an earlier attempt did)
	RelayDeferred                    // 451: nothing sent, try again later
	RelayRejected                    // 554: SES refused this message; the client returns it to the sender
)

func relayReason(err error) *connect.Error {
	switch {
	case errors.Is(err, policy.ErrSenderReserved):
		return reason(connect.CodePermissionDenied, "sender_reserved")
	case errors.Is(err, policy.ErrDomainNotReady):
		return reason(connect.CodeFailedPrecondition, "domain_not_ready")
	case errors.Is(err, policy.ErrPriorityNotAllowed):
		return reason(connect.CodePermissionDenied, "priority_not_allowed_for_sender")
	}
	return reason(connect.CodePermissionDenied, "sender_not_allowed")
}

// RelaySender checks that a relay token may send from addr (the envelope sender or the From header). The relay uses
// the same sender rules as the API: the mail server's application holds one domain rule per mail domain. Relay mail
// has the relay priority, which the rule deciding for addr must allow.
func (s *Server) RelaySender(ctx context.Context, p store.Principal, addr string) error {
	if !p.Has("relay") {
		return reason(connect.CodePermissionDenied, "missing_scope_relay")
	}
	pol, err := s.Store.SenderPolicy(ctx, p.AppSlug)
	if err != nil {
		return connect.NewError(connect.CodeUnavailable, errors.New("store unavailable"))
	}
	if err := pol.Check(addr); err != nil {
		return relayReason(err)
	}
	if err := pol.CheckPriority(addr, relayPriority(p)); err != nil {
		return relayReason(err)
	}
	return nil
}

// relayPriority is the priority of every relay message of a token's application: its default, lowered to its ceiling.
func relayPriority(p store.Principal) int { return max(p.DefaultPriority, p.MaxPriority) }

// RelayReplyTo returns the check of the application's Reply-To policy for the addresses of a relay message's reply
// fields, as the API applies it (reply_to_not_allowed). It returns a nil check for an application on mode any: the
// relay then does not parse those fields at all, as before the policy, since a relayed message goes out as it is.
func (s *Server) RelayReplyTo(ctx context.Context, p store.Principal) (func(addr string) error, error) {
	pol, err := s.Store.SenderPolicy(ctx, p.AppSlug)
	if err != nil {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("store unavailable"))
	}
	if pol.AnyReplyTo() {
		return nil, nil
	}
	return func(addr string) error {
		if err := pol.CheckReplyTo(addr); err != nil {
			return reason(connect.CodePermissionDenied, "reply_to_not_allowed")
		}
		return nil
	}, nil
}

// RelayRecipientBlocked reports whether rcpt has a permanent suppression (hard bounce, complaint) for the sender's
// domain. Transient suppressions do not stop human mail.
func (s *Server) RelayRecipientBlocked(ctx context.Context, from, rcpt string) (bool, error) {
	return s.Store.PermanentlySuppressed(ctx, rcpt, policy.DomainOf(from))
}

// relayKey is the idempotency key of a relay transaction: the same message to the same recipients (an SMTP retry after
// a lost reply) is sent once. A message without a Message-ID cannot be recognised and gets a random key.
func relayKey(tokenID, messageID string, rcpts []string) string {
	if messageID == "" {
		b := make([]byte, 16)
		_, _ = rand.Read(b)
		return "relay-" + hex.EncodeToString(b)
	}
	sorted := slices.Sorted(slices.Values(rcpts))
	h := sha256.New()
	for _, part := range append([]string{tokenID, messageID}, sorted...) {
		h.Write([]byte(part))
		h.Write([]byte{0})
	}
	return "relay-" + hex.EncodeToString(h.Sum(nil)[:16])
}

// Relay records and sends one relay message. The sender rules were checked at MAIL FROM and for the From header by the
// caller; the application's hourly and daily limits apply here. Errors are store or configuration failures (451).
func (s *Server) Relay(ctx context.Context, p store.Principal, m RelayMessage) (RelayResult, error) {
	if !p.Has("relay") {
		return RelayRejected, reason(connect.CodePermissionDenied, "missing_scope_relay")
	}
	if s.Sender == nil {
		return RelayDeferred, errors.New("relay: no SES sender configured")
	}
	owner, err := s.Store.AppBySlug(ctx, p.AppSlug)
	if err != nil {
		return RelayDeferred, err
	}
	sesFrom := m.EnvelopeFrom
	if sesFrom == "" {
		sesFrom = m.HeaderFrom // SES needs a verified identity; it sets the bounce address (send.<domain>) itself
	}
	recordOnly := false
	if p.Mode == token.Test {
		for _, r := range m.Rcpts {
			if !s.TestAllow[r] {
				recordOnly = true
			}
		}
	}
	key := relayKey(p.TokenID, m.MessageID, m.Rcpts)
	prio := relayPriority(p)
	nm := store.NewMessage{
		AppID: p.AppID, ForAppID: owner.ID, TokenID: p.TokenID, Mode: string(p.Mode), IdempotencyKey: key,
		RequestHash: store.HashRequest([]byte(key)), Priority: prio, RecordOnly: recordOnly, Relay: true,
		TraceCarrier: obs.Inject(ctx), FromAddr: sesFrom, Recipients: m.Rcpts,
		Tags: map[string]string{ses.TagVia: "relay"}, HourlyLimit: owner.HourlyLimit, DailyLimit: owner.DailyLimit,
	}
	attrs := []any{slog.String("app", owner.Slug), slog.String("token", token.Redact(p.TokenID)), slog.Int("priority", prio),
		slog.String("rcpt_domain", policy.DomainOf(m.Rcpts[0])), slog.Int("rcpt_count", len(m.Rcpts)), slog.Int("size", len(m.Raw))}
	// The message is recorded as being sent only when its turn has come, right before the call to SES: one that is
	// refused or waits leaves no record that a retry could take for a sent message.
	res, found, err := s.Store.Check(ctx, nm)
	if err == nil && !found && !recordOnly {
		// The relay's own reputation gate: unlike an application's CRITICAL mail, human mail stops when the relay itself
		// bounces or draws complaints (a compromised mailbox), so it cannot harm the shared account. The mail server keeps it queued.
		if owner.ReputationPaused {
			s.Log.WarnContext(ctx, "relay paused by its reputation gate", append(attrs, slog.String("event", "relay.reputation_paused"))...)
			return RelayDeferred, nil
		}
		if s.Control != nil {
			if answer, err := s.relayShare(ctx, len(m.Rcpts), attrs); answer != RelaySent || err != nil {
				return answer, err
			}
		}
	}
	if err == nil && !found {
		if res, err = s.Store.Enqueue(ctx, nm); err != nil && res.ID != uuid.Nil {
			s.abortRelay(ctx, res.ID) // it may be stored, but was not sent
		}
	}
	switch {
	case errors.Is(err, store.ErrHourlyLimit), errors.Is(err, store.ErrDailyLimit):
		s.Log.WarnContext(ctx, "relay limit reached", append(attrs, slog.String("event", "rate.app_limit_exceeded"))...)
		return RelayDeferred, nil
	case err != nil:
		return RelayDeferred, err
	}
	attrs = append(attrs, slog.String("message_id", res.ID.String()))
	if res.Existing { // an SMTP retry of a transaction already finished
		switch res.Status {
		case store.StatusSending:
			return RelayDeferred, nil // still in flight on another connection
		case store.StatusRejected:
			return RelayRejected, nil
		}
		// sent, or failed with an unknown outcome (the replica stopped during the SES call): a duplicate is worse
		s.Log.InfoContext(ctx, "relay retry of a finished message", append(attrs, slog.String("event", "relay.duplicate"),
			slog.String("status", res.Status))...)
		return RelaySent, nil
	}
	if res.Status == store.StatusTest {
		s.Log.InfoContext(ctx, "relay message recorded (test token)", append(attrs, slog.String("event", "message.test"))...)
		return RelaySent, nil
	}

	sesID, err := s.Sender.Send(ctx, ses.Raw{From: sesFrom, To: m.Rcpts, Data: m.Raw, ConfigurationSet: s.relayConfigSet(owner.Slug),
		Tags: map[string]string{ses.TagApp: owner.Slug, ses.TagMessage: res.ID.String()}})
	if err == nil {
		s.Metrics.Message(ctx, owner.Slug, prio, store.StatusSent)
		s.Log.InfoContext(ctx, "relay message sent", append(attrs, slog.String("event", "message.sent"), slog.String("ses_message_id", sesID))...)
		s.record(ctx, "relay-sent", func(ctx context.Context) error {
			err := s.Store.MarkSent(ctx, res.ID, res.ID, sesID)
			if errors.Is(err, store.ErrNotFound) { // this replica was frozen until after the sweep
				s.notRecorded(ctx, res.ID, sesID, "its claim was over", nil)
				return nil
			}
			return err
		}, func(err error) { s.notRecorded(ctx, res.ID, sesID, "the database did not take it", err) })
		return RelaySent, nil
	}
	dbctx := context.WithoutCancel(ctx) // the outcome must be recorded even if the client hangs up
	kind := ses.KindOf(err)
	attrs = append(attrs, obs.Err(err), slog.String("ses_error", kind.String()))
	if kind == ses.KindRejected {
		s.Metrics.Message(ctx, owner.Slug, prio, store.StatusRejected)
		s.Log.WarnContext(ctx, "relay message rejected by ses", append(attrs, slog.String("event", "message.rejected"))...)
		return RelayRejected, s.Store.Fail(dbctx, res.ID, res.ID, store.StatusRejected, err.Error())
	}
	if s.Control != nil {
		now := time.Now()
		var cerr error
		switch kind {
		case ses.KindThrottled, ses.KindAccount:
			_, cerr = s.Control.Throttle(dbctx, now)
		case ses.KindQuota:
			_, cerr = s.Control.AccountQuota(dbctx, now, now.Add(time.Hour))
		}
		if cerr != nil {
			s.Log.ErrorContext(ctx, "sending state not written", obs.Err(cerr), slog.String("event", "sender.control_write_failed"))
		}
	}
	s.Log.WarnContext(ctx, "relay message deferred", append(attrs, slog.String("event", "relay.deferred"))...)
	s.abortRelay(ctx, res.ID)
	return RelayDeferred, nil
}

func (s *Server) notRecorded(ctx context.Context, id uuid.UUID, sesID, why string, err error) {
	attrs := []any{slog.String("message_id", id.String()), slog.String("ses_message_id", sesID), slog.String("event", "message.sent_not_recorded")}
	if err != nil {
		attrs = append(attrs, obs.Err(err))
	}
	s.Log.WarnContext(ctx, "message accepted by ses but not recorded as sent: "+why, attrs...)
}

// abortRelay removes the record of a message that SES did not take: a record left in "sending" would end as "outcome
// unknown", and the client's retry would be answered as sent.
func (s *Server) abortRelay(ctx context.Context, id uuid.UUID) {
	s.record(ctx, "relay-abort", func(ctx context.Context) error { return s.Store.AbortRelay(ctx, id) }, func(err error) {
		s.Log.ErrorContext(ctx, "relay message not sent, its record was not removed", obs.Err(err),
			slog.String("message_id", id.String()), slog.String("event", "relay.abort_failed"))
	})
}

// record writes what became of a message, whether the client is still there or not. While the database is away it goes on
// trying in the background, so that the client does not wait for it.
func (s *Server) record(ctx context.Context, job string, write func(context.Context) error, failed func(error)) {
	ctx = context.WithoutCancel(ctx)
	first, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if write(first) == nil {
		return
	}
	obs.Go(ctx, job, func(ctx context.Context) {
		if err := store.Persist(ctx, time.Now().Add(relayRecordFor), write); err != nil {
			failed(err)
		}
	})
}

// relayRecordFor: after five minutes in "sending" the leader sweeps the record.
const relayRecordFor = 5 * time.Minute

// relayHighShare is the part of the relay's daily share past which relay.quota_high is logged (a warning alert).
const relayHighShare = 0.8

// relayPaceWait is how long a relay message waits for its turn in the account's rate, which the queue also uses. The relay's
// own share is not waited for: a message past it gets 451 at once.
const relayPaceWait = store.MaxBookAhead

// relayShare checks the shared sending state and takes the relay's share of the daily limit and of the rate for n
// recipients, and waits for the message's turn. It answers RelaySent when the message must go to SES now, RelayDeferred
// when it must wait (paused, a share used up or too small for it, state unreadable).
func (s *Server) relayShare(ctx context.Context, n int, attrs []any) (RelayResult, error) {
	now := time.Now()
	row, c, err := s.Control.Current(ctx, now)
	if err != nil { // fail closed
		s.Log.ErrorContext(ctx, "sending state unreadable, relay deferred", append(attrs, obs.Err(err),
			slog.String("event", "relay.control_unreadable"))...)
		return RelayDeferred, err
	}
	if s.Control.RateNow(row, c, now) <= 0 {
		s.Log.InfoContext(ctx, "sending is paused, relay deferred", append(attrs, slog.String("state", string(c.State)),
			slog.String("event", "relay.sending_paused"))...)
		return RelayDeferred, nil
	}
	used, err := s.Store.SentUsage(ctx, now)
	if err != nil {
		return RelayDeferred, err
	}
	// The total counts too: the queue may have used more than its share, when the limit was lowered or while the queue's
	// leader runs without the relay.
	daily := s.Control.Settings.Daily(row)
	if relay := float64(used.Relay + n); relay > daily.Relay || float64(used.Total()+n) > daily.Applied {
		s.Log.ErrorContext(ctx, "relay daily share used up, deferred", append(attrs, slog.Int("used", used.Relay),
			slog.Float64("share", daily.Relay), slog.Int("used_total", used.Total()), slog.String("event", "relay.quota_exceeded"))...)
		return RelayDeferred, nil
	} else if relay >= relayHighShare*daily.Relay {
		last := s.relayHighLogged.Load()
		if now.Unix()-last >= 600 && s.relayHighLogged.CompareAndSwap(last, now.Unix()) {
			s.Log.WarnContext(ctx, "relay daily share nearly used", slog.Int("used", used.Relay+n), slog.Float64("share", daily.Relay),
				slog.String("event", "relay.quota_high"))
		}
	}
	ok, err := s.Control.TakeRelay(ctx, n, relayPaceWait)
	if ok {
		return RelaySent, nil
	}
	s.Log.InfoContext(ctx, "relay rate share used, deferred", append(attrs, slog.String("event", "relay.rate_limited"))...)
	return RelayDeferred, err
}

func (s *Server) relayConfigSet(app string) string {
	if s.ConfigSetFor == nil {
		return ""
	}
	return s.ConfigSetFor(app)
}
