// Package ses sends raw messages through the Amazon SES v2 API and sorts its errors into what the sender must do.
package ses

import (
	"bytes"
	"context"
	"errors"
	"net/mail"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sesv2"
	"github.com/aws/aws-sdk-go-v2/service/sesv2/types"
	"github.com/aws/smithy-go"
)

// Kind tells the sender how to react to an error.
type Kind int

const (
	KindTransient Kind = iota // retry with backoff
	KindThrottled             // "maximum sending rate exceeded": pause everything (cooldown + warmup)
	KindQuota                 // daily quota used up: pause until the rolling window has room
	KindRejected              // this message is refused; do not retry
	KindAccount               // the account cannot send (paused, suspended): pause everything and alert
)

func (k Kind) String() string {
	return [...]string{"transient", "throttled", "quota", "rejected", "account"}[k]
}

// Error wraps an SES error with its kind. Code is the API error code; the message is kept out of logs by callers that
// might echo an address.
type Error struct {
	Kind Kind
	Code string
	Err  error
}

func (e *Error) Error() string { return "ses: " + e.Kind.String() + ": " + e.Code }
func (e *Error) Unwrap() error { return e.Err }

// KindOf returns the kind of an error returned by Send (KindTransient for anything unknown).
func KindOf(err error) Kind {
	var e *Error
	if errors.As(err, &e) {
		return e.Kind
	}
	return KindTransient
}

// Classify maps an SES v2 error to a kind. The rate and daily-quota answers are told apart by their message text as
// well as their code, because SES has used more than one code for them (verified against the live account in F3).
// An unknown limit error is treated as throttling: pausing is the safe side.
func Classify(err error) *Error {
	if err == nil {
		return nil
	}
	var api smithy.APIError
	if !errors.As(err, &api) {
		return &Error{Kind: KindTransient, Code: "network", Err: err}
	}
	code, msg := api.ErrorCode(), strings.ToLower(api.ErrorMessage())
	switch {
	case strings.Contains(msg, "daily message quota exceeded"):
		return &Error{Kind: KindQuota, Code: code, Err: err}
	case strings.Contains(msg, "maximum sending rate exceeded"),
		code == "TooManyRequestsException", code == "Throttling", code == "ThrottlingException", code == "LimitExceededException":
		return &Error{Kind: KindThrottled, Code: code, Err: err}
	case code == "SendingPausedException", code == "AccountSuspendedException", code == "AccountSendingPausedException":
		return &Error{Kind: KindAccount, Code: code, Err: err}
	case code == "MessageRejected", code == "MailFromDomainNotVerifiedException", code == "BadRequestException",
		code == "NotFoundException":
		return &Error{Kind: KindRejected, Code: code, Err: err}
	}
	if api.ErrorFault() == smithy.FaultClient {
		return &Error{Kind: KindRejected, Code: code, Err: err}
	}
	return &Error{Kind: KindTransient, Code: code, Err: err}
}

// Raw is one message ready for SES.
type Raw struct {
	From             string // the sender's bare address; the From header in Data may add a name
	To               []string
	Data             []byte
	ConfigurationSet string // empty: none
	Tags             map[string]string
}

// Sender hands a message to SES and returns the SES message id.
type Sender interface {
	Send(ctx context.Context, m Raw) (string, error)
}

// Message tags the service sets on every message, read back from the delivery events. The names keep the kbmail_
// prefix of earlier releases: events of messages sent before an upgrade carry them, and SES event destinations or
// dashboards may already key on them.
const (
	TagApp             = "kbmail_app"              // the owner application's slug
	TagMessage         = "kbmail_message"          // the service's message id
	TagVia             = "kbmail_via"              // smtp, relay or admin_test, for mail that did not come through the API
	TagPriorityLowered = "kbmail_priority_lowered" // the requested priority, when the application's ceiling lowered it
)

// API is the part of the SES v2 client the service uses.
type API interface {
	SendEmail(ctx context.Context, in *sesv2.SendEmailInput, opts ...func(*sesv2.Options)) (*sesv2.SendEmailOutput, error)
}

// Client is the real Sender.
type Client struct{ API API }

// maxSender is the longest FromEmailAddress sent with a name. SES documents no limit for the name, and a very long one
// is not worth a refused message.
const maxSender = 320

// sender is the FromEmailAddress of m. SES replaces the message's From header with it, so it carries what that header
// says, the display name included. Without exactly one readable From address there, it is m.From.
func sender(m Raw) string {
	msg, err := mail.ReadMessage(bytes.NewReader(m.Data))
	if err != nil || len(msg.Header["From"]) != 1 {
		return m.From
	}
	from, err := msg.Header.AddressList("From")
	if err != nil || len(from) != 1 {
		return m.From
	}
	if v := from[0].String(); from[0].Name != "" && len(v) <= maxSender {
		return v // a non-ASCII name is encoded (RFC 2047), as in the header
	}
	return from[0].Address
}

func (c Client) Send(ctx context.Context, m Raw) (string, error) {
	in := &sesv2.SendEmailInput{
		FromEmailAddress: aws.String(sender(m)),
		Destination:      &types.Destination{ToAddresses: m.To},
		Content:          &types.EmailContent{Raw: &types.RawMessage{Data: m.Data}},
	}
	if m.ConfigurationSet != "" {
		in.ConfigurationSetName = aws.String(m.ConfigurationSet)
	}
	for k, v := range m.Tags {
		in.EmailTags = append(in.EmailTags, types.MessageTag{Name: aws.String(k), Value: aws.String(v)})
	}
	out, err := c.API.SendEmail(ctx, in)
	if err != nil {
		return "", Classify(err)
	}
	return aws.ToString(out.MessageId), nil
}
