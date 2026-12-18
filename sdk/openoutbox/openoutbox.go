// Package openoutbox is the Go SDK for OpenOutbox, a self-hosted mail sending service on Amazon SES.
//
//	c, err := openoutbox.New(openoutbox.Config{
//		APIKey:  os.Getenv("OPENOUTBOX_API_KEY"),
//		BaseURL: "https://mail.example.com",
//	})
//	if err != nil {
//		return err
//	}
//	res, err := c.Send(ctx, openoutbox.Message{
//		From:     openoutbox.Address{Email: "no-reply@acme.example", Name: "Acme"},
//		To:       []openoutbox.Address{{Email: "veli@example.com"}},
//		Subject:  "Ödemeniz alındı",
//		HTML:     html,
//		Text:     text,
//		Priority: openoutbox.Transactional,
//	})
//
// The SDK generates the idempotency key (unless given), retries network errors, timeouts and the codes unavailable,
// deadline_exceeded, unknown and aborted with the same key, and returns one error type, [*Error]. The application
// keeps no queue, retry or state of its own. The SDK never logs.
package openoutbox

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	mathrand "math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"connectrpc.com/connect"

	mailv1 "github.com/kodbrew/openoutbox/sdk/openoutbox/internal/gen/openoutbox/v1"
	"github.com/kodbrew/openoutbox/sdk/openoutbox/internal/gen/openoutbox/v1/mailv1connect"
)

// Version is this SDK's version. It is sent in the User-Agent header.
const Version = "0.3.0"

// The defaults New uses for a zero Config field.
const (
	DefaultRetries   = 3
	DefaultRetryBase = 200 * time.Millisecond
	DefaultTimeout   = 10 * time.Second
)

// Priority is how urgent a message is. The server lowers it to the token's ceiling when it is above it.
type Priority int

// The priorities. Default leaves the choice to the token's default priority.
const (
	Default       Priority = 0 // the token's default priority
	Critical      Priority = 1 // password reset, invitation, sign-in code
	Transactional Priority = 2 // receipt, failed payment, trial ending
	Bulk          Priority = 3 // bulk notification; sent from spare capacity only
)

// Address is an email address with an optional display name.
type Address struct{ Email, Name string }

// Attachment is a file attached to a message. All attachments of a message together may be 5 MB at most.
type Attachment struct {
	Filename    string
	ContentType string
	Content     []byte
}

// Message is a message to send.
type Message struct {
	// IdempotencyKey is optional; it is generated when empty. Pass your own event id to make retries across restarts
	// safe.
	IdempotencyKey string
	// From is optional when the application has a default From; an empty Name takes the default name.
	From        Address
	To          []Address // 1 to 50 recipients
	ReplyTo     Address
	Subject     string
	HTML        string // HTML or Text (or both) is required
	Text        string
	Attachments []Attachment
	Priority    Priority
	// Tags are shown in the admin UI and in events, never sent to the recipient. Do not put personal data in them.
	Tags       map[string]string
	OnBehalfOf string // platform applications only (acts_for): the application the message belongs to
	// Headers are allow-listed extra headers: List-Unsubscribe, List-Unsubscribe-Post ("List-Unsubscribe=One-Click")
	// and List-Id.
	Headers map[string]string
	// BypassSuppression sends even to suppressed recipients. Only with Priority Critical (account and moderation mail).
	BypassSuppression bool
}

// SendResult is the answer to Send.
type SendResult struct {
	MessageID string
	Status    string // queued, test (test token: recorded, not sent) or suppressed; unknown for a new status
	Priority  Priority
}

// Error is every error the SDK returns. Code is the Connect code. Reason is the service's machine-readable reason
// (sender_not_allowed, domain_not_ready, hourly_limit, ...). Unavailable is true when the service could not be
// reached, or kept answering with a retryable code, after the retries; nothing was queued twice.
//
// Errors that did not come from the service use the same vocabulary as the other OpenOutbox SDKs:
//   - a network error is Code "unavailable", Reason "unreachable";
//   - a timeout of the HTTP client is Code "deadline_exceeded", Reason "timeout";
//   - the caller's context ending is Code "canceled", Reason "canceled" or "deadline_exceeded". It is never retried,
//     and errors.Is(err, context.Canceled) (or context.DeadlineExceeded) holds;
//   - a redirect is Code and Reason "http_<status>" (for example "http_307"). Redirects are never followed, so the API
//     key and the message never go to another URL, and they are not retried;
//   - an answer the SDK cannot use (no message id, a time that does not parse) is Code "internal", Reason
//     "invalid_response", not retried;
//   - a Config that New refuses is Code "invalid_argument".
type Error struct {
	Code        string
	Reason      string
	Unavailable bool
	msg         string
	err         error
}

