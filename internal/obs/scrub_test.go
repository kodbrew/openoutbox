package obs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

func TestScrubString(t *testing.T) {
	const jwt = "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjMifQ.c2lnbmF0dXJl"
	for _, tc := range []struct{ in, want string }{
		// e-mail addresses
		{"send to ayse.yilmaz@example.com now", "send to [email] now"},
		{"<Veli.Ozel+tag@mail.example.co.uk>", "<[email]>"},
		{"rcpt=user%40example.com", "rcpt=[email]"},
		{"a@b.cd,c@d.ef", "[email],[email]"},
		// IP addresses
		{"dial tcp 192.0.2.7:5432: connect: connection refused", "dial tcp [ip]:5432: connect: connection refused"},
		{"from 198.51.100.1.", "from [ip]."},
		{"client 2001:db8::1 refused", "client [ip] refused"},
		{"[2001:db8:0:0:0:0:2:1]:443", "[[ip]]:443"},
		{"fe80::1%eth0 up", "[ip] up"},
		{"mapped ::ffff:192.0.2.128 x", "mapped [ip] x"},
		{"host:2001:db8::42", "host:[ip]"},
		{"loopback ::1", "loopback [ip]"},
		// JWTs and credentials
		{"token " + jwt, "token [jwt]"},
		{"Authorization: Bearer abc.DEF-123_xyz", "Authorization: [Filtered]"},
		{"Bearer abc.DEF-123_xyz", "Bearer [Filtered]"},
		{"bearer abcdefgh", "bearer [Filtered]"},
		{"Basic dXNlcjpwYXNzd29yZA==", "Basic [Filtered]"},
		{"GET /cb?code=1&access_token=s3cr3t&x=1", "GET /cb?[Filtered]"},
		{`password: "hunter2 x" next`, `password: "[Filtered]" next`},
		{"api_key=AKIA123;other=1", "api_key=[Filtered];other=1"},
		{"client_secret='abc'", "client_secret='[Filtered]'"},
		// authorization-type names: the whole field, up to "," ";" or the end of the line
		{"Authorization: Token abcdefghijklmnopqrstuv", "Authorization: [Filtered]"},
		{"Token abcdefghijklmnopqrstuv", "Token [Filtered]"},
		{"password: correct horse battery", "password: [Filtered]"},
		{"password=correct horse battery, user=u", "password=[Filtered], user=u"},
		{"passwd=a b;next=1", "passwd=[Filtered];next=1"},
		{"pwd=hunter2", "pwd=[Filtered]"},
		{"Authorization: AWS4-HMAC-SHA256 Credential=AKIAEXAMPLE/20261215/eu-west-1/ses/aws4_request, SignedHeaders=host;x-amz-date, Signature=fe5f80f77d5fa3be", "Authorization: [Filtered], SignedHeaders=host;x-amz-date, Signature=[Filtered]"},
		{"AWS4-HMAC-SHA256 Credential=AKIAEXAMPLE/20261215/eu-west-1/ses/aws4_request, Signature=fe5f80f77d5fa3be", "AWS4-HMAC-SHA256 Credential=[Filtered], Signature=[Filtered]"},
		{`Digest username="u", realm="r", nonce="n1", response="6629fae49393a05397450978507c4ef1"`, "Digest [Filtered]"},
		{`Authorization: Digest username="u", response="6629fae4"`, "Authorization: [Filtered]"},
		{"Cookie: kb_sid=1; theme=dark", "Cookie: [Filtered]"},
		// JSON pairs: quoted names and values
		{`{"password":"a b c","token":"x"}`, `{"password":"[Filtered]","token":"[Filtered]"}`},
		{`{"user":"u", "api_key": "k-1", "n": 2}`, `{"user":"u", "api_key": "[Filtered]", "n": 2}`},
		{`{'secret': 'x y'}`, `{'secret': '[Filtered]'}`},
		// query strings in absolute and relative URLs
		{"POST https://email.eu-west-1.amazonaws.com/v2/email?X-Amz-Signature=abc&x=1 failed", "POST https://email.eu-west-1.amazonaws.com/v2/email?[Filtered] failed"},
		{"https://example.com?x=1", "https://example.com?[Filtered]"},
		{"redirect /callback?code=abc#frag", "redirect /callback?[Filtered]#frag"},
		{"why? because", "why? because"},
		// free-text names
		{"signature=abc123", "signature=[Filtered]"},
		{"sig=abc123 next", "sig=[Filtered] next"},
		{"key=abc123", "key=[Filtered]"},
		{"aws_secret_access_key = wJalrXUtn", "aws_secret_access_key = [Filtered]"},
		{"code=482913", "code=[Filtered]"},
		{"otp: 482913", "otp: [Filtered]"},
		{"session=abc123", "session=[Filtered]"},
		{"session_id=abc123", "session_id=[Filtered]"},
		{"csrf_token=abc", "csrf_token=[Filtered]"},
		{"_secret=abc", "_secret=[Filtered]"},
		{" __token: xyz", " __token: [Filtered]"},
		{"x_password=abc d", "x_password=[Filtered]"},
		{"1token: xxxxxxxxxxxxxxxx", "1token: [Filtered]"},
		{"--password=abc", "--password=[Filtered]"},
		{"cfg.api_key=k1 next", "cfg.api_key=[Filtered] next"},
		{"_sig=abc", "_sig=[Filtered]"},
		{"rcpt_domain=gmail.com", "rcpt_domain=gmail.com"},
		{"12:30:45 token revoked", "12:30:45 token revoked"},
		{"monkey=banana", "monkey=banana"},
		{"StatusCode: 400", "StatusCode: 400"},
		// Postgres details
		{`ERROR: duplicate key value violates unique constraint "x_pkey" (SQLSTATE 23505) Key (app, email)=(acme, ayse@example.com) already exists.`, `ERROR: duplicate key value violates unique constraint "x_pkey" (SQLSTATE 23505) Key (app, email)=([Filtered]) already exists.`},
		{"new row violates check constraint \"c\" Failing row contains (1, ayse@example.com, secret text).", "new row violates check constraint \"c\" Failing row contains ([Filtered])."},
		{"/app/internal/api/api.go:57 +0x1a", "/app/internal/api/api.go:57 +0x1a"},
		{"postgres://app:p4ss@db.internal:5432/mail", "postgres://[Filtered]@db.internal:5432/mail"},
		{"https://user@example.com/x", "https://[Filtered]@example.com/x"},
		// must stay as they are
		{"gmail.com", "gmail.com"},
		{"message 0b8f2c9e-6a1d-4f7e-9c3b-2d5e8a1f7b60 queued", "message 0b8f2c9e-6a1d-4f7e-9c3b-2d5e8a1f7b60 queued"},
		{"0100018c1a2b3c4d-5e6f7a8b-1234-5678-9abc-def012345678-000000", "0100018c1a2b3c4d-5e6f7a8b-1234-5678-9abc-def012345678-000000"},
		{"2026-12-15T10:20:30.123Z", "2026-12-15T10:20:30.123Z"},
		{"took 12:30:45", "took 12:30:45"},
		{"aa:bb:cc:dd:ee:ff", "aa:bb:cc:dd:ee:ff"},
		{"sha256:abcdef0123", "sha256:abcdef0123"},
		{"version 1.26.12", "version 1.26.12"},
		{"a :: b", "a :: b"},
		{"/openoutbox.v1.MailService/Send", "/openoutbox.v1.MailService/Send"},
		{"token revoked", "token revoked"},
		{"oobk_live_ab12", "oobk_live_ab12"},
		// bare token secrets (split so the secret scanner does not flag the fixtures)
		{"auth failed for oobs_" + "live_AbCdEfGhIjKlMnOpQrStUvWxYz0123456789-_abcde now", "auth failed for [Filtered] now"},
		{"got kbms_" + "test_AbCdEfGhIjKlMnOp", "got [Filtered]"},
		{"oobs_live_short", "oobs_live_short"},
		{"", ""},
	} {
		if got := scrubString(tc.in); got != tc.want {
			t.Errorf("scrubString(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestScrubStringCapsAndInvalidUTF8(t *testing.T) {
	long := strings.Repeat("ş", maxValueRunes+10)
	got := scrubString(long)
	if !strings.HasSuffix(got, truncatedMark) || strings.Count(got, "ş") != maxValueRunes {
		t.Fatalf("not capped at %d characters: %d", maxValueRunes, len([]rune(got)))
	}
	if got := scrubString("a\xffb"); got != "a�b" {
		t.Fatalf("invalid UTF-8: %q", got)
	}
}

func TestSecretKey(t *testing.T) {
	for k, want := range map[string]bool{
		"token": true, "Token": true, "accessToken": true, "X-Api-Key": true, "api_key": true, "apikey": true,
		"client_secret": true, "Password": true, "passwd": true, "Authorization": true, "set_cookie": true,
		"private_key": true, "aws_credentials": true,
		"subject": true, "html": true, "text": true, "body_text": true, "recipients": true, "to": true, "reply_to": true,
		"Subject": true, "replyTo": true,
		"rcpt_domain": false, "rcpt_count": false, "message_id": false, "ses_message_id": false, "app": false,
		"caller": false, "from": false, "event": false, "detail": false, "total": false, "topic": false,
		"text_length": false, "context": false, "mode": false,
	} {
		if got := secretKey(k); got != want {
			t.Errorf("secretKey(%q) = %v, want %v", k, got, want)
		}
	}
}

type secretStruct struct {
	Name     string            `json:"name"`
	Password string            `json:"password"`
	Email    string            `json:"email"`
	Headers  map[string]string `json:"headers"`
	Nested   []map[string]any  `json:"nested"`
}

func TestLogMasking(t *testing.T) {
	var buf syncBuffer
	log := NewLogger(&buf, slog.LevelDebug)
	log.Info("mail to ayse@example.com failed",
		slog.String("token", "oobk_live_123"),
		slog.String("Authorization", "Bearer abc"),
		slog.String("subject", "Your invoice"),
		slog.String("to", "normal"), // a state name under "to" is still masked: the key is reserved for recipients
		slog.String("rcpt_domain", "gmail.com"),
		slog.String("message_id", "0b8f2c9e-6a1d-4f7e-9c3b-2d5e8a1f7b60"),
		slog.String("ses_message_id", "0100018c1a2b3c4d-5e6f7a8b-000000"),
		slog.Int("token_count", 3),
		slog.Int("password_attempts", 3),
		slog.Bool("token_valid", true),
		slog.String("secret_hint", ""),
		slog.Group("req", slog.String("api_key", "x"), slog.String("client", "192.0.2.3"),
			slog.Group("deep", slog.String("reply_to", "a@b.co"), slog.String("note", "call 2001:db8::7"))),
		slog.Group("credentials", slog.String("user", "u")),
		slog.Any("obj", secretStruct{Name: "n", Password: "p", Email: "veli@example.org",
			Headers: map[string]string{"Cookie": "kb_sid=1", "X-Trace": "ok", "veli@example.org": "v"},
			Nested:  []map[string]any{{"secret": 1, "count": 2}}}),
		slog.Any("raw", []byte("binary secret")),
		slog.Any("cause", errors.New("dial 192.0.2.9: refused")),
		Err(errors.New("smtp: 550 user ayse@example.com unknown, password=hunter2")),
	)
	ls := parseLines(t, buf.String())
	if len(ls) != 1 {
		t.Fatalf("lines: %d", len(ls))
	}
	l := ls[0]
	out := buf.String()
	for _, leak := range []string{"ayse@", "oobk_live_123", "Bearer abc", "Your invoice", "192.0.2.3", "2001:db8", "a@b.co",
		`"p"`, "veli@", "kb_sid=1", "binary secret", "hunter2", "192.0.2.9"} {
		if strings.Contains(out, leak) {
			t.Errorf("line contains %q: %s", leak, out)
		}
	}
	want := map[string]any{
		"msg": "mail to [email] failed", "token": filtered, "Authorization": filtered, "subject": filtered, "to": filtered,
		"rcpt_domain": "gmail.com", "message_id": "0b8f2c9e-6a1d-4f7e-9c3b-2d5e8a1f7b60",
		"ses_message_id": "0100018c1a2b3c4d-5e6f7a8b-000000", "token_count": 3.0, "password_attempts": filtered,
		"token_valid": true, "secret_hint": "", "credentials": filtered, "raw": "[binary 13 bytes]",
	}
	for k, v := range want {
		if l[k] != v {
			t.Errorf("%s = %#v, want %#v", k, l[k], v)
		}
	}
	req := l["req"].(map[string]any)
	if req["api_key"] != filtered || req["client"] != "[ip]" {
		t.Errorf("req = %v", req)
	}
	deep := req["deep"].(map[string]any)
	if deep["reply_to"] != filtered || deep["note"] != "call [ip]" {
		t.Errorf("deep = %v", deep)
	}
	obj := l["obj"].(map[string]any)
	if obj["password"] != filtered || obj["email"] != filtered || obj["name"] != "n" {
		t.Errorf("obj = %v", obj)
	}
	hdr := obj["headers"].(map[string]any)
	if hdr["Cookie"] != filtered || hdr["X-Trace"] != "ok" || hdr["[email]"] != "v" {
		t.Errorf("headers = %v", hdr)
	}
	if n := obj["nested"].([]any)[0].(map[string]any); n["secret"] != filtered || n["count"] != 2.0 {
		t.Errorf("nested = %v", n)
	}
	if c := l["cause"].(map[string]any); c["message"] != "dial [ip]: refused" || c["type"] != "*errors.errorString" {
		t.Errorf("cause = %v", c)
	}
	e := l["err"].(map[string]any)
	if e["message"] != "smtp: 550 user [email] unknown, password=[Filtered]" {
		t.Errorf("err.message = %v", e["message"])
	}
}

func TestLoggerWithAttrsAndGroupMasking(t *testing.T) {
	var buf syncBuffer
	log := NewLogger(&buf, slog.LevelInfo).With(slog.String("password", "x")).WithGroup("secret").With(slog.String("a", "b"))
	log.Info("m", slog.String("c", "d"))
	l := parseLines(t, buf.String())[0]
	if l["password"] != filtered || l["secret"] != filtered {
		t.Fatalf("line = %v", l)
	}
}

func TestScrubSpanAttributes(t *testing.T) {
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(&spanExporter{next: exp, report: &exportReporter{log: NewLogger(&syncBuffer{}, nil)}}))
	_, span := tp.Tracer("t").Start(context.Background(), "op")
	span.SetAttributes(
		attribute.String("db.query.text", "SELECT 1 WHERE a = 'ayse@example.com'"),
		attribute.String("auth.token", "s3cr3t"),
		attribute.Int("token", 5),
		attribute.Bool("token.valid", true),
		attribute.String("net.peer", "198.51.100.4"),
		attribute.StringSlice("rcpts", []string{"a@b.io", "ok"}),
		attribute.String("message_id", "0b8f2c9e-6a1d-4f7e-9c3b-2d5e8a1f7b60"),
	)
	span.AddEvent("note", trace.WithAttributes(attribute.String("to", "x@y.io")))
	span.End()
	_ = tp.ForceFlush(context.Background())
	got := exp.GetSpans()
	if len(got) != 1 {
		t.Fatal(len(got))
	}
	s := got[0]
	for k, want := range map[string]string{
		"db.query.text": "SELECT 1 WHERE a = '[email]'", "auth.token": filtered, "token": filtered, "token.valid": "true",
		"net.peer": "[ip]", "rcpts": `["[email]","ok"]`, "message_id": "0b8f2c9e-6a1d-4f7e-9c3b-2d5e8a1f7b60",
	} {
		v, ok := spanAttr(s, k)
		if !ok || v.String() != want {
			t.Errorf("%s = %q, want %q", k, v.String(), want)
		}
	}
	if ev := s.Events[0].Attributes[0]; ev.Value.AsString() != filtered {
		t.Errorf("event attribute = %v", ev)
	}
}

func TestExportReporterRateLimit(t *testing.T) {
	var buf syncBuffer
	now := time.Unix(1000, 0)
	r := &exportReporter{log: NewLogger(&buf, nil), now: func() time.Time { return now }}
	r.report(errors.New("a"))
	r.report(errors.New("b"))
	now = now.Add(59 * time.Second)
	r.report(errors.New("c"))
	now = now.Add(2 * time.Second)
	r.report(errors.New("d"))
	ls := parseLines(t, buf.String())
	if len(ls) != 2 || ls[0]["level"] != "warn" || ls[0]["event"] != "telemetry.export_failed" {
		t.Fatalf("lines = %v", ls)
	}
}

// TestScrubSpanNestedAttributes: SLICE and MAP values are walked (secret keys inside maps, strings scrubbed at every
// level), bytes are never exported, and numbers under secret keys follow the log rule (kept only under a
// counter-like key).
func TestScrubSpanNestedAttributes(t *testing.T) {
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(&spanExporter{next: exp, report: &exportReporter{log: NewLogger(&syncBuffer{}, nil)}}))
	_, span := tp.Tracer("t").Start(context.Background(), "op")
	span.SetAttributes(
		attribute.ByteSlice("payload.raw", []byte("secret bytes")),
		attribute.ByteSlice("blob", []byte("secret bytes")),
		attribute.Slice("mixed", attribute.StringValue("ayse@example.com"), attribute.IntValue(4),
			attribute.MapValue(attribute.String("password", "p"), attribute.String("host", "198.51.100.7"))),
		attribute.Map("req",
			attribute.String("api_key", "k"),
			attribute.String("veli@example.org", "v"),
			attribute.Int("token_count", 3),
			attribute.Int("password_attempts", 3),
			attribute.Map("deep", attribute.String("note", "from 2001:db8::7"), attribute.Bool("token_valid", true))),
		attribute.Int("token_count", 3),
		attribute.Int("password_attempts", 3),
		attribute.String("veli@example.org", "x"),
	)
	span.End()
	_ = tp.ForceFlush(context.Background())
	s := exp.GetSpans()[0]
	out := fmt.Sprint(s.Attributes)
	for _, leak := range []string{"secret bytes", "ayse@", "veli@", "198.51.100.7", "2001:db8", `"p"`} {
		if strings.Contains(out, leak) {
			t.Errorf("span attributes contain %q: %s", leak, out)
		}
	}
	for _, k := range []string{"payload.raw", "blob", "password_attempts"} {
		if v, _ := spanAttr(s, k); v.AsString() != filtered {
			t.Errorf("%s = %v", k, v.String())
		}
	}
	if v, _ := spanAttr(s, "token_count"); v.AsInt64() != 3 {
		t.Errorf("token_count = %v", v.String())
	}
	if _, ok := spanAttr(s, "[email]"); !ok {
		t.Errorf("e-mail key not masked: %s", out)
	}
	mixed, _ := spanAttr(s, "mixed")
	ms := mixed.AsSlice()
	if len(ms) != 3 || ms[0].AsString() != "[email]" || ms[1].AsInt64() != 4 {
		t.Fatalf("mixed = %v", mixed.String())
	}
	inner := map[string]attribute.Value{}
	for _, kv := range ms[2].AsMap() {
		inner[string(kv.Key)] = kv.Value
	}
	if inner["password"].AsString() != filtered || inner["host"].AsString() != "[ip]" {
		t.Errorf("mixed map = %v", ms[2].String())
	}
	req, _ := spanAttr(s, "req")
	rm := map[string]attribute.Value{}
	for _, kv := range req.AsMap() {
		rm[string(kv.Key)] = kv.Value
	}
	if rm["api_key"].AsString() != filtered || rm["[email]"].AsString() != "v" || rm["token_count"].AsInt64() != 3 ||
		rm["password_attempts"].AsString() != filtered {
		t.Errorf("req = %v", req.String())
	}
	deep := map[string]attribute.Value{}
	for _, kv := range rm["deep"].AsMap() {
		deep[string(kv.Key)] = kv.Value
	}
	if deep["note"].AsString() != "from [ip]" || !deep["token_valid"].AsBool() {
		t.Errorf("deep = %v", rm["deep"].String())
	}
}

// TestStructuredSecretKeys: keys that hold message content, contact data or session material are filtered in logs.
func TestStructuredSecretKeys(t *testing.T) {
	var buf syncBuffer
	log := NewLogger(&buf, slog.LevelInfo)
	keys := []string{"cookie", "Set-Cookie", "body", "request_body", "payload", "email", "user_email", "phone",
		"card", "card_number", "iban", "csrf", "X-CSRF-Token", "signature_secret"}
	attrs := make([]any, 0, len(keys))
	for _, k := range keys {
		attrs = append(attrs, slog.String(k, "plain value"))
	}
	attrs = append(attrs, slog.String("rcpt_domain", "gmail.com"), slog.String("message_id", "0b8f2c9e-6a1d-4f7e-9c3b-2d5e8a1f7b60"),
		slog.String("ses_message_id", "0100018c1a2b3c4d-5e6f7a8b-000000"), slog.String("ayse@example.com", "x"))
	log.Info("m", attrs...)
	l := parseLines(t, buf.String())[0]
	for _, k := range keys {
		if l[k] != filtered {
			t.Errorf("%s = %v", k, l[k])
		}
	}
	if l["rcpt_domain"] != "gmail.com" || l["message_id"] != "0b8f2c9e-6a1d-4f7e-9c3b-2d5e8a1f7b60" ||
		l["ses_message_id"] != "0100018c1a2b3c4d-5e6f7a8b-000000" || l["[email]"] != "x" {
		t.Errorf("line = %v", l)
	}
	if strings.Contains(buf.String(), "ayse@") {
		t.Errorf("e-mail key leaked: %s", buf.String())
	}
}

// TestScrubStringPreCap: a huge value is cut before the regexes run (bounded work), and a secret straddling the cut
// still does not leak.
func TestScrubStringPreCap(t *testing.T) {
	in := strings.Repeat("x ", maxValueRunes*10) + "password=hunter2"
	got := scrubString(in)
	if strings.Contains(got, "hunter2") || !strings.HasSuffix(got, truncatedMark) {
		t.Fatalf("got %d runes, tail %q", len([]rune(got)), got[len(got)-40:])
	}
	if n := len([]rune(got)); n > maxValueRunes+len([]rune(truncatedMark)) {
		t.Fatalf("not capped: %d", n)
	}
	// A secret right at the cap boundary is masked or cut, never half-written.
	in = strings.Repeat("a", maxValueRunes-10) + " token=" + strings.Repeat("s", 40)
	if got := scrubString(in); strings.Contains(got, "sssss") {
		t.Fatalf("token tail leaked: %q", got[len(got)-60:])
	}
}

type nilErr struct{ msg string }

func (e *nilErr) Error() string { return e.msg } // panics on a nil receiver

type bytesHolder struct {
	Name  string            `json:"name"`
	Data  []byte            `json:"data"`
	Extra map[string][]byte `json:"extra"`
	Arr   [4]byte
	Skip  string `json:"-"`
	inner string
}

// TestErrEdgeCases: Err(nil) writes no err field, a typed nil error does not drop the line, bytes inside structs and
// maps are never written.
func TestErrEdgeCases(t *testing.T) {
	var buf syncBuffer
	log := NewLogger(&buf, slog.LevelInfo)
	log.Info("no error", Err(nil))
	var typed *nilErr
	log.Error("typed nil", Err(typed))
	log.Info("bytes", slog.Any("v", bytesHolder{Name: "n", Data: []byte("secret bytes"),
		Extra: map[string][]byte{"k": []byte("more secret")}, Arr: [4]byte{1, 2, 3, 4}, Skip: "hidden", inner: "hidden"}))
	ls := parseLines(t, buf.String())
	if len(ls) != 3 {
		t.Fatalf("lines %d: %s", len(ls), buf.String())
	}
	if _, ok := ls[0]["err"]; ok {
		t.Errorf("Err(nil) wrote err: %v", ls[0])
	}
	e, _ := ls[1]["err"].(map[string]any)
	if e == nil || e["type"] != "*obs.nilErr" || e["message"] != "<nil>" || len(e["fingerprint"].(string)) != 16 {
		t.Errorf("typed nil err = %v", ls[1])
	}
	v := ls[2]["v"].(map[string]any)
	if v["name"] != "n" || v["data"] != "[binary 12 bytes]" || v["Arr"] != "[binary 4 bytes]" ||
		v["extra"].(map[string]any)["k"] != "[binary 11 bytes]" {
		t.Errorf("v = %v", v)
	}
	if strings.Contains(buf.String(), "secret") || strings.Contains(buf.String(), "hidden") {
		t.Errorf("leak: %s", buf.String())
	}
}
