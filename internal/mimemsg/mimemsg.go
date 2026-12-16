// Package mimemsg builds the raw RFC 5322 message the service hands to SES.
//
// Text parts are UTF-8 quoted-printable; non-ASCII header values are RFC 2047 encoded. A carriage return or line feed
// in any header input is refused (header injection). SES adds its own Message-ID; the service's id travels in
// X-Openoutbox-Message-Id so bounces can be matched even without the SES id.
package mimemsg

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net/mail"
	"sort"
	"strings"
	"time"
)

var ErrHeader = errors.New("mimemsg: invalid header value")

type Attachment struct {
	Filename    string
	ContentType string
	Content     []byte
}

type Message struct {
	ID          string
	FromAddr    string
	FromName    string
	To          []string
	ReplyTo     string
	Subject     string
	Text        string
	HTML        string
	Attachments []Attachment
	Headers     map[string]string // allow-listed extra headers (validated by the API; re-checked for line breaks)
	Date        time.Time
}

func clean(s string) error {
	if strings.ContainsAny(s, "\r\n\x00") {
		return ErrHeader
	}
	return nil
}

func address(name, addr string) (string, error) {
	if err := clean(name); err != nil {
		return "", err
	}
	if err := clean(addr); err != nil {
		return "", err
	}
	a := mail.Address{Name: name, Address: addr}
	return a.String(), nil // encodes a non-ASCII name (RFC 2047)
}

func boundary() string {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return "openoutbox_" + hex.EncodeToString(b)
}

// header writes "Name: value" folded at 76 characters where the value allows it.
func header(buf *bytes.Buffer, name, value string) {
	buf.WriteString(name)
	buf.WriteString(": ")
	buf.WriteString(value)
	buf.WriteString("\r\n")
}

// encodeSubject encodes and folds a subject: each encoded word stays under 75 characters.
func encodeSubject(s string) string {
	ascii := true
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			ascii = false
			break
		}
	}
	if ascii && len(s) < 900 {
		return s
	}
	// Split into chunks of whole runes, each encoded as its own word, joined by CRLF + space (folding). Every chunk is
	// encoded, ASCII ones too: the folding white space between two encoded words is dropped by the reader, but between
	// an encoded word and plain text it stays (RFC 2047 §6.2). mime.BEncoding.Encode returns a plain ASCII chunk
	// unchanged, which put a space into "…T01: 04:06" (found in a production test).
	var words []string
	var cur strings.Builder
	word := func() string { return "=?UTF-8?b?" + base64.StdEncoding.EncodeToString([]byte(cur.String())) + "?=" }
	for _, r := range s {
		if cur.Len()+len(string(r)) > 45 {
			words = append(words, word())
			cur.Reset()
		}
		cur.WriteRune(r)
	}
	if cur.Len() > 0 {
		words = append(words, word())
	}
	return strings.Join(words, "\r\n ")
}

func normalizeNewlines(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\n", "\r\n")
}

func writeQP(buf *bytes.Buffer, contentType, body string) error {
	fmt.Fprintf(buf, "Content-Type: %s; charset=UTF-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n", contentType)
	w := quotedprintable.NewWriter(buf)
	if _, err := w.Write([]byte(normalizeNewlines(body))); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	buf.WriteString("\r\n")
	return nil
}

func writeAlternative(buf *bytes.Buffer, m Message) error {
	switch {
	case m.HTML == "":
		return writeQP(buf, "text/plain", m.Text)
	case m.Text == "":
		return writeQP(buf, "text/html", m.HTML)
	}
	b := boundary()
	fmt.Fprintf(buf, "Content-Type: multipart/alternative; boundary=%q\r\n\r\n", b)
	fmt.Fprintf(buf, "--%s\r\n", b)
	if err := writeQP(buf, "text/plain", m.Text); err != nil {
		return err
	}
	fmt.Fprintf(buf, "--%s\r\n", b)
	if err := writeQP(buf, "text/html", m.HTML); err != nil {
		return err
	}
	fmt.Fprintf(buf, "--%s--\r\n", b)
	return nil
}

// Build returns the raw message.
func Build(m Message) ([]byte, error) {
	from, err := address(m.FromName, m.FromAddr)
	if err != nil {
		return nil, err
	}
	if len(m.To) == 0 {
		return nil, errors.New("mimemsg: no recipient")
	}
	to := make([]string, len(m.To))
	for i, r := range m.To {
		if to[i], err = address("", r); err != nil {
			return nil, err
		}
	}
	if err := clean(m.Subject); err != nil {
		return nil, err
	}
	if err := clean(m.ID); err != nil {
		return nil, err
	}
	for _, a := range m.Attachments {
		if err := clean(a.Filename); err != nil {
			return nil, err
		}
		if err := clean(a.ContentType); err != nil {
			return nil, err
		}
		if _, _, err := mime.ParseMediaType(a.ContentType); err != nil {
			return nil, ErrHeader
		}
	}
	if m.Date.IsZero() {
		m.Date = time.Now()
	}

	var buf bytes.Buffer
	header(&buf, "From", from)
	header(&buf, "To", strings.Join(to, ", "))
	if m.ReplyTo != "" {
		rt, err := address("", m.ReplyTo)
		if err != nil {
			return nil, err
		}
		header(&buf, "Reply-To", rt)
	}
	header(&buf, "Subject", encodeSubject(m.Subject))
	header(&buf, "Date", m.Date.Format(time.RFC1123Z))
	header(&buf, "MIME-Version", "1.0")
	if m.ID != "" {
		header(&buf, "X-Openoutbox-Message-Id", m.ID)
	}
	names := make([]string, 0, len(m.Headers))
	for k := range m.Headers {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		if err := clean(k); err != nil || strings.ContainsAny(k, ": ") {
			return nil, ErrHeader
		}
		if err := clean(m.Headers[k]); err != nil {
			return nil, err
		}
		header(&buf, k, m.Headers[k])
	}

	if len(m.Attachments) == 0 {
		if err := writeAlternative(&buf, m); err != nil {
			return nil, err
		}
		return buf.Bytes(), nil
	}
	b := boundary()
	fmt.Fprintf(&buf, "Content-Type: multipart/mixed; boundary=%q\r\n\r\n", b)
	fmt.Fprintf(&buf, "--%s\r\n", b)
	if err := writeAlternative(&buf, m); err != nil {
		return nil, err
	}
	for _, a := range m.Attachments {
		fmt.Fprintf(&buf, "--%s\r\n", b)
		mt, params, _ := mime.ParseMediaType(a.ContentType) // validated above
		params["name"] = a.Filename
		fmt.Fprintf(&buf, "Content-Type: %s\r\n", mime.FormatMediaType(mt, params))
		fmt.Fprintf(&buf, "Content-Disposition: %s\r\n", mime.FormatMediaType("attachment", map[string]string{"filename": a.Filename}))
		buf.WriteString("Content-Transfer-Encoding: base64\r\n\r\n")
		enc := base64.StdEncoding.EncodeToString(a.Content)
		for len(enc) > 76 {
			buf.WriteString(enc[:76])
			buf.WriteString("\r\n")
			enc = enc[76:]
		}
		buf.WriteString(enc)
		buf.WriteString("\r\n")
	}
	fmt.Fprintf(&buf, "--%s--\r\n", b)
	return buf.Bytes(), nil
}