// Error returns "openoutbox: <code>: <reason>", or a fuller message for a refused Config.
func (e *Error) Error() string {
	if e.msg != "" {
		return e.msg
	}
	return "openoutbox: " + e.Code + ": " + e.Reason
}

// Unwrap returns the underlying error: the transport's error, the context's error or the Connect error.
func (e *Error) Unwrap() error { return e.err }

// Config configures a Client.
type Config struct {
	// APIKey is the token secret: oobs_live_... or oobs_test_... (the kbms_ secrets of earlier releases are accepted).
	// String, GoString, LogValue and the json:"-" tag keep it out of fmt, log/slog and encoding/json output of a
	// Config. fmt cannot call methods on an unexported field, so a Config kept in an unexported field of your own
	// struct is printed as is by %v: do not print such a struct.
	APIKey string `json:"-"`
	// BaseURL is the service's URL, for example https://mail.example.com. Required. It must use https, because the
	// token travels in the Authorization header of every request; plain http is accepted only for localhost,
	// 127.0.0.1 and ::1, or with AllowInsecureHTTP.
	BaseURL string
	// AllowInsecureHTTP accepts a plain http BaseURL on any host, for example http://openoutbox:8080 on a private
	// container network.
	AllowInsecureHTTP bool
	// HTTPClient makes the requests. Default: an http.Client with a DefaultTimeout timeout per attempt.
	HTTPClient *http.Client `json:"-"`
	// Retries is the number of extra attempts after the first for retryable failures. 0 means DefaultRetries; use
	// DisableRetries for a single attempt.
	Retries int
	// DisableRetries makes every call a single attempt.
	DisableRetries bool
	// RetryBase is the first backoff, multiplied by 4 for each further retry, with ±20 % jitter. 0 means
	// DefaultRetryBase.
	RetryBase time.Duration
}

// String formats the Config with the API key redacted, so %v and %+v never print the secret.
func (c Config) String() string {
	key := `""`
	if c.APIKey != "" {
		key = "[redacted]"
	}
	return fmt.Sprintf("openoutbox.Config{APIKey:%s, BaseURL:%q, AllowInsecureHTTP:%t, Retries:%d, DisableRetries:%t, "+
		"RetryBase:%s}", key, c.BaseURL, c.AllowInsecureHTTP, c.Retries, c.DisableRetries, c.RetryBase)
}

// GoString formats the Config like String, so %#v never prints the secret either.
func (c Config) GoString() string { return c.String() }

// LogValue makes log/slog print the Config with the API key redacted.
func (c Config) LogValue() slog.Value {
	key := ""
	if c.APIKey != "" {
		key = "[redacted]"
	}
	return slog.GroupValue(
		slog.String("APIKey", key),
		slog.String("BaseURL", c.BaseURL),
		slog.Bool("AllowInsecureHTTP", c.AllowInsecureHTTP),
		slog.Int("Retries", c.Retries),
		slog.Bool("DisableRetries", c.DisableRetries),
		slog.Duration("RetryBase", c.RetryBase),
	)
}

// Client calls OpenOutbox. It is safe for concurrent use. It does not keep the API key in a field: fmt cannot print it.
type Client struct {
	retries   int
	retryBase time.Duration
	rpc       mailv1connect.MailServiceClient
}

