package dsn_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"mime"
	"mime/multipart"
	"net/mail"
	"strings"
	"testing"
	"time"

	"github.com/kodbrew/openoutbox/internal/dsn"
	"github.com/kodbrew/openoutbox/internal/ses"
	"github.com/kodbrew/openoutbox/internal/sesevents"
)

func bounce() sesevents.Event {
	return sesevents.Event{
		Type: sesevents.Bounce, BounceType: "Permanent", SESMessageID: "ses-1",
		Timestamp: time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC), BouncedAt: time.Date(2026, 12, 8, 10, 0, 5, 0, time.UTC),
		ReportingMTA: "dns; a1-2.smtp-out.eu-central-1.amazonses.com",
		Subject:      "Toplantı notları\r\nBcc: evil@example.com", HeaderID: "<abc@globex.example>",
		HeaderFrom: []string{"Ayşe <ayse@globex.example>"}, HeaderDate: "Tue, 8 Dec 2026 10:00:00 +0000",
		Bounced: []sesevents.BouncedRecipient{{Email: "yok@example.com", Action: "failed", Status: "5.1.1",
			Diagnostic: "smtp; 550 5.1.1 user unknown"}},
	}
}

func TestBuildIsAnRFC3464Report(t *testing.T) {
	raw, err := dsn.Build(bounce(), "ayse@globex.example", "mail.example.org", time.Date(2026, 12, 8, 10, 1, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("\nBcc:")) {
		t.Fatalf("a line break in the subject added a header:\n%s", raw)
	}
	m, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Header.Get("From"); got != "Mail Delivery System <mailer-daemon@globex.example>" {
		t.Errorf("From = %q", got)
	}
	if got := m.Header.Get("To"); got != "<ayse@globex.example>" {
		t.Errorf("To = %q", got)
	}
	if m.Header.Get("Auto-Submitted") != "auto-replied" || m.Header.Get("In-Reply-To") != "<abc@globex.example>" {
		t.Errorf("headers = %v", m.Header)
	}
	subj, err := new(mime.WordDecoder).DecodeHeader(m.Header.Get("Subject"))
	if err != nil || !strings.Contains(subj, "Toplantı notları") {
		t.Errorf("Subject = %q, %v", subj, err)
	}
	mt, params, err := mime.ParseMediaType(m.Header.Get("Content-Type"))
	if err != nil || mt != "multipart/report" || params["report-type"] != "delivery-status" {
		t.Fatalf("Content-Type %s %v %v", mt, params, err)
	}
	r := multipart.NewReader(m.Body, params["boundary"])
	var types []string
	var parts []string
	for {
		p, err := r.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(p) // the multipart reader decodes quoted-printable
		types = append(types, strings.Split(p.Header.Get("Content-Type"), ";")[0])
		parts = append(parts, string(b))
	}
	if strings.Join(types, ",") != "text/plain,message/delivery-status,text/rfc822-headers" {
		t.Fatalf("parts = %v", types)
	}
	if !strings.Contains(parts[0], "teslim edilemedi") || !strings.Contains(parts[0], "yok@example.com") ||
		!strings.Contains(parts[0], "550 5.1.1 user unknown") {
		t.Errorf("text part:\n%s", parts[0])
	}
	for _, want := range []string{"Reporting-MTA: dns; mail.example.org", "Final-Recipient: rfc822; yok@example.com",
		"Action: failed", "Status: 5.1.1", "Remote-MTA: dns; a1-2.smtp-out.eu-central-1.amazonses.com",
		"Diagnostic-Code: smtp; 550 5.1.1 user unknown"} {
		if !strings.Contains(parts[1], want) {
			t.Errorf("delivery-status lacks %q:\n%s", want, parts[1])
		}
	}
	if !strings.Contains(parts[2], "Message-ID: <abc@globex.example>") {
		t.Errorf("headers part:\n%s", parts[2])
	}
}

func TestStatusFallsBackByBounceType(t *testing.T) {
	ev := bounce()
	ev.BounceType = "Transient"
	ev.Bounced[0].Status, ev.Bounced[0].Diagnostic = "", ""
	raw, err := dsn.Build(ev, "ayse@globex.example", "mail.example.org", time.Now())
	if err != nil || !bytes.Contains(raw, []byte("Status: 4.0.0")) || bytes.Contains(raw, []byte("Diagnostic-Code")) {
		t.Fatalf("%v\n%s", err, raw)
	}
	if _, err := dsn.Build(sesevents.Event{}, "ayse@globex.example", "mail.example.org", time.Now()); err == nil {
		t.Fatal("a bounce without recipients built a report")
	}
}

func TestReportingMTADefaultsWhenUnset(t *testing.T) {
	raw, err := dsn.Build(bounce(), "ayse@globex.example", "", time.Now())
	if err != nil || !bytes.Contains(raw, []byte("Reporting-MTA: dns; "+dsn.DefaultReportingMTA+"\r\n")) {
		t.Fatalf("%v\n%s", err, raw)
	}
}

type fakeSender struct {
	errs []error
	sent []ses.Raw
}

func (f *fakeSender) Send(_ context.Context, m ses.Raw) (string, error) {
	f.sent = append(f.sent, m)
	if len(f.errs) > 0 {
		err := f.errs[0]
		f.errs = f.errs[1:]
		return "", err
	}
	return "ses-dsn", nil
}

func notifier(s ses.Sender, log *bytes.Buffer) *dsn.Notifier {
	return &dsn.Notifier{Sender: s, Domains: map[string]bool{"globex.example": true}, Log: slog.New(slog.NewJSONHandler(log, nil)),
		Backoff: []time.Duration{time.Millisecond, time.Millisecond}}
}

func TestNotifierWants(t *testing.T) {
	n := notifier(&fakeSender{}, &bytes.Buffer{})
	if !n.Wants("Ayse@GLOBEX.example") || n.Wants("staff@initech.example") || n.Wants("") {
		t.Fatal("Wants")
	}
	var none *dsn.Notifier
	if none.Wants("ayse@globex.example") {
		t.Fatal("a nil notifier wants a report")
	}
}

func TestNotifierRetriesOnlyTransientErrors(t *testing.T) {
	var log bytes.Buffer
	s := &fakeSender{errs: []error{&ses.Error{Kind: ses.KindThrottled}, &ses.Error{Kind: ses.KindTransient}}}
	if err := notifier(s, &log).Notify(context.Background(), bounce(), "ayse@globex.example", "mailhost"); err != nil {
		t.Fatal(err)
	}
	if len(s.sent) != 3 || s.sent[2].From != "mailer-daemon@globex.example" || s.sent[2].To[0] != "ayse@globex.example" ||
		s.sent[2].ConfigurationSet != "" || len(s.sent[2].Tags) != 0 {
		t.Fatalf("sent %+v", s.sent)
	}
	if !strings.Contains(log.String(), `"event":"relay.dsn_sent"`) || strings.Contains(log.String(), "ayse@") ||
		strings.Contains(log.String(), "yok@") {
		t.Fatalf("log: %s", log.String())
	}

	log.Reset()
	s = &fakeSender{errs: []error{&ses.Error{Kind: ses.KindRejected}}}
	if err := notifier(s, &log).Notify(context.Background(), bounce(), "ayse@globex.example", "mailhost"); err == nil || len(s.sent) != 1 {
		t.Fatalf("rejected: %v, %d attempts", err, len(s.sent))
	}
	if !strings.Contains(log.String(), `"event":"relay.dsn_failed"`) {
		t.Fatalf("log: %s", log.String())
	}
}
