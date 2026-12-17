// Package openoutbox is the small Go SDK for OpenOutbox.
//
//	m := openoutbox.New(openoutbox.Config{APIKey: os.Getenv("OPENOUTBOX_API_KEY")})
//	res, err := m.Send(ctx, openoutbox.Message{
//		From: openoutbox.Address{Email: "no-reply@acme.example", Name: "Acme"},
//		To:   []openoutbox.Address{{Email: "veli@example.com"}},
//		Subject: "Ödemeniz alındı", HTML: html, Text: text,
//		Priority: openoutbox.Transactional,
//	})
//
// The SDK generates the idempotency key (unless given), retries network errors and "unavailable" answers with the
// same key, and returns one error type. The application keeps no queue, retry or state of its own.
package openoutbox

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"time"

	"connectrpc.com/connect"

	mailv1 "github.com/kodbrew/openoutbox/sdk/openoutbox/internal/gen/openoutbox/v1"
	"github.com/kodbrew/openoutbox/sdk/openoutbox/internal/gen/openoutbox/v1/mailv1connect"
)

// DefaultBaseURL is the service's host name on a shared container network (a service named openoutbox). Set
// Config.BaseURL explicitly, with https outside a private network: the token travels as a bearer header.
const DefaultBaseURL = "http://openoutbox:8080"

type Priority int

const (
	Default       Priority = 0
	Critical      Priority = 1
	Transactional Priority = 2
	Bulk          Priority = 3
)

type Address struct{ Email, Name string }

type Attachment struct {
	Filename    string
	ContentType string
	Content     []byte
}

type Message struct {
	IdempotencyKey string  // optional; generated when empty. Pass your own event id to make retries across restarts safe.
	From           Address // optional when the application has a default From; an empty Name takes the default name
	To             []Address
	ReplyTo        Address
	Subject        string
	HTML           string
	Text           string
	Attachments    []Attachment
	Priority       Priority
	Tags           map[string]string
	OnBehalfOf     string // platform applications only (acts_for)
}

type Result struct {
	MessageID string
	Status    string // queued, test, suppressed
	Priority  Priority
}

// Error is every error the SDK returns. Reason is the service's machine-readable reason (sender_not_allowed,
// domain_not_ready, hourly_limit, ...); Unavailable is true when the service could not be reached after the retries.
type Error struct {
	Code        string
	Reason      string
	Unavailable bool
	err         error
}

func (e *Error) Error() string { return "openoutbox: " + e.Code + ": " + e.Reason }
func (e *Error) Unwrap() error { return e.err }

type Config struct {
	APIKey     string
	BaseURL    string        // default DefaultBaseURL
	HTTPClient *http.Client  // default: 10 s timeout
	Retries    int           // extra attempts after the first (default 3)
	RetryBase  time.Duration // first backoff (default 200 ms, then ×4)
}

type Client struct {
	cfg Config
	rpc mailv1connect.MailServiceClient
}

func New(cfg Config) *Client {
	if cfg.BaseURL == "" {
		cfg.BaseURL = DefaultBaseURL
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: 10 * time.Second}
	}
	if cfg.Retries == 0 {
		cfg.Retries = 3
	}
	if cfg.RetryBase == 0 {
		cfg.RetryBase = 200 * time.Millisecond
	}
	key := cfg.APIKey
	auth := connect.UnaryInterceptorFunc(func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, r connect.AnyRequest) (connect.AnyResponse, error) {
			r.Header().Set("Authorization", "Bearer "+key)
			r.Header().Set("User-Agent", "openoutbox-go/1")
			return next(ctx, r)
		}
	})
	return &Client{cfg: cfg, rpc: mailv1connect.NewMailServiceClient(cfg.HTTPClient, cfg.BaseURL, connect.WithInterceptors(auth))}
}

func newKey() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return "sdk-" + hex.EncodeToString(b)
}

func retryable(err error) bool {
	var ce *connect.Error
	if !errors.As(err, &ce) {
		return true
	}
	switch ce.Code() {
	case connect.CodeUnavailable, connect.CodeDeadlineExceeded, connect.CodeUnknown, connect.CodeAborted:
		return true
	}
	return false
}

func wrap(err error, exhausted bool) error {
	var ce *connect.Error
	if errors.As(err, &ce) {
		return &Error{Code: ce.Code().String(), Reason: ce.Message(), Unavailable: exhausted && retryable(err), err: err}
	}
	return &Error{Code: "unavailable", Reason: "unreachable", Unavailable: true, err: err}
}