// New checks cfg and returns a Client. It returns an *Error with Code "invalid_argument" when the API key does not
// look like a token secret (Reason "api_key_format"), when BaseURL is missing or not an http(s) URL (Reason
// "base_url_format"), when BaseURL uses plain http without AllowInsecureHTTP on a host that is not loopback (Reason
// "insecure_base_url"), or when Retries or RetryBase is negative (Reason "invalid_config").
func New(cfg Config) (*Client, error) {
	if !validAPIKey(cfg.APIKey) {
		return nil, configError("api_key_format", "openoutbox: api_key_format: the API key must start with oobs_live_ or "+
			"oobs_test_")
	}
	base, err := checkBaseURL(cfg.BaseURL, cfg.AllowInsecureHTTP)
	if err != nil {
		return nil, err
	}
	if cfg.Retries < 0 || cfg.RetryBase < 0 {
		return nil, configError("invalid_config", "openoutbox: Retries and RetryBase must not be negative")
	}
	c := &Client{retries: cfg.Retries, retryBase: cfg.RetryBase}
	switch {
	case cfg.DisableRetries:
		c.retries = 0
	case c.retries == 0:
		c.retries = DefaultRetries
	}
	if c.retryBase == 0 {
		c.retryBase = DefaultRetryBase
	}
	hc := &http.Client{Timeout: DefaultTimeout}
	if cfg.HTTPClient != nil {
		h := *cfg.HTTPClient // a copy: the caller's client is left as it is
		hc = &h
	}
	// An API never needs a redirect, and following one would send the API key (and on 307/308 the message) to
	// another URL, even from https to http. Every redirect is an error instead.
	hc.CheckRedirect = func(req *http.Request, _ []*http.Request) error {
		return &redirectError{status: req.Response.StatusCode}
	}
	key := cfg.APIKey
	auth := connect.UnaryInterceptorFunc(func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, r connect.AnyRequest) (connect.AnyResponse, error) {
			r.Header().Set("Authorization", "Bearer "+key)
			r.Header().Set("User-Agent", "openoutbox-go/"+Version)
			return next(ctx, r)
		}
	})
	c.rpc = mailv1connect.NewMailServiceClient(hc, base, connect.WithInterceptors(auth))
	return c, nil
}

// redirectError is what CheckRedirect returns: the redirect is not followed.
type redirectError struct{ status int }

func (e *redirectError) Error() string {
	return fmt.Sprintf("openoutbox: redirect (HTTP %d) not followed", e.status)
}

// userinfo matches the user:password@ part of a URL, which an error message must not echo.
var userinfo = regexp.MustCompile(`^((?:[^:/?#]+:)?//)?[^/?#]*@`)

func withoutUserinfo(u string) string { return userinfo.ReplaceAllString(u, "$1") }

func configError(reason, msg string) *Error {
	return &Error{Code: "invalid_argument", Reason: reason, msg: msg}
}

func validAPIKey(k string) bool {
	for _, p := range []string{"oobs_live_", "oobs_test_", "kbms_live_", "kbms_test_"} {
		if strings.HasPrefix(k, p) {
			return true
		}
	}
	return false
}

var loopbackHosts = map[string]bool{"localhost": true, "127.0.0.1": true, "::1": true}

// checkBaseURL accepts https, and plain http only on a loopback host or with allowInsecureHTTP: the same rule in every
// OpenOutbox SDK. It returns the URL without a trailing slash.
func checkBaseURL(baseURL string, allowInsecureHTTP bool) (string, error) {
	u, err := url.Parse(baseURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return "", configError("base_url_format",
			fmt.Sprintf("openoutbox: baseUrl must be an http(s) URL with a host, got %q", withoutUserinfo(baseURL)))
	}
	if u.Scheme == "http" && !allowInsecureHTTP && !loopbackHosts[strings.ToLower(u.Hostname())] {
		return "", configError("insecure_base_url", fmt.Sprintf("openoutbox: baseUrl must use https, got %q. "+
			"Plain http is allowed only for localhost, 127.0.0.1 and ::1, or when you opt in with "+
			"AllowInsecureHTTP: true (for a private network only).", withoutUserinfo(baseURL)))
	}
	return strings.TrimRight(baseURL, "/"), nil
}

func newKey() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return "sdk-" + hex.EncodeToString(b)
}

var retryableCodes = map[string]bool{"unavailable": true, "deadline_exceeded": true, "unknown": true, "aborted": true}

// classify turns a failed attempt into an *Error with the shared vocabulary (see Error).
func classify(ctx context.Context, err error) *Error {
	if ctx.Err() != nil {
		return canceled(ctx.Err())
	}
	// Checked before net.Error: the HTTP client wraps it in a *url.Error.
	var re *redirectError
	if errors.As(err, &re) {
		code := fmt.Sprintf("http_%d", re.status)
		return &Error{Code: code, Reason: code, err: err}
	}
	// A network error or a timeout of the HTTP client: no answer came from the service.
	var ne net.Error
	if errors.As(err, &ne) {
		if ne.Timeout() {
			return &Error{Code: "deadline_exceeded", Reason: "timeout", err: err}
		}
		return &Error{Code: "unavailable", Reason: "unreachable", err: err}
	}
	var ce *connect.Error
	if errors.As(err, &ce) {
		return &Error{Code: ce.Code().String(), Reason: ce.Message(), err: err}
	}
	return &Error{Code: "unavailable", Reason: "unreachable", err: err}
}

