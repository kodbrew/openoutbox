// Package dsn writes delivery status notifications (RFC 3464) for relay mail that SES accepted and a remote server
// bounced later. The relaying mail server got 250 from the service, so it never learns about such a bounce. SES forwards
// bounces to the sender by itself on identities with email feedback forwarding on; for the other sender domains
// (configured with OPENOUTBOX_DSN_DOMAINS) the service writes the DSN.
//
// The report is built from the SES bounce event alone: the relay never stores message content. It goes out through
// SES from mailer-daemon@<sender domain>, without the service's message tags, so a bounce of the report matches no message
// and cannot produce another report.
package dsn

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"mime/quotedprintable"
	"strings"
	"time"

	"github.com/kodbrew/openoutbox/internal/obs"
	"github.com/kodbrew/openoutbox/internal/policy"
	"github.com/kodbrew/openoutbox/internal/ses"
	"github.com/kodbrew/openoutbox/internal/sesevents"
)

// DefaultReportingMTA is used when no host name is configured.
const DefaultReportingMTA = "localhost"

// Build returns the raw report for one SES bounce event of a message whose envelope sender was sender. reportingMTA
// names this service in the report (the relay's SMTP host name); empty means DefaultReportingMTA.
func Build(ev sesevents.Event, sender, reportingMTA string, now time.Time) ([]byte, error) {
	if reportingMTA = oneLine(reportingMTA); reportingMTA == "" {
		reportingMTA = DefaultReportingMTA
	}
	if len(ev.Bounced) == 0 {
		return nil, errors.New("dsn: bounce has no recipients")
	}
	domain := policy.DomainOf(sender)
	if domain == "" {
		return nil, errors.New("dsn: sender has no domain")
	}
	bnd := boundary()
	var b bytes.Buffer
	hdr := func(name, value string) { fmt.Fprintf(&b, "%s: %s\r\n", name, oneLine(value)) }
	hdr("From", "Mail Delivery System <mailer-daemon@"+domain+">")
	hdr("To", "<"+sender+">")
	subject := "Teslim edilemedi / Undelivered Mail Returned to Sender"
	if s := oneLine(ev.Subject); s != "" {
		subject += ": " + s
	}
	hdr("Subject", mime.QEncoding.Encode("utf-8", subject))
	hdr("Date", now.UTC().Format(time.RFC1123Z))
	hdr("Message-ID", "<dsn-"+randomHex(12)+"@"+reportingMTA+">")
	if ev.HeaderID != "" {
		hdr("In-Reply-To", ev.HeaderID)
		hdr("References", ev.HeaderID)
	}
	hdr("Auto-Submitted", "auto-replied")
	hdr("MIME-Version", "1.0")
	hdr("Content-Type", `multipart/report; report-type=delivery-status; boundary="`+bnd+`"`)
	b.WriteString("\r\n")

	// 1. Human-readable part.
	fmt.Fprintf(&b, "--%s\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n", bnd)
	text := "Gönderdiğiniz ileti aşağıdaki alıcılara teslim edilemedi. Alıcının sunucusu iletiyi reddetti.\r\n" +
		"Your message could not be delivered to the recipients below. The recipient's server rejected it.\r\n\r\n"
	if s := oneLine(ev.Subject); s != "" {
		text += "Konu / Subject: " + s + "\r\n"
	}
	if !ev.BouncedAt.IsZero() {
		text += "Zaman / Time: " + ev.BouncedAt.UTC().Format(time.RFC1123Z) + "\r\n"
	}
	text += "\r\n"
	for _, r := range ev.Bounced {
		text += "  " + oneLine(r.Email) + "\r\n"
		if d := oneLine(r.Diagnostic); d != "" {
			text += "    " + d + "\r\n"
		}
	}
	qp := quotedprintable.NewWriter(&b)
	if _, err := qp.Write([]byte(text)); err != nil {
		return nil, err
	}
	if err := qp.Close(); err != nil {
		return nil, err
	}
	b.WriteString("\r\n")

	// 2. Machine-readable part (RFC 3464 §2).
	fmt.Fprintf(&b, "--%s\r\nContent-Type: message/delivery-status\r\n\r\n", bnd)
	fmt.Fprintf(&b, "Reporting-MTA: dns; %s\r\n", reportingMTA)
	if !ev.Timestamp.IsZero() {
		fmt.Fprintf(&b, "Arrival-Date: %s\r\n", ev.Timestamp.UTC().Format(time.RFC1123Z))
	}
	for _, r := range ev.Bounced {
		b.WriteString("\r\n")
		fmt.Fprintf(&b, "Final-Recipient: rfc822; %s\r\n", oneLine(r.Email))
		fmt.Fprintf(&b, "Action: failed\r\n")
		fmt.Fprintf(&b, "Status: %s\r\n", status(r.Status, ev.BounceType))
		if m := remoteMTA(ev.ReportingMTA); m != "" {
			fmt.Fprintf(&b, "Remote-MTA: dns; %s\r\n", m)
		}
		if d := oneLine(r.Diagnostic); d != "" {
			if !strings.Contains(d, ";") {
				d = "smtp; " + d
			}
			fmt.Fprintf(&b, "Diagnostic-Code: %s\r\n", d)
		}
		if !ev.BouncedAt.IsZero() {
			fmt.Fprintf(&b, "Last-Attempt-Date: %s\r\n", ev.BouncedAt.UTC().Format(time.RFC1123Z))
		}
	}
	b.WriteString("\r\n")

	// 3. The original message's headers, as far as SES reports them (the content was never stored).
	fmt.Fprintf(&b, "--%s\r\nContent-Type: text/rfc822-headers\r\n\r\n", bnd)
	if len(ev.HeaderFrom) > 0 {
		fmt.Fprintf(&b, "From: %s\r\n", oneLine(strings.Join(ev.HeaderFrom, ", ")))
	}
	if ev.HeaderDate != "" {
		fmt.Fprintf(&b, "Date: %s\r\n", oneLine(ev.HeaderDate))
	}
	if ev.HeaderID != "" {
		fmt.Fprintf(&b, "Message-ID: %s\r\n", oneLine(ev.HeaderID))
	}
	if ev.Subject != "" {
		fmt.Fprintf(&b, "Subject: %s\r\n", mime.QEncoding.Encode("utf-8", oneLine(ev.Subject)))
	}
	fmt.Fprintf(&b, "\r\n--%s--\r\n", bnd)
	return b.Bytes(), nil
}

