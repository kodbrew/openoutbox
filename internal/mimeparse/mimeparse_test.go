package mimeparse

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kodbrew/openoutbox/internal/mimemsg"
)

func TestRoundTripWithBuilder(t *testing.T) {
	in := mimemsg.Message{
		FromAddr: "noreply@example.org", FromName: "Acme", To: []string{"a@example.com"}, ReplyTo: "destek@example.org",
		Subject: "Şifre sıfırlama bağlantınız", Text: "Merhaba,\nbağlantı: https://id.example.org/x", HTML: "<p>Merhaba</p>",
		Attachments: []mimemsg.Attachment{{Filename: "makbuz.pdf", ContentType: "application/pdf", Content: bytes.Repeat([]byte{0, 1, 2, 250}, 100)}},
		Date:        time.Now(),
	}
	raw, err := mimemsg.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	out, err := Parse(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if out.FromAddr != in.FromAddr || out.FromName != in.FromName || out.ReplyTo != in.ReplyTo || out.Subject != in.Subject {
		t.Fatalf("headers = %+v", out)
	}
	if out.Text != in.Text || out.HTML != in.HTML {
		t.Fatalf("bodies = %q / %q", out.Text, out.HTML)
	}
	if len(out.Attachments) != 1 || out.Attachments[0].Filename != "makbuz.pdf" || !bytes.Equal(out.Attachments[0].Content, in.Attachments[0].Content) {
		t.Fatalf("attachments = %+v", out.Attachments)
	}
}

// What Django's EmailMultiAlternatives (SSO) sends: base64 text, 8bit html, folded headers.
const ssoLike = "Content-Type: multipart/alternative;\r\n boundary=\"===============123==\"\r\n" +
	"MIME-Version: 1.0\r\n" +
	"Subject: =?utf-8?q?Acme_-_Parola_s=C4=B1f=C4=B1rlama?=\r\n" +
	"From: Acme <noreply@example.org>\r\n" +
	"To: kisi@example.com\r\n" +
	"Date: Sat, 06 Dec 2026 12:00:00 -0000\r\n" +
	"Message-ID: <176500000000.1.123@sso-worker>\r\n" +
	"\r\n" +
	"--===============123==\r\n" +
	"Content-Type: text/plain; charset=\"utf-8\"\r\n" +
	"MIME-Version: 1.0\r\n" +
	"Content-Transfer-Encoding: base64\r\n" +
	"\r\n" +
	"UGFyb2xhbsSxesSxIHPEsWbEsXJsYW1hayBpw6dpbjoKaHR0cHM6Ly9pZC5leGFtcGxlLm9yZy9y\r\n" +
	"ZWNvdmVyeQo=\r\n" +
	"--===============123==\r\n" +
	"Content-Type: text/html; charset=\"utf-8\"\r\n" +
	"MIME-Version: 1.0\r\n" +
	"Content-Transfer-Encoding: 8bit\r\n" +
	"\r\n" +
	"<p>Parolanızı sıfırlamak için</p>\r\n" +
	"--===============123==--\r\n"

func TestSSOLike(t *testing.T) {
	out, err := Parse(strings.NewReader(ssoLike))
	if err != nil {
		t.Fatal(err)
	}
	if out.Subject != "Acme - Parola sıfırlama" || out.MessageID != "176500000000.1.123@sso-worker" ||
		len(out.HeaderRcpts) != 1 || out.HeaderRcpts[0] != "kisi@example.com" {
		t.Fatalf("headers = %+v", out)
	}
	if out.Text != "Parolanızı sıfırlamak için:\nhttps://id.example.org/recovery\n" {
		t.Fatalf("text = %q", out.Text)
	}
	if out.HTML != "<p>Parolanızı sıfırlamak için</p>" || len(out.Attachments) != 0 {
		t.Fatalf("html = %q, attachments %d", out.HTML, len(out.Attachments))
	}
}

func TestRefused(t *testing.T) {
	cases := map[string]string{
		"no from":      "To: a@example.com\r\nSubject: x\r\n\r\nbody\r\n",
		"two froms":    "From: a@example.com, b@example.com\r\nSubject: x\r\n\r\nbody\r\n",
		"latin1 body":  "From: a@example.com\r\nContent-Type: text/plain; charset=iso-8859-9\r\n\r\nbody\r\n",
		"latin1 subj":  "From: a@example.com\r\nSubject: =?iso-8859-9?q?x?=\r\n\r\nbody\r\n",
		"unknown cte":  "From: a@example.com\r\nContent-Transfer-Encoding: uuencode\r\n\r\nbody\r\n",
		"no body":      "From: a@example.com\r\nContent-Type: application/pdf\r\n\r\n%PDF\r\n",
		"no boundary":  "From: a@example.com\r\nContent-Type: multipart/mixed\r\n\r\nbody\r\n",
		"not an email": "garbage without headers",
	}
	for name, raw := range cases {
		if _, err := Parse(strings.NewReader(raw)); !errors.Is(err, ErrMalformed) && !errors.Is(err, ErrUnsupported) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestPlainDefault(t *testing.T) {
	out, err := Parse(strings.NewReader("From: a@example.com\r\nSubject: hi\r\n\r\nline1\r\nline2\r\n"))
	if err != nil || out.Text != "line1\nline2\n" {
		t.Fatalf("%+v %v", out, err)
	}
}