func canceled(ctxErr error) *Error {
	reason := "canceled"
	if errors.Is(ctxErr, context.DeadlineExceeded) {
		reason = "deadline_exceeded"
	}
	return &Error{Code: "canceled", Reason: reason, err: ctxErr}
}

// jitter spreads a backoff by ±20 %, so clients that failed together do not retry in step.
func jitter(d time.Duration) time.Duration {
	return time.Duration(float64(d) * (0.8 + 0.4*mathrand.Float64()))
}

func call[T any](ctx context.Context, c *Client, f func() (T, error)) (T, error) {
	var zero T
	delay := c.retryBase
	for attempt := 0; ; attempt++ {
		res, err := f()
		if err == nil {
			return res, nil
		}
		e := classify(ctx, err)
		retryable := retryableCodes[e.Code]
		if !retryable || attempt >= c.retries {
			e.Unavailable = retryable // a retryable failure here means the retries are used up
			return zero, e
		}
		t := time.NewTimer(jitter(delay))
		select {
		case <-ctx.Done():
			t.Stop()
			return zero, canceled(ctx.Err())
		case <-t.C:
		}
		delay *= 4
	}
}

func addr(a Address) *mailv1.Address {
	if a.Email == "" && a.Name == "" {
		return nil
	}
	return &mailv1.Address{Email: a.Email, Name: a.Name}
}

// invalidResponse is the error for an answer the SDK cannot use. It is not retried: the server did answer.
func invalidResponse(err error) *Error {
	return &Error{Code: "internal", Reason: "invalid_response", err: err}
}

// parseTime reads an RFC 3339 time; "" is the zero time.
func parseTime(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, invalidResponse(err)
	}
	return t, nil
}

// statusName maps a message status. The zero value is "queued", like the other SDKs; a status this version does not
// know is "unknown".
func statusName(s mailv1.Status) string {
	if n, ok := statusNames[s]; ok {
		return n
	}
	return "unknown"
}

var statusNames = map[mailv1.Status]string{
	mailv1.Status_STATUS_UNSPECIFIED: "queued",
	mailv1.Status_STATUS_QUEUED:      "queued",
	mailv1.Status_STATUS_SENDING:     "sending",
	mailv1.Status_STATUS_SENT:        "sent",
	mailv1.Status_STATUS_DELIVERED:   "delivered",
	mailv1.Status_STATUS_BOUNCED:     "bounced",
	mailv1.Status_STATUS_COMPLAINED:  "complained",
	mailv1.Status_STATUS_SUPPRESSED:  "suppressed",
	mailv1.Status_STATUS_REJECTED:    "rejected",
	mailv1.Status_STATUS_FAILED:      "failed",
	mailv1.Status_STATUS_TEST:        "test",
}

// Send queues a message. Retries reuse one idempotency key, so a message is queued at most once.
func (c *Client) Send(ctx context.Context, m Message) (SendResult, error) {
	if m.IdempotencyKey == "" {
		m.IdempotencyKey = newKey()
	}
	req := &mailv1.SendRequest{
		IdempotencyKey:    m.IdempotencyKey,
		From:              addr(m.From),
		ReplyTo:           addr(m.ReplyTo),
		Subject:           m.Subject,
		Html:              m.HTML,
		Text:              m.Text,
		Priority:          mailv1.Priority(m.Priority),
		Tags:              m.Tags,
		OnBehalfOf:        m.OnBehalfOf,
		Headers:           m.Headers,
		BypassSuppression: m.BypassSuppression,
	}
	for _, t := range m.To {
		req.To = append(req.To, addr(t))
	}
	for _, a := range m.Attachments {
		req.Attachments = append(req.Attachments, &mailv1.Attachment{
			Filename:    a.Filename,
			ContentType: a.ContentType,
			Content:     a.Content,
		})
	}
	res, err := call(ctx, c, func() (*connect.Response[mailv1.SendResponse], error) {
		return c.rpc.Send(ctx, connect.NewRequest(req))
	})
	if err != nil {
		return SendResult{}, err
	}
	if res.Msg.MessageId == "" {
		return SendResult{}, invalidResponse(errors.New("openoutbox: the answer has no message id"))
	}
	return SendResult{
		MessageID: res.Msg.MessageId,
		Status:    statusName(res.Msg.Status),
		Priority:  Priority(res.Msg.Priority),
	}, nil
}

