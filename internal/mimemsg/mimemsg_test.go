package mimemsg

import (
	"bytes"
	"io"
	"mime"
	"mime/multipart"
	"net/mail"
	"strings"
	"testing"
	"time"
)

func parse(t *testing.T, raw []byte) *mail.Message {
	t.Helper()
	m, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("not a valid message: %v\n%s", err, raw)
	}
	return m
}

func base() Message {
	return Message{
		ID:       "0192f3c1-a7b8-7e0d-9a1b-2c3d4e5f6a70",
		FromAddr: "no-reply@acme.example", FromName: "Acme",
		To: []string{"veli@example.com"}, ReplyTo: "destek@acme.example",
		Subject: "Ödemeniz alındı", Text: "Merhaba,\nteşekkürler.", HTML: "<p>Merhaba</p>",
		Date: time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC),
	}
}

func TestAlternative(t *testing.T) {
	raw, err := Build(base())
	if err != nil {
		t.Fatal(err)
	}
	m := parse(t, raw)
	dec := new(mime.WordDecoder)
	subj, _ := dec.DecodeHeader(m.Header.Get("Subject"))
	if subj != "Ödemeniz alındı" {
		t.Errorf("subject = %q", subj)
	}
	from, err := m.Header.AddressList("From")
	if err != nil || from[0].Name != "Acme" || from[0].Address != "no-reply@acme.example" {
		t.Errorf("from = %v %v", from, err)
	}
	if m.Header.Get("Reply-To") != "<destek@acme.example>" && m.Header.Get("Reply-To") != "destek@acme.example" {
		t.Errorf("reply-to = %q", m.Header.Get("Reply-To"))
	}
	if m.Header.Get("X-Openoutbox-Message-Id") != base().ID {
		t.Errorf("id header = %q", m.Header.Get("X-Openoutbox-Message-Id"))
	}
	mt, params, _ := mime.ParseMediaType(m.Header.Get("Content-Type"))
	if mt != "multipart/alternative" {
		t.Fatalf("content type %s", mt)
	}
	r := multipart.NewReader(m.Body, params["boundary"])
	var types []string
	for {
		p, err := r.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		types = append(types, p.Header.Get("Content-Type"))
		body, _ := io.ReadAll(p) // multipart.Reader decodes quoted-printable
		if strings.HasPrefix(p.Header.Get("Content-Type"), "text/plain") && string(body) != "Merhaba,\r\nteşekkürler." {
			t.Errorf("text body = %q", body)
		}
	}
	if len(types) != 2 || !strings.HasPrefix(types[0], "text/plain") || !strings.HasPrefix(types[1], "text/html") {
		t.Errorf("parts = %v", types)
	}
}

func TestAttachment(t *testing.T) {
	msg := base()
	msg.Attachments = []Attachment{{Filename: "makbuz.pdf", ContentType: "application/pdf", Content: []byte("%PDF-1.7 fake")}}
	raw, err := Build(msg)
	if err != nil {
		t.Fatal(err)
	}
	m := parse(t, raw)
	mt, params, _ := mime.ParseMediaType(m.Header.Get("Content-Type"))
	if mt != "multipart/mixed" {
		t.Fatalf("content type %s", mt)
	}
	r := multipart.NewReader(m.Body, params["boundary"])
	p1, _ := r.NextPart()
	if !strings.HasPrefix(p1.Header.Get("Content-Type"), "multipart/alternative") {
		t.Fatalf("first part %s", p1.Header.Get("Content-Type"))
	}
	p2, err := r.NextPart()
	if err != nil {
		t.Fatal(err)
	}
	if p2.FileName() != "makbuz.pdf" {
		t.Errorf("filename = %q", p2.FileName())
	}
}

func TestOnlyText(t *testing.T) {
	msg := base()
	msg.HTML = ""
	raw, err := Build(msg)
	if err != nil {
		t.Fatal(err)
	}
	m := parse(t, raw)
	if mt, _, _ := mime.ParseMediaType(m.Header.Get("Content-Type")); mt != "text/plain" {
		t.Fatalf("content type %s", mt)
	}
}