// status is the recipient's enhanced status code, or a generic one by bounce type.
func status(s, bounceType string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 5 && (s[0] == '4' || s[0] == '5') && s[1] == '.' {
		return oneLine(s)
	}
	if bounceType == "Transient" {
		return "4.0.0"
	}
	return "5.0.0"
}

// remoteMTA turns SES's "dns; host" into the host name.
func remoteMTA(s string) string {
	s = oneLine(s)
	if _, h, ok := strings.Cut(s, ";"); ok {
		s = h
	}
	return strings.TrimSpace(s)
}

// oneLine removes line breaks and control characters, so a value from the event cannot add a header or a part.
func oneLine(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == '\t' {
			return ' '
		}
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
	return strings.TrimSpace(s)
}

func boundary() string { return "openoutbox-dsn-" + randomHex(12) }

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Notifier sends the report for relay bounces whose sender domain is in Domains.
type Notifier struct {
	Sender  ses.Sender
	Domains map[string]bool // lower-case sender domains the service writes DSNs for (env OPENOUTBOX_DSN_DOMAINS)
	Log     *slog.Logger
	// ReportingMTA is this service's host name in the report (the SMTP host name, OPENOUTBOX_SMTP_DOMAIN).
	ReportingMTA string
	Now          func() time.Time
	// Backoff between attempts on a throttled or transient SES error (default 2 s, 4 s); a rejection is not retried.
	Backoff []time.Duration
}

// Wants reports whether a bounce of a message from sender gets a DSN from the service.
func (n *Notifier) Wants(sender string) bool {
	return n != nil && sender != "" && n.Domains[strings.ToLower(policy.DomainOf(sender))]
}

// Notify builds and sends the report. app is the relay application (for the log); no address is logged.
func (n *Notifier) Notify(ctx context.Context, ev sesevents.Event, sender, app string) error {
	now := time.Now
	if n.Now != nil {
		now = n.Now
	}
	raw, err := Build(ev, sender, n.ReportingMTA, now())
	attrs := []any{slog.String("app", app), slog.String("ses_message_id", ev.SESMessageID),
		slog.Int("rcpt_count", len(ev.Bounced)), slog.String("sender_domain", policy.DomainOf(sender))}
	if err != nil {
		n.Log.ErrorContext(ctx, "delivery status notification not built", append(attrs, obs.Err(err),
			slog.String("event", "relay.dsn_failed"))...)
		return err
	}
	backoff := n.Backoff
	if backoff == nil {
		backoff = []time.Duration{2 * time.Second, 4 * time.Second}
	}
	from := "mailer-daemon@" + strings.ToLower(policy.DomainOf(sender))
	for attempt := 0; ; attempt++ {
		id, err := n.Sender.Send(ctx, ses.Raw{From: from, To: []string{sender}, Data: raw})
		if err == nil {
			n.Log.InfoContext(ctx, "delivery status notification sent", append(attrs, slog.String("event", "relay.dsn_sent"),
				slog.String("dsn_ses_message_id", id))...)
			return nil
		}
		var se *ses.Error
		retry := errors.As(err, &se) && (se.Kind == ses.KindThrottled || se.Kind == ses.KindTransient)
		if !retry || attempt >= len(backoff) {
			n.Log.ErrorContext(ctx, "delivery status notification not sent", append(attrs, obs.Err(err),
				slog.String("event", "relay.dsn_failed"))...)
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(backoff[attempt]):
		}
	}
}