// Event is one event of a message.
type Event struct {
	EventID    string // also the cursor for ListEvents
	MessageID  string
	Type       string // queued, sent, delivered, bounced, complained, suppressed, rejected, failed, test, ...
	Detail     string // for example the bounce type; never an address
	OccurredAt time.Time
}

func eventsFromWire(events []*mailv1.Event) ([]Event, error) {
	out := make([]Event, 0, len(events))
	for _, e := range events {
		t, err := parseTime(e.OccurredAt)
		if err != nil {
			return nil, err
		}
		out = append(out, Event{EventID: e.EventId, MessageID: e.MessageId, Type: e.Type, Detail: e.Detail, OccurredAt: t})
	}
	return out, nil
}

// EventPage is a page of events and the cursor to pass next time.
type EventPage struct {
	Events []Event
	// NextCursor is the cursor to pass next time; it equals the cursor you passed when there are no new events.
	NextCursor string
}

// ListEvents returns the application's message events after cursor (empty: from the oldest kept), oldest first, and
// the cursor to pass next time. limit is 1 to 500. Needs scope read. On an error the page has no events and its
// NextCursor is the cursor you passed, so a loop that stores NextCursor never loses its place.
func (c *Client) ListEvents(ctx context.Context, cursor string, limit int) (EventPage, error) {
	res, err := call(ctx, c, func() (*connect.Response[mailv1.ListEventsResponse], error) {
		req := &mailv1.ListEventsRequest{After: cursor, Limit: int32(limit)}
		return c.rpc.ListEvents(ctx, connect.NewRequest(req))
	})
	if err != nil {
		return EventPage{NextCursor: cursor}, err
	}
	events, err := eventsFromWire(res.Msg.Events)
	if err != nil {
		return EventPage{NextCursor: cursor}, err
	}
	page := EventPage{Events: events, NextCursor: res.Msg.NextCursor}
	if page.NextCursor == "" {
		page.NextCursor = cursor
	}
	return page, nil
}

// MessageInfo is a message's current state and event history, as GetMessage returns it.
type MessageInfo struct {
	MessageID string
	// Status is queued, sending, sent, delivered, bounced, complained, suppressed, rejected, failed or test; unknown
	// for a status this version of the SDK does not know.
	Status          string
	Priority        Priority
	From            string
	RecipientDomain string // the recipient's domain; the full address is not returned
	OnBehalfOf      string
	Tags            map[string]string
	CreatedAt       time.Time
	SentAt          time.Time // zero until sent
	SESMessageID    string
	Events          []Event
}

// GetMessage returns the current status and the event history of one message sent with the same application. Needs
// scope read.
func (c *Client) GetMessage(ctx context.Context, messageID string) (MessageInfo, error) {
	res, err := call(ctx, c, func() (*connect.Response[mailv1.GetMessageResponse], error) {
		return c.rpc.GetMessage(ctx, connect.NewRequest(&mailv1.GetMessageRequest{MessageId: messageID}))
	})
	if err != nil {
		return MessageInfo{}, err
	}
	m := res.Msg.GetMessage()
	out := MessageInfo{
		MessageID:       m.GetMessageId(),
		Status:          statusName(m.GetStatus()),
		Priority:        Priority(m.GetPriority()),
		From:            m.GetFrom(),
		RecipientDomain: m.GetRecipientDomain(),
		OnBehalfOf:      m.GetOnBehalfOf(),
		Tags:            m.GetTags(),
		SESMessageID:    m.GetSesMessageId(),
	}
	if out.CreatedAt, err = parseTime(m.GetCreatedAt()); err != nil {
		return MessageInfo{}, err
	}
	if out.SentAt, err = parseTime(m.GetSentAt()); err != nil {
		return MessageInfo{}, err
	}
	if out.Events, err = eventsFromWire(m.GetEvents()); err != nil {
		return MessageInfo{}, err
	}
	return out, nil
}

// Suppression is one suppression entry of an address for one of the application's own sender domains.
type Suppression struct {
	SenderDomain string
	Reason       string // bounce, transient, complaint or manual
	CreatedAt    time.Time
	ExpiresAt    time.Time // zero when permanent
}

