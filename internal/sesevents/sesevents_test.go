package sesevents

import (
	"encoding/json"
	"errors"
	"testing"
)

func sns(t *testing.T, id string, inner string) []byte {
	t.Helper()
	b, _ := json.Marshal(map[string]string{"Type": "Notification", "MessageId": id, "Message": inner})
	return b
}

const bounce = `{"eventType":"Bounce","bounce":{"bounceType":"Permanent","bounceSubType":"General","feedbackId":"fb-1",
"bouncedRecipients":[{"emailAddress":"Kotu@Example.com","status":"5.1.1"}]},
"mail":{"timestamp":"2026-12-06T12:00:00Z","messageId":"ses-1","tags":{"kbmail_message":["0192f3c1-a7b8-7e0d-9a1b-2c3d4e5f6a70"],"kbmail_app":["acme"]}}}`

const complaint = `{"notificationType":"Complaint","complaint":{"feedbackId":"fb-2","complainedRecipients":[{"emailAddress":"x@example.com"}]},
"mail":{"timestamp":"2026-12-06T12:00:00Z","messageId":"ses-2"}}`

const delivery = `{"eventType":"Delivery","delivery":{"recipients":["a@example.com"]},"mail":{"messageId":"ses-3","tags":{"kbmail_app":["sso"]}}}`

func TestParseSNSBounce(t *testing.T) {
	e, err := Parse(sns(t, "sns-1", bounce))
	if err != nil {
		t.Fatal(err)
	}
	if e.ID != "sns-1" || e.Type != Bounce || !e.Permanent() || e.SESMessageID != "ses-1" || e.App != "acme" ||
		e.TaggedID != "0192f3c1-a7b8-7e0d-9a1b-2c3d4e5f6a70" || len(e.Recipients) != 1 || e.Recipients[0] != "kotu@example.com" {
		t.Fatalf("%+v", e)
	}
}

func TestParseRawComplaintAndDelivery(t *testing.T) {
	e, err := Parse([]byte(complaint))
	if err != nil || e.Type != Complaint || e.ID != "fb-2" || e.Recipients[0] != "x@example.com" || e.TaggedID != "" {
		t.Fatalf("%+v %v", e, err)
	}
	d, err := Parse(sns(t, "sns-3", delivery))
	if err != nil || d.Type != Delivery || d.Recipients[0] != "a@example.com" || d.Permanent() {
		t.Fatalf("%+v %v", d, err)
	}
}

func TestParseRejectsJunk(t *testing.T) {
	for _, b := range []string{"", "{}", `{"Type":"SubscriptionConfirmation","Message":"x"}`, `{"eventType":"Bounce","mail":{"messageId":"m"}}`, "not json"} {
		if _, err := Parse([]byte(b)); !errors.Is(err, ErrNotSES) {
			t.Errorf("%q: %v", b, err)
		}
	}
}

// The fields a delivery status notification needs come from the bounce and the mail's common headers.
func TestParseBounceDetailForDSN(t *testing.T) {
	const b = `{"eventType":"Bounce","bounce":{"bounceType":"Permanent","bounceSubType":"General","feedbackId":"fb-9",
"timestamp":"2026-12-08T10:00:05Z","reportingMTA":"dns; a1-2.smtp-out.amazonses.com",
"bouncedRecipients":[{"emailAddress":"Yok@Example.com","action":"failed","status":"5.1.1","diagnosticCode":"smtp; 550 5.1.1 user unknown"}]},
"mail":{"timestamp":"2026-12-08T10:00:00Z","messageId":"ses-9","commonHeaders":{"from":["Ayşe <ayse@globex.example>"],
"date":"Tue, 8 Dec 2026 10:00:00 +0000","messageId":"<abc@globex.example>","subject":"Toplantı"}}}`
	e, err := Parse([]byte(b))
	if err != nil {
		t.Fatal(err)
	}
	if len(e.Bounced) != 1 || e.Bounced[0].Email != "Yok@Example.com" || e.Bounced[0].Status != "5.1.1" ||
		e.Bounced[0].Action != "failed" || e.Bounced[0].Diagnostic != "smtp; 550 5.1.1 user unknown" {
		t.Fatalf("bounced %+v", e.Bounced)
	}
	if e.ReportingMTA != "dns; a1-2.smtp-out.amazonses.com" || e.Subject != "Toplantı" || e.HeaderID != "<abc@globex.example>" ||
		e.HeaderDate == "" || len(e.HeaderFrom) != 1 || e.BouncedAt.IsZero() || e.Recipients[0] != "yok@example.com" {
		t.Fatalf("%+v", e)
	}
}
