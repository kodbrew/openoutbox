package ses

import (
	"bytes"
	"context"
	"errors"
	"net/mail"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sesv2"
	"github.com/aws/smithy-go"

	"github.com/kodbrew/openoutbox/internal/mimemsg"
)

func apiErr(code, msg string, fault smithy.ErrorFault) error {
	return &smithy.GenericAPIError{Code: code, Message: msg, Fault: fault}
}

func TestClassify(t *testing.T) {
	cases := []struct {
		err  error
		want Kind
	}{
		{apiErr("TooManyRequestsException", "Maximum sending rate exceeded.", smithy.FaultClient), KindThrottled},
		{apiErr("Throttling", "Maximum sending rate exceeded.", smithy.FaultClient), KindThrottled},
		{apiErr("LimitExceededException", "Daily message quota exceeded.", smithy.FaultClient), KindQuota},
		{apiErr("TooManyRequestsException", "Daily message quota exceeded.", smithy.FaultClient), KindQuota},
		{apiErr("LimitExceededException", "something new", smithy.FaultClient), KindThrottled},
		{apiErr("SendingPausedException", "", smithy.FaultClient), KindAccount},
		{apiErr("AccountSuspendedException", "", smithy.FaultClient), KindAccount},
		{apiErr("MessageRejected", "Email address is not verified.", smithy.FaultClient), KindRejected},
		{apiErr("MailFromDomainNotVerifiedException", "", smithy.FaultClient), KindRejected},
		{apiErr("InternalFailure", "", smithy.FaultServer), KindTransient},
		{apiErr("SomethingClient", "", smithy.FaultClient), KindRejected},
		{errors.New("dial tcp: i/o timeout"), KindTransient},
	}
	for _, c := range cases {
		if got := Classify(c.err).Kind; got != c.want {
			t.Errorf("Classify(%v) = %s, want %s", c.err, got, c.want)
		}
	}
	if Classify(nil) != nil {
		t.Error("Classify(nil) not nil")
	}
}

type fakeAPI struct {
	in  *sesv2.SendEmailInput
	err error
}

func (f *fakeAPI) SendEmail(_ context.Context, in *sesv2.SendEmailInput, _ ...func(*sesv2.Options)) (*sesv2.SendEmailOutput, error) {
	f.in = in
	if f.err != nil {
		return nil, f.err
	}
	return &sesv2.SendEmailOutput{MessageId: aws.String("ses-123")}, nil
}

func TestClientSend(t *testing.T) {
	api := &fakeAPI{}
	c := Client{API: api}
	id, err := c.Send(context.Background(), Raw{From: "no-reply@acme.example", To: []string{"a@example.com"}, Data: []byte("x"),
		ConfigurationSet: "outbox-acme", Tags: map[string]string{"app": "acme"}})
	if err != nil || id != "ses-123" {
		t.Fatalf("Send = %q, %v", id, err)
	}
	if aws.ToString(api.in.ConfigurationSetName) != "outbox-acme" || len(api.in.EmailTags) != 1 || string(api.in.Content.Raw.Data) != "x" {
		t.Fatalf("input = %+v", api.in)
	}
	if got := aws.ToString(api.in.FromEmailAddress); got != "no-reply@acme.example" {
		t.Fatalf("a message without a readable header: FromEmailAddress = %q", got)
	}
	api.err = apiErr("TooManyRequestsException", "Maximum sending rate exceeded.", smithy.FaultClient)
	if _, err := c.Send(context.Background(), Raw{From: "a@b.co", To: []string{"c@d.co"}}); KindOf(err) != KindThrottled {
		t.Fatalf("kind = %v", err)
	}
}

// SES replaces the message's From header with FromEmailAddress, so both must say the same, the name included.
func TestClientSendKeepsSenderName(t *testing.T) {
	const addr = "noreply@acme.example"
	for _, c := range []struct{ name, want string }{
		{"", "noreply@acme.example"},
		{"Acme", `"Acme" <noreply@acme.example>`},
		{`Acme, "Shop"`, `"Acme, \"Shop\"" <noreply@acme.example>`},
		{"Çiçek Okulları", "=?utf-8?q?=C3=87i=C3=A7ek_Okullar=C4=B1?= <noreply@acme.example>"},
	} {
		raw, err := mimemsg.Build(mimemsg.Message{ID: "m1", FromAddr: addr, FromName: c.name, To: []string{"a@example.com"},
			Subject: "s", Text: "t"})
		if err != nil {
			t.Fatal(err)
		}
		api := &fakeAPI{}
		if _, err := (Client{API: api}).Send(context.Background(), Raw{From: addr, To: []string{"a@example.com"}, Data: raw}); err != nil {
			t.Fatal(err)
		}
		got := aws.ToString(api.in.FromEmailAddress)
		if got != c.want {
			t.Errorf("name %q: FromEmailAddress = %q, want %q", c.name, got, c.want)
		}
		if c.name != "" && !bytes.Contains(raw, []byte("From: "+got+"\r\n")) {
			t.Errorf("name %q: FromEmailAddress %q is not the message's From header", c.name, got)
		}
		if a, err := mail.ParseAddress(got); err != nil || a.Name != c.name || a.Address != addr {
			t.Errorf("name %q: reads back as %+v, %v", c.name, a, err)
		}
	}
}

// Relay mail is passed on as the client wrote it.
func TestSenderOfForeignMessages(t *testing.T) {
	const envelope = "bounce@acme.example"
	long := strings.Repeat("ş", 100)
	for _, c := range []struct{ name, header, want string }{
		{"header address differs from the envelope", "From: Ada <ada@acme.example>\r\n", `"Ada" <ada@acme.example>`},
		{"folded header", "From: =?UTF-8?B?w4dpw6dlaw==?=\r\n <ada@acme.example>\r\n", "=?utf-8?q?=C3=87i=C3=A7ek?= <ada@acme.example>"},
		{"unencoded name", "From: Çiçek <ada@acme.example>\r\n", "=?utf-8?q?=C3=87i=C3=A7ek?= <ada@acme.example>"},
		{"very long name", "From: " + long + " <ada@acme.example>\r\n", "ada@acme.example"},
		{"no From", "Subject: x\r\n", envelope},
		{"two From fields", "From: a@acme.example\r\nFrom: b@acme.example\r\n", envelope},
		{"two addresses", "From: a@acme.example, b@acme.example\r\n", envelope},
		{"not an address", "From: nobody\r\n", envelope},
	} {
		if got := sender(Raw{From: envelope, Data: []byte(c.header + "\r\nbody")}); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