// GetSuppression tells whether address is suppressed for the application's own sender domains, and why: one entry per
// sender domain, none when it is not suppressed. Needs scope read. Shared domains and other applications' domains are
// never reported.
func (c *Client) GetSuppression(ctx context.Context, address string) ([]Suppression, error) {
	res, err := call(ctx, c, func() (*connect.Response[mailv1.GetSuppressionResponse], error) {
		return c.rpc.GetSuppression(ctx, connect.NewRequest(&mailv1.GetSuppressionRequest{Address: address}))
	})
	if err != nil {
		return nil, err
	}
	out := make([]Suppression, 0, len(res.Msg.Suppressions))
	for _, s := range res.Msg.Suppressions {
		v := Suppression{SenderDomain: s.SenderDomain, Reason: s.Reason}
		if v.CreatedAt, err = parseTime(s.CreatedAt); err != nil {
			return nil, err
		}
		if v.ExpiresAt, err = parseTime(s.ExpiresAt); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// App is an application as GetIdentity names it.
type App struct{ Slug, Name string }

// IdentitySender is one sender rule of the application: an address, every address of a domain ("*@acme.example") or
// the addresses with a prefix ("noreply-*@acme.example").
type IdentitySender struct {
	Pattern string
	Domain  string
	// Status is the domain's state: pending, verifying, ready, broken or external; "" when the domain is not
	// registered (Detail is then domain_not_registered).
	Status string
	Detail string // machine-readable reason when not ready
	// Sendable: Send takes a From address of this rule now (the domain is ready and the rule allows the address). A
	// rule's priority limits still apply per message.
	Sendable bool
}

// Identity is who the token is and which senders its application may use.
type Identity struct {
	App         App
	Mode        string   // live or test
	Scopes      []string // the token's scopes, as stored
	DefaultFrom *Address // nil when the application has no default; Email is empty when only a default name is set
	Senders     []IdentitySender
}

var domainStatusNames = map[mailv1.DomainStatus]string{
	mailv1.DomainStatus_DOMAIN_STATUS_PENDING:   "pending",
	mailv1.DomainStatus_DOMAIN_STATUS_VERIFYING: "verifying",
	mailv1.DomainStatus_DOMAIN_STATUS_READY:     "ready",
	mailv1.DomainStatus_DOMAIN_STATUS_BROKEN:    "broken",
	mailv1.DomainStatus_DOMAIN_STATUS_EXTERNAL:  "external",
}

// GetIdentity tells who the token is: its application, mode and scopes, the application's default From, and the
// application's sender rules with their domain's state and whether Send would take them now. Needs scope read; test
// and live tokens both work. Only the token's own application is returned; an exact address another application
// reserved is left out.
func (c *Client) GetIdentity(ctx context.Context) (Identity, error) {
	res, err := call(ctx, c, func() (*connect.Response[mailv1.GetIdentityResponse], error) {
		return c.rpc.GetIdentity(ctx, connect.NewRequest(&mailv1.GetIdentityRequest{}))
	})
	if err != nil {
		return Identity{}, err
	}
	m := res.Msg
	out := Identity{
		App:     App{Slug: m.GetApp().GetSlug(), Name: m.GetApp().GetName()},
		Mode:    m.Mode,
		Scopes:  append([]string{}, m.Scopes...),
		Senders: make([]IdentitySender, 0, len(m.Senders)),
	}
	if d := m.DefaultFrom; d != nil {
		out.DefaultFrom = &Address{Email: d.Address, Name: d.Name}
	}
	for _, s := range m.Senders {
		out.Senders = append(out.Senders, IdentitySender{
			Pattern:  s.Pattern,
			Domain:   s.Domain,
			Status:   domainStatusNames[s.Status],
			Detail:   s.Detail,
			Sendable: s.Sendable,
		})
	}
	return out, nil
}

// RemoveSuppression lifts address's bounce suppression for the application's own sender domains (a user's "resume
// delivery") and returns how many entries it removed, one per sender domain; 0 when there was nothing to lift. It
// needs a live token with scope suppressions:write. Complaints, and entries of shared domains or of other
// applications' domains, are an operator's decision and are never removed. Safe to retry.
func (c *Client) RemoveSuppression(ctx context.Context, address string) (int, error) {
	res, err := call(ctx, c, func() (*connect.Response[mailv1.RemoveSuppressionResponse], error) {
		return c.rpc.RemoveSuppression(ctx, connect.NewRequest(&mailv1.RemoveSuppressionRequest{Address: address}))
	})
	if err != nil {
		return 0, err
	}
	return int(res.Msg.Removed), nil
}
