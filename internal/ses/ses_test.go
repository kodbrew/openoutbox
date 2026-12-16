package ses

import (
	"context"
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sesv2"
	"github.com/aws/smithy-go"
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
	api.err = apiErr("TooManyRequestsException", "Maximum sending rate exceeded.", smithy.FaultClient)
	if _, err := c.Send(context.Background(), Raw{From: "a@b.co", To: []string{"c@d.co"}}); KindOf(err) != KindThrottled {
		t.Fatalf("kind = %v", err)
	}
}
