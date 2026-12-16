// Package sesevents parses the SES delivery events the service receives: SES configuration set → SNS topic → SQS queue.
// A queue message is the SNS envelope (or, with raw message delivery, the SES event itself). Identity notifications
// (notificationType) are read as well as configuration-set events (eventType).
package sesevents

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/kodbrew/openoutbox/internal/ses"
)

var ErrNotSES = errors.New("sesevents: not an SES event")

// Types the service acts on.
const (
	Delivery      = "Delivery"
	Bounce        = "Bounce"
	Complaint     = "Complaint"
	Reject        = "Reject"
	DeliveryDelay = "DeliveryDelay"
	Send          = "Send"
)

type Event struct {
	ID           string // SNS MessageId (or SES feedback id): deduplication key, SQS is at-least-once
	Type         string
	SESMessageID string
	TaggedID     string // the service's message id (tag ses.TagMessage)
	App          string // tag ses.TagApp
	BounceType   string // Permanent | Transient | Undetermined
	BounceSub    string // e.g. General, NoEmail, Suppressed, MailboxFull
	Recipients   []string
	Timestamp    time.Time

	// For a bounce, what a delivery status notification needs (only the relay's DSN reads them; never logged).
	Bounced      []BouncedRecipient
	ReportingMTA string    // e.g. "dns; a1-2.smtp-out.eu-central-1.amazonses.com"
	BouncedAt    time.Time // the bounce's own timestamp
	Subject      string    // mail.commonHeaders
	HeaderFrom   []string
	HeaderID     string // the original Message-ID header
	HeaderDate   string
}

// BouncedRecipient is one entry of an SES bounce's bouncedRecipients.
type BouncedRecipient struct {
	Email      string
	Action     string // "failed"
	Status     string // enhanced status, e.g. "5.1.1"
	Diagnostic string // the remote server's reply, e.g. "smtp; 550 5.1.1 user unknown"
}

// Permanent reports a hard bounce (the address should not be tried again).
func (e Event) Permanent() bool { return e.Type == Bounce && e.BounceType == "Permanent" }

type snsEnvelope struct {
	Type      string `json:"Type"`
	MessageID string `json:"MessageId"`
	Message   string `json:"Message"`
}

type sesBody struct {
	EventType        string `json:"eventType"`
	NotificationType string `json:"notificationType"`
	Mail             struct {
		MessageID     string              `json:"messageId"`
		Timestamp     time.Time           `json:"timestamp"`
		Tags          map[string][]string `json:"tags"`
		CommonHeaders struct {
			From      []string `json:"from"`
			Date      string   `json:"date"`
			MessageID string   `json:"messageId"`
			Subject   string   `json:"subject"`
		} `json:"commonHeaders"`
	} `json:"mail"`
	Bounce *struct {
		BounceType        string    `json:"bounceType"`
		BounceSubType     string    `json:"bounceSubType"`
		FeedbackID        string    `json:"feedbackId"`
		Timestamp         time.Time `json:"timestamp"`
		ReportingMTA      string    `json:"reportingMTA"`
		BouncedRecipients []struct {
			EmailAddress   string `json:"emailAddress"`
			Action         string `json:"action"`
			Status         string `json:"status"`
			DiagnosticCode string `json:"diagnosticCode"`
		} `json:"bouncedRecipients"`
	} `json:"bounce"`
	Complaint *struct {
		FeedbackID           string    `json:"feedbackId"`
		Timestamp            time.Time `json:"timestamp"`
		ComplainedRecipients []struct {
			EmailAddress string `json:"emailAddress"`
		} `json:"complainedRecipients"`
	} `json:"complaint"`
	Delivery *struct {
		Timestamp  time.Time `json:"timestamp"`
		Recipients []string  `json:"recipients"`
	} `json:"delivery"`
	DeliveryDelay *struct {
		Timestamp         time.Time `json:"timestamp"`
		DelayedRecipients []struct {
			EmailAddress string `json:"emailAddress"`
		} `json:"delayedRecipients"`
	} `json:"deliveryDelay"`
}

func first(tags map[string][]string, k string) string {
	if v := tags[k]; len(v) > 0 {
		return v[0]
	}
	return ""
}

// Parse reads one SQS message body.
func Parse(body []byte) (Event, error) {
	raw := body
	var env snsEnvelope
	id := ""
	if err := json.Unmarshal(body, &env); err == nil && env.Type == "Notification" && env.Message != "" {
		raw, id = []byte(env.Message), env.MessageID
	}
	var b sesBody
	if err := json.Unmarshal(raw, &b); err != nil {
		return Event{}, ErrNotSES
	}
	typ := b.EventType
	if typ == "" {
		typ = b.NotificationType
	}
	if typ == "" || b.Mail.MessageID == "" {
		return Event{}, ErrNotSES
	}
	e := Event{ID: id, Type: typ, SESMessageID: b.Mail.MessageID, TaggedID: first(b.Mail.Tags, ses.TagMessage),
		App: first(b.Mail.Tags, ses.TagApp), Timestamp: b.Mail.Timestamp}
	switch typ {
	case Bounce:
		if b.Bounce == nil {
			return Event{}, ErrNotSES
		}
		e.BounceType, e.BounceSub = b.Bounce.BounceType, b.Bounce.BounceSubType
		e.ReportingMTA, e.BouncedAt = b.Bounce.ReportingMTA, b.Bounce.Timestamp
		h := b.Mail.CommonHeaders
		e.Subject, e.HeaderFrom, e.HeaderID, e.HeaderDate = h.Subject, h.From, h.MessageID, h.Date
		for _, r := range b.Bounce.BouncedRecipients {
			e.Recipients = append(e.Recipients, strings.ToLower(r.EmailAddress))
			e.Bounced = append(e.Bounced, BouncedRecipient{Email: r.EmailAddress, Action: r.Action, Status: r.Status,
				Diagnostic: r.DiagnosticCode})
		}
		if e.ID == "" {
			e.ID = b.Bounce.FeedbackID
		}
	case Complaint:
		if b.Complaint == nil {
			return Event{}, ErrNotSES
		}
		for _, r := range b.Complaint.ComplainedRecipients {
			e.Recipients = append(e.Recipients, strings.ToLower(r.EmailAddress))
		}
		if e.ID == "" {
			e.ID = b.Complaint.FeedbackID
		}
	case Delivery:
		if b.Delivery != nil {
			for _, r := range b.Delivery.Recipients {
				e.Recipients = append(e.Recipients, strings.ToLower(r))
			}
		}
	case DeliveryDelay:
		if b.DeliveryDelay != nil {
			for _, r := range b.DeliveryDelay.DelayedRecipients {
				e.Recipients = append(e.Recipients, strings.ToLower(r.EmailAddress))
			}
		}
	}
	if e.ID == "" {
		e.ID = typ + ":" + e.SESMessageID
	}
	return e, nil
}
