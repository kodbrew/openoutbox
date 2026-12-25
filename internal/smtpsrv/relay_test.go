package smtpsrv_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kodbrew/openoutbox/internal/api"
	"github.com/kodbrew/openoutbox/internal/ses"
	"github.com/kodbrew/openoutbox/internal/smtpsrv"
	"github.com/kodbrew/openoutbox/internal/store"
	"github.com/kodbrew/openoutbox/internal/token"
)

// fakeSES records what the relay hands to SES; next, when set, is returned once instead of a message id.
type fakeSES struct {
	mu     sync.Mutex
	sent   []ses.Raw
	next   error
	during func() // called once, inside the next call
}

func (f *fakeSES) Send(_ context.Context, m ses.Raw) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.during != nil {
		f.during()
		f.during = nil
	}
	if err := f.next; err != nil {
		f.next = nil
		return "", err
	}
	f.sent = append(f.sent, m)
	return fmt.Sprintf("ses-%d", len(f.sent)), nil
}

func (f *fakeSES) calls() []ses.Raw {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]ses.Raw(nil), f.sent...)
}

func (f *fakeSES) failNext(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.next = err
}

// relayToken registers the mail server's application (every example.org address) and returns a relay token.
func relayToken(t *testing.T, e *env) (id, secret string) {
	t.Helper()
	ctx := context.Background()
	app, err := e.st.CreateApp(ctx, store.App{Slug: "mailhost", Name: "Mail host", MaxPriority: 1, DefaultPriority: 1,
		HourlyLimit: 100, DailyLimit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.AddSenderRule(ctx, app.ID, "*@example.org"); err != nil {
		t.Fatal(err)
	}
	id, secret, err = e.st.CreateToken(ctx, app.ID, token.Live, []string{"relay"}, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	return id, secret
}

// humanMsg is a message a mail client would write: threading headers, an inline part; Bcc is not in the header.
func humanMsg(from, msgID string) string {
	return "From: Ada <" + from + ">\r\nTo: Ali <ali@example.com>\r\nSubject: Re: teklif\r\n" +
		"Message-ID: <" + msgID + ">\r\nIn-Reply-To: <onceki@example.com>\r\nReferences: <onceki@example.com>\r\n" +
		"MIME-Version: 1.0\r\nContent-Type: multipart/related; boundary=b1\r\n\r\n" +
		"--b1\r\nContent-Type: text/html; charset=utf-8\r\n\r\n<p>Merhaba <img src=\"cid:logo\"></p>\r\n" +
		"--b1\r\nContent-Type: image/png\r\nContent-ID: <logo>\r\nContent-Transfer-Encoding: base64\r\n\r\niVBORw0KGgo=\r\n--b1--\r\n"
}

func relayDeliver(t *testing.T, e *env, id, secret, from string, rcpts []string, data string) error {
	t.Helper()
	c, err := e.dial(t, id, secret)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.Mail(from); err != nil {
		return err
	}
	for _, r := range rcpts {
		if err := c.Rcpt(r); err != nil {
			return err
		}
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write([]byte(data)); err != nil {
		return err
	}
	return w.Close()
}

func TestRelaySendsTheMessageUnchanged(t *testing.T) {
	e := newEnv(t)
	id, secret := relayToken(t, e)
	data := humanMsg("ada@example.org", "m1@mail.example.org")
	// gizli@ is a Bcc recipient: only in the envelope.
	if err := relayDeliver(t, e, id, secret, "ada@example.org", []string{"ali@example.com", "gizli@example.com"}, data); err != nil {
		t.Fatalf("relay: %v", err)
	}
	calls := e.ses.calls()
	if len(calls) != 1 {
		t.Fatalf("ses calls = %d", len(calls))
	}
	got := calls[0]
	if string(got.Data) != data {
		t.Errorf("message changed on the way:\n%q\n%q", got.Data, data)
	}
	if got.From != "ada@example.org" || strings.Join(got.To, ",") != "ali@example.com,gizli@example.com" || got.Tags[ses.TagApp] != "mailhost" {
		t.Errorf("ses call = from %q to %v tags %v", got.From, got.To, got.Tags)
	}
	// Nothing is queued: the relay sent it during the transaction. Both recipients count against the daily quota.
	ctx := context.Background()
	if heads, err := e.st.Heads(ctx, store.AnySize, store.AnySize); err != nil || len(heads) != 0 {
		t.Errorf("heads = %v, %v", heads, err)
	}
	if u, err := e.st.SentUsage(ctx, time.Now()); err != nil || u.Relay != 2 {
		t.Errorf("sent in window = %+v, %v", u, err)
	}

	// An SMTP retry of the same transaction (the 250 was lost) is not sent twice.
	if err := relayDeliver(t, e, id, secret, "ada@example.org", []string{"gizli@example.com", "ali@example.com"}, data); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if n := len(e.ses.calls()); n != 1 {
		t.Errorf("retry sent again: %d calls", n)
	}
	// The same message to other recipients (the client split a long list after 452) is another send.
	if err := relayDeliver(t, e, id, secret, "ada@example.org", []string{"veli@example.com"}, data); err != nil {
		t.Fatalf("second part: %v", err)
	}
	if n := len(e.ses.calls()); n != 2 {
		t.Errorf("second part: %d calls", n)
	}
	if !strings.Contains(e.logs.String(), `"event":"message.sent"`) || strings.Contains(e.logs.String(), "ada@") {
		t.Errorf("logs: want message.sent and no address:\n%s", e.logs.String())
	}
}

func TestRelayNullSenderUsesTheFromHeader(t *testing.T) {
	e := newEnv(t)
	id, secret := relayToken(t, e)
	if err := relayDeliver(t, e, id, secret, "", []string{"ali@example.com"}, humanMsg("ada@example.org", "dsn1@mail.example.org")); err != nil {
		t.Fatalf("relay: %v", err)
	}
	if c := e.ses.calls(); len(c) != 1 || c[0].From != "ada@example.org" {
		t.Fatalf("ses calls = %+v", c)
	}
	// A null reverse-path with a From header outside the rules is refused.
	if err := relayDeliver(t, e, id, secret, "", []string{"ali@example.com"}, humanMsg("biri@globex.example", "dsn2@x")); code(err) != "550" {
		t.Errorf("foreign From with null sender = %v", err)
	}
}

func TestRelayRefusals(t *testing.T) {
	e := newEnv(t)
	id, secret := relayToken(t, e)
	ctx := context.Background()
	if err := e.st.Suppress(ctx, "kalici@example.com", "example.org", "bounce", nil); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Hour)
	if err := e.st.Suppress(ctx, "gecici@example.com", "example.org", "transient", &later); err != nil {
		t.Fatal(err)
	}
	msg := humanMsg("ada@example.org", "r1@mail.example.org")
	for name, tc := range map[string]struct {
		from  string
		rcpts []string
		data  string
		want  string
	}{
		"other domain":        {"biri@globex.example", []string{"ali@example.com"}, humanMsg("biri@globex.example", "x1@x"), "550"},
		"reserved address":    {"noreply@example.org", []string{"ali@example.com"}, humanMsg("noreply@example.org", "x2@x"), "550"},
		"From header foreign": {"ada@example.org", []string{"ali@example.com"}, humanMsg("biri@globex.example", "x3@x"), "550"},
		"two From addresses":  {"ada@example.org", []string{"ali@example.com"}, "From: a@example.org, b@example.org\r\n\r\nx\r\n", "554"},
		"no header":           {"ada@example.org", []string{"ali@example.com"}, "not a message", "554"},
		"hard bounced":        {"ada@example.org", []string{"kalici@example.com"}, msg, "550"},
		"transient is sent":   {"ada@example.org", []string{"gecici@example.com"}, msg, "ok"},
	} {
		if err := relayDeliver(t, e, id, secret, tc.from, tc.rcpts, tc.data); code(err) != tc.want {
			t.Errorf("%s: %v, want %s", name, err, tc.want)
		}
	}
	// The SSO (send) token is not a relay token: a Bcc is still refused on its path.
	if err := relayDeliver(t, e, e.id, e.secret, "noreply@example.org", []string{"kisi@example.com", "gizli@example.com"},
		rawMsg("noreply@example.org", "a@b")); code(err) != "550" {
		t.Errorf("send token with Bcc = %v", err)
	}
}

func TestRelayAnswersWithSESOutcome(t *testing.T) {
	e := newEnv(t)
	id, secret := relayToken(t, e)
	ctx := context.Background()
	msg := humanMsg("ada@example.org", "o1@mail.example.org")

	e.ses.failNext(&ses.Error{Kind: ses.KindThrottled, Code: "TooManyRequestsException", Err: errors.New("rate")})
	if err := relayDeliver(t, e, id, secret, "ada@example.org", []string{"ali@example.com"}, msg); code(err) != "451" {
		t.Fatalf("throttled = %v, want 451", err)
	}
	if u, _ := e.st.SentUsage(ctx, time.Now()); u.Total() != 0 {
		t.Errorf("a deferred message counts: %+v", u)
	}
	// The mail server retries the same transaction: the deferred attempt left nothing behind, so it is sent now.
	if err := relayDeliver(t, e, id, secret, "ada@example.org", []string{"ali@example.com"}, msg); err != nil {
		t.Fatalf("retry after 451: %v", err)
	}

	e.ses.failNext(&ses.Error{Kind: ses.KindRejected, Code: "MessageRejected", Err: errors.New("virus")})
	bad := humanMsg("ada@example.org", "o2@mail.example.org")
	if err := relayDeliver(t, e, id, secret, "ada@example.org", []string{"ali@example.com"}, bad); code(err) != "554" {
		t.Fatalf("rejected = %v, want 554", err)
	}
	// A retry of a rejected message is refused again without calling SES.
	if err := relayDeliver(t, e, id, secret, "ada@example.org", []string{"ali@example.com"}, bad); code(err) != "554" {
		t.Errorf("retry of rejected = %v", err)
	}
	if n := len(e.ses.calls()); n != 1 {
		t.Errorf("ses calls = %d, want 1", n)
	}
}

func TestRelayRecipientLimit(t *testing.T) {
	e := newEnv(t)
	id, secret := relayToken(t, e)
	rcpts := make([]string, smtpsrv.RelayMaxRcpts+1)
	for i := range rcpts {
		rcpts[i] = fmt.Sprintf("k%d@example.com", i)
	}
	if err := relayDeliver(t, e, id, secret, "ada@example.org", rcpts, humanMsg("ada@example.org", "l1@x")); code(err) != "452" {
		t.Errorf("recipient past RelayMaxRcpts = %v, want 452", err)
	}
}

func TestRelayOriginatorHeaders(t *testing.T) {
	e := newEnv(t)
	id, secret := relayToken(t, e)
	body := "\r\nMerhaba\r\n"
	for name, tc := range map[string]struct {
		hdr  string
		want string
	}{
		"two From fields":     {"From: ada@example.org\r\nFrom: ceo@globex.example\r\n", "554"},
		"two Sender fields":   {"From: ada@example.org\r\nSender: a@example.org\r\nSender: b@example.org\r\n", "554"},
		"foreign Sender":      {"From: ada@example.org\r\nSender: ceo@globex.example\r\n", "550"},
		"foreign Resent-From": {"From: ada@example.org\r\nResent-From: ceo@globex.example\r\n", "550"},
		"own Sender":          {"From: ada@example.org\r\nSender: asistan@example.org\r\nMessage-ID: <h1@x>\r\n", "ok"},
	} {
		if err := relayDeliver(t, e, id, secret, "ada@example.org", []string{"ali@example.com"}, tc.hdr+body); code(err) != tc.want {
			t.Errorf("%s: %v, want %s", name, err, tc.want)
		}
	}
}

func TestRelayTakesItsRateShare(t *testing.T) {
	e := newEnv(t)
	// Two recipients per second, shared by every replica through the database.
	withControl(e, 5000)
	e.api.Control.Settings.RelayRate = 2
	id, secret := relayToken(t, e)
	rcpts := []string{"a@example.com", "b@example.com", "c@example.com", "d@example.com", "e@example.com"}
	// The bucket fills within a second of the migration; wait for the first send to pass.
	deadline := time.Now().Add(5 * time.Second)
	for {
		err := relayDeliver(t, e, id, secret, "ada@example.org", rcpts, humanMsg("ada@example.org", "rate1@x"))
		if err == nil {
			break
		}
		if code(err) != "451" || time.Now().After(deadline) {
			t.Fatalf("first send: %v", err)
		}
		time.Sleep(200 * time.Millisecond)
	}
	// Five recipients left a debt of three: the next message is deferred at once, without waiting and without SES.
	start := time.Now()
	if err := relayDeliver(t, e, id, secret, "ada@example.org", []string{"f@example.com"}, humanMsg("ada@example.org", "rate2@x")); code(err) != "451" {
		t.Fatalf("second send = %v, want 451", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Errorf("the rate check blocked for %s", time.Since(start))
	}
	if n := len(e.ses.calls()); n != 1 {
		t.Errorf("ses calls = %d", n)
	}
	if !strings.Contains(e.logs.String(), `"event":"relay.rate_limited"`) {
		t.Error("no relay.rate_limited line")
	}
}

func TestRelayStopsOnItsReputationGate(t *testing.T) {
	e := newEnv(t)
	id, secret := relayToken(t, e)
	if _, err := e.db.Exec(context.Background(), `UPDATE apps SET reputation_paused = true WHERE slug = 'mailhost'`); err != nil {
		t.Fatal(err)
	}
	if err := relayDeliver(t, e, id, secret, "ada@example.org", []string{"ali@example.com"}, humanMsg("ada@example.org", "rep@x")); code(err) != "451" {
		t.Fatalf("paused relay = %v, want 451", err)
	}
	if n := len(e.ses.calls()); n != 0 {
		t.Errorf("ses calls = %d", n)
	}
}

func TestRelaySendTimeoutFitsTheClientsDataWait(t *testing.T) {
	// A relaying MTA (Stalwart, for one) waits 10 minutes for the DATA reply (RFC 5321's value); the service must answer
	// well before, or the MTA retries a message SES may already have sent.
	const mtaDataTimeout = 10 * time.Minute
	if smtpsrv.RelaySendTimeout > mtaDataTimeout/2 {
		t.Fatalf("RelaySendTimeout %s is too close to the client's %s", smtpsrv.RelaySendTimeout, mtaDataTimeout)
	}
	e := newEnv(t)
	id, secret := relayToken(t, e)
	var left time.Duration
	relay := e.b.Relay
	e.b.Relay = func(ctx context.Context, p store.Principal, m api.RelayMessage) (api.RelayResult, error) {
		if d, ok := ctx.Deadline(); ok {
			left = time.Until(d)
		}
		return relay(ctx, p, m)
	}
	if err := relayDeliver(t, e, id, secret, "ada@example.org", []string{"ali@example.com"}, humanMsg("ada@example.org", "to@x")); err != nil {
		t.Fatal(err)
	}
	if left <= 0 || left > smtpsrv.RelaySendTimeout {
		t.Errorf("relay deadline in %s, want within %s", left, smtpsrv.RelaySendTimeout)
	}
}