func call[T any](ctx context.Context, c *Client, f func() (T, error)) (T, error) {
	var zero T
	delay := c.cfg.RetryBase
	for attempt := 0; ; attempt++ {
		res, err := f()
		if err == nil {
			return res, nil
		}
		if !retryable(err) || attempt >= c.cfg.Retries || ctx.Err() != nil {
			return zero, wrap(err, attempt >= c.cfg.Retries)
		}
		select {
		case <-ctx.Done():
			return zero, wrap(ctx.Err(), true)
		case <-time.After(delay):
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

var statusNames = map[mailv1.Status]string{
	mailv1.Status_STATUS_QUEUED: "queued", mailv1.Status_STATUS_TEST: "test", mailv1.Status_STATUS_SUPPRESSED: "suppressed",
	mailv1.Status_STATUS_SENDING: "sending", mailv1.Status_STATUS_SENT: "sent", mailv1.Status_STATUS_DELIVERED: "delivered",
	mailv1.Status_STATUS_BOUNCED: "bounced", mailv1.Status_STATUS_COMPLAINED: "complained", mailv1.Status_STATUS_REJECTED: "rejected",
	mailv1.Status_STATUS_FAILED: "failed",
}

// Send queues a message. Retries reuse one idempotency key, so a message is queued at most once.
func (c *Client) Send(ctx context.Context, m Message) (Result, error) {
	if m.IdempotencyKey == "" {
		m.IdempotencyKey = newKey()
	}
	req := &mailv1.SendRequest{
		IdempotencyKey: m.IdempotencyKey, From: addr(m.From), ReplyTo: addr(m.ReplyTo), Subject: m.Subject,
		Html: m.HTML, Text: m.Text, Priority: mailv1.Priority(m.Priority), Tags: m.Tags, OnBehalfOf: m.OnBehalfOf,
	}
	for _, t := range m.To {
		req.To = append(req.To, addr(t))
	}
	for _, a := range m.Attachments {
		req.Attachments = append(req.Attachments, &mailv1.Attachment{Filename: a.Filename, ContentType: a.ContentType, Content: a.Content})
	}
	res, err := call(ctx, c, func() (*connect.Response[mailv1.SendResponse], error) {
		return c.rpc.Send(ctx, connect.NewRequest(req))
	})
	if err != nil {
		return Result{}, err
	}
	return Result{MessageID: res.Msg.MessageId, Status: statusNames[res.Msg.Status], Priority: Priority(res.Msg.Priority)}, nil
}

type Event struct {
	ID, MessageID, Type, Detail string
	OccurredAt                  time.Time
}

// Events returns the events after cursor (empty: from the oldest kept) and the cursor to pass next time.
func (c *Client) Events(ctx context.Context, cursor string, limit int) ([]Event, string, error) {
	res, err := call(ctx, c, func() (*connect.Response[mailv1.ListEventsResponse], error) {
		return c.rpc.ListEvents(ctx, connect.NewRequest(&mailv1.ListEventsRequest{After: cursor, Limit: int32(limit)}))
	})
	if err != nil {
		return nil, cursor, err
	}
	out := make([]Event, 0, len(res.Msg.Events))
	for _, e := range res.Msg.Events {
		t, _ := time.Parse(time.RFC3339Nano, e.OccurredAt)
		out = append(out, Event{ID: e.EventId, MessageID: e.MessageId, Type: e.Type, Detail: e.Detail, OccurredAt: t})
	}
	return out, res.Msg.NextCursor, nil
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
		v.CreatedAt, _ = time.Parse(time.RFC3339Nano, s.CreatedAt)
		if s.ExpiresAt != "" {
			v.ExpiresAt, _ = time.Parse(time.RFC3339Nano, s.ExpiresAt)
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
	mailv1.DomainStatus_DOMAIN_STATUS_PENDING: "pending", mailv1.DomainStatus_DOMAIN_STATUS_VERIFYING: "verifying",
	mailv1.DomainStatus_DOMAIN_STATUS_READY: "ready", mailv1.DomainStatus_DOMAIN_STATUS_BROKEN: "broken",
	mailv1.DomainStatus_DOMAIN_STATUS_EXTERNAL: "external",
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
		out.Senders = append(out.Senders, IdentitySender{Pattern: s.Pattern, Domain: s.Domain, Status: domainStatusNames[s.Status],
			Detail: s.Detail, Sendable: s.Sendable})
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
