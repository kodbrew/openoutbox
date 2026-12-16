// Package mimeparse reads a submitted RFC 5322 message (SMTP DATA) into the parts the service queues: sender, reply-to,
// subject, text and HTML bodies and attachments. It accepts what applications such as SSO send
// (multipart/alternative, multipart/mixed, quoted-printable or base64, UTF-8 or US-ASCII) and refuses the rest, so
// the message the service rebuilds is the one the application meant.
package mimeparse

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"strings"
)

var (
	ErrMalformed   = errors.New("mimeparse: malformed message")
	ErrUnsupported = errors.New("mimeparse: unsupported content")
)

type Attachment struct {
	Filename    string
	ContentType string
	Content     []byte
}

type Message struct {
	FromAddr    string
	FromName    string
	ReplyTo     string
	Subject     string
	MessageID   string
	HeaderRcpts []string          // the To and Cc addresses, lower case
	Extra       map[string]string // List-Unsubscribe, List-Unsubscribe-Post, List-Id when present
	Text        string
	HTML        string
	Attachments []Attachment
}

const maxDepth = 4

var wordDecoder = &mime.WordDecoder{CharsetReader: func(charset string, input io.Reader) (io.Reader, error) {
	if okCharset(charset) {
		return input, nil
	}
	return nil, ErrUnsupported
}}

func okCharset(c string) bool {
	switch strings.ToLower(strings.TrimSpace(c)) {
	case "", "utf-8", "utf8", "us-ascii", "ascii":
		return true
	}
	return false
}

// Parse reads the whole message from r.
func Parse(r io.Reader) (Message, error) {
	msg, err := mail.ReadMessage(r)
	if err != nil {
		return Message{}, ErrMalformed
	}
	var out Message
	from, err := msg.Header.AddressList("From")
	if err != nil || len(from) != 1 {
		return Message{}, fmt.Errorf("%w: From must hold exactly one address", ErrMalformed)
	}
	out.FromAddr, out.FromName = from[0].Address, from[0].Name
	if rt := msg.Header.Get("Reply-To"); rt != "" {
		list, err := mail.ParseAddressList(rt)
		if err != nil || len(list) != 1 {
			return Message{}, fmt.Errorf("%w: Reply-To", ErrMalformed)
		}
		out.ReplyTo = list[0].Address
	}
	if out.Subject, err = wordDecoder.DecodeHeader(msg.Header.Get("Subject")); err != nil {
		return Message{}, ErrUnsupported
	}
	out.MessageID = strings.Trim(msg.Header.Get("Message-Id"), " <>")
	for _, h := range []string{"List-Unsubscribe", "List-Unsubscribe-Post", "List-Id"} {
		if v := strings.TrimSpace(msg.Header.Get(h)); v != "" {
			if out.Extra == nil {
				out.Extra = map[string]string{}
			}
			out.Extra[h] = v
		}
	}
	for _, h := range []string{"To", "Cc"} {
		if msg.Header.Get(h) == "" {
			continue
		}
		list, err := msg.Header.AddressList(h)
		if err != nil {
			return Message{}, fmt.Errorf("%w: %s", ErrMalformed, h)
		}
		for _, a := range list {
			out.HeaderRcpts = append(out.HeaderRcpts, strings.ToLower(a.Address))
		}
	}
	if err := walk(&out, msg.Header, msg.Body, 0); err != nil {
		return Message{}, err
	}
	if out.Text == "" && out.HTML == "" {
		return Message{}, fmt.Errorf("%w: no text or html body", ErrUnsupported)
	}
	return out, nil
}

type header interface{ Get(string) string }

func decodeBody(h header, body io.Reader) ([]byte, error) {
	var r io.Reader
	switch strings.ToLower(strings.TrimSpace(h.Get("Content-Transfer-Encoding"))) {
	case "", "7bit", "8bit", "binary":
		r = body
	case "quoted-printable":
		r = quotedprintable.NewReader(body)
	case "base64":
		r = base64.NewDecoder(base64.StdEncoding, &stripSpace{r: body})
	default:
		return nil, ErrUnsupported
	}
	b, err := io.ReadAll(r)
	if err != nil {
		return nil, ErrMalformed
	}
	return b, nil
}

// walk visits one entity: a multipart container recursively, the first text/plain and text/html leaves as the bodies,
// everything else as an attachment.
func walk(out *Message, h header, body io.Reader, depth int) error {
	if depth > maxDepth {
		return fmt.Errorf("%w: nesting too deep", ErrUnsupported)
	}
	ct := h.Get("Content-Type")
	if ct == "" {
		ct = "text/plain; charset=us-ascii"
	}
	mt, params, err := mime.ParseMediaType(ct)
	if err != nil {
		return ErrMalformed
	}
	disp, dparams, _ := mime.ParseMediaType(h.Get("Content-Disposition"))

	if strings.HasPrefix(mt, "multipart/") {
		if params["boundary"] == "" {
			return ErrMalformed
		}
		mr := multipart.NewReader(body, params["boundary"])
		for {
			p, err := mr.NextRawPart() // raw: decode transfer encodings ourselves, the same way at every level
			if err == io.EOF {
				return nil
			}
			if err != nil {
				return ErrMalformed
			}
			if err := walk(out, p.Header, p, depth+1); err != nil {
				return err
			}
		}
	}

	data, err := decodeBody(h, body)
	if err != nil {
		return err
	}
	filename := dparams["filename"]
	if filename == "" {
		filename = params["name"]
	}
	isAttachment := disp == "attachment" || filename != ""
	if !isAttachment && (mt == "text/plain" || mt == "text/html") {
		if !okCharset(params["charset"]) {
			return fmt.Errorf("%w: charset %q", ErrUnsupported, params["charset"])
		}
		text := strings.ReplaceAll(string(data), "\r\n", "\n")
		if mt == "text/plain" && out.Text == "" {
			out.Text = text
			return nil
		}
		if mt == "text/html" && out.HTML == "" {
			out.HTML = text
			return nil
		}
	}
	if filename == "" {
		filename = "attachment"
	}
	if dec, err := wordDecoder.DecodeHeader(filename); err == nil {
		filename = dec
	}
	out.Attachments = append(out.Attachments, Attachment{Filename: filename, ContentType: mt, Content: data})
	return nil
}

// stripSpace drops CR, LF, spaces and tabs from base64 input (lines are folded at 76 characters).
type stripSpace struct{ r io.Reader }

func (s *stripSpace) Read(p []byte) (int, error) {
	for {
		n, err := s.r.Read(p)
		j := 0
		for i := 0; i < n; i++ {
			if c := p[i]; c != '\r' && c != '\n' && c != ' ' && c != '\t' {
				p[j] = c
				j++
			}
		}
		if j > 0 || err != nil {
			return j, err
		}
	}
}