func TestHeaderInjectionRefused(t *testing.T) {
	for _, mut := range []func(*Message){
		func(m *Message) { m.Subject = "hi\r\nBcc: x@evil.test" },
		func(m *Message) { m.FromName = "K\nBcc: x@evil.test" },
		func(m *Message) { m.To = []string{"a@example.com\r\nBcc: x@evil.test"} },
		func(m *Message) {
			m.Attachments = []Attachment{{Filename: "a\r\n.pdf", ContentType: "application/pdf"}}
		},
		func(m *Message) { m.Attachments = []Attachment{{Filename: "a.pdf", ContentType: "text/html\r\nX: y"}} },
	} {
		msg := base()
		mut(&msg)
		if _, err := Build(msg); err == nil {
			t.Errorf("header injection accepted: %+v", msg)
		}
	}
}

func TestLongNonASCIISubjectFolds(t *testing.T) {
	msg := base()
	msg.Subject = strings.Repeat("Şifre sıfırlama bağlantınız ", 10)
	raw, err := Build(msg)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(raw), "\r\n") {
		if len(line) > 998 {
			t.Fatalf("line longer than 998 octets")
		}
	}
	m := parse(t, raw)
	dec := new(mime.WordDecoder)
	if s, _ := dec.DecodeHeader(m.Header.Get("Subject")); s != msg.Subject {
		t.Errorf("subject round trip = %q", s)
	}
}

func TestExtraHeaders(t *testing.T) {
	msg := base()
	msg.Headers = map[string]string{"List-Unsubscribe": "<https://globex.example/u/1>", "List-Unsubscribe-Post": "List-Unsubscribe=One-Click"}
	raw, err := Build(msg)
	if err != nil {
		t.Fatal(err)
	}
	m := parse(t, raw)
	if m.Header.Get("List-Unsubscribe") != "<https://globex.example/u/1>" || m.Header.Get("List-Unsubscribe-Post") != "List-Unsubscribe=One-Click" {
		t.Fatalf("headers = %v", m.Header)
	}
	msg.Headers = map[string]string{"List-Id": "a\nBcc: x@evil.test"}
	if _, err := Build(msg); err == nil {
		t.Fatal("injected header accepted")
	}
}

func TestAttachmentKeepsCharset(t *testing.T) {
	msg := base()
	msg.Attachments = []Attachment{{Filename: "fatura.html", ContentType: "text/html; charset=utf-8", Content: []byte("<p>Şükran</p>")}}
	raw, err := Build(msg)
	if err != nil {
		t.Fatal(err)
	}
	m := parse(t, raw)
	_, params, _ := mime.ParseMediaType(m.Header.Get("Content-Type"))
	r := multipart.NewReader(m.Body, params["boundary"])
	if _, err := r.NextPart(); err != nil {
		t.Fatal(err)
	}
	p2, err := r.NextPart()
	if err != nil {
		t.Fatal(err)
	}
	mt, ps, err := mime.ParseMediaType(p2.Header.Get("Content-Type"))
	if err != nil || mt != "text/html" || ps["charset"] != "utf-8" || ps["name"] != "fatura.html" {
		t.Fatalf("attachment content type %q (%v)", p2.Header.Get("Content-Type"), err)
	}
}

// A non-ASCII subject whose tail is plain ASCII: every folded chunk must be an encoded word, or the reader shows the
// folding space ("Acme test 1/3 · hesap · 2026-12-08T01: 04:06.806Z", 8 Dec).
func TestFoldedSubjectHasNoExtraSpace(t *testing.T) {
	for _, subj := range []string{
		"Acme test 1/3 · hesap · 2026-12-08T01:04:06.806Z",
		"Acme test 2/3 · ek · 2026-12-08T01:04:06.806Z",
		"Ş" + strings.Repeat("a", 120),
	} {
		msg := base()
		msg.Subject = subj
		raw, err := Build(msg)
		if err != nil {
			t.Fatal(err)
		}
		m := parse(t, raw)
		got, err := new(mime.WordDecoder).DecodeHeader(m.Header.Get("Subject"))
		if err != nil || got != subj {
			t.Errorf("subject %q decoded as %q (%v); raw %q", subj, got, err, m.Header.Get("Subject"))
		}
	}
}
