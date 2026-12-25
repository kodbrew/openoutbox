package feedback_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/aws-sdk-go-v2/service/sqs/types"

	"github.com/kodbrew/openoutbox/internal/dsn"
	"github.com/kodbrew/openoutbox/internal/feedback"
	"github.com/kodbrew/openoutbox/internal/ses"
	"github.com/kodbrew/openoutbox/internal/sesevents"
	"github.com/kodbrew/openoutbox/internal/store"
	"github.com/kodbrew/openoutbox/internal/testdb"
	"github.com/kodbrew/openoutbox/internal/token"
)

type fakeSQS struct {
	mu      sync.Mutex
	queue   []types.Message
	deleted []string
	recvErr error
}

func (f *fakeSQS) ReceiveMessage(_ context.Context, in *sqs.ReceiveMessageInput, _ ...func(*sqs.Options)) (*sqs.ReceiveMessageOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.recvErr != nil {
		return nil, f.recvErr
	}
	n := min(int(in.MaxNumberOfMessages), len(f.queue))
	out := f.queue[:n]
	f.queue = f.queue[n:]
	return &sqs.ReceiveMessageOutput{Messages: out}, nil
}

func (f *fakeSQS) DeleteMessage(_ context.Context, in *sqs.DeleteMessageInput, _ ...func(*sqs.Options)) (*sqs.DeleteMessageOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleted = append(f.deleted, aws.ToString(in.ReceiptHandle))
	return &sqs.DeleteMessageOutput{}, nil
}

func snsBody(t *testing.T, id, inner string) *string {
	b, _ := json.Marshal(map[string]string{"Type": "Notification", "MessageId": id, "Message": inner})
	return aws.String(string(b))
}

func TestPollAppliesAndDeletes(t *testing.T) {
	ctx := context.Background()
	st := store.New(testdb.New(t), []byte("test-pepper-test-pepper-test-pep"))
	app, _ := st.CreateApp(ctx, store.App{Slug: "acme", Name: "Acme"})
	tok, _, _ := st.CreateToken(ctx, app.ID, token.Live, nil, "", nil)
	e, err := st.Enqueue(ctx, store.NewMessage{AppID: app.ID, ForAppID: app.ID, TokenID: tok, Mode: "live", IdempotencyKey: "k",
		RequestHash: []byte("h"), Priority: 2, FromAddr: "no-reply@acme.example", Recipients: []string{"kotu@example.com"}, Subject: "s", Text: "t"})
	if err != nil {
		t.Fatal(err)
	}
	o, _ := testdb.ClaimNext(ctx, st, 2, app.ID)
	_ = st.MarkSent(ctx, o.ID, o.ClaimID, "ses-1")

	bounce := `{"eventType":"Bounce","bounce":{"bounceType":"Permanent","bounceSubType":"General","bouncedRecipients":[{"emailAddress":"kotu@example.com"}]},
"mail":{"messageId":"ses-1","tags":{"kbmail_message":["` + e.ID.String() + `"]}}}`
	q := &fakeSQS{queue: []types.Message{
		{Body: snsBody(t, "n1", bounce), ReceiptHandle: aws.String("r1")},
		{Body: snsBody(t, "n1", bounce), ReceiptHandle: aws.String("r2")}, // redelivered duplicate
		{Body: aws.String(`{"Type":"SubscriptionConfirmation"}`), ReceiptHandle: aws.String("r3")},
	}}
	c := &feedback.Consumer{SQS: q, QueueURL: "https://sqs.example/mail-events", Store: st, WaitSeconds: -1,
		Log: slog.New(slog.NewJSONHandler(io.Discard, nil))}
	n, err := c.Poll(ctx)
	if err != nil || n != 1 {
		t.Fatalf("applied %d, %v", n, err)
	}
	if len(q.deleted) != 3 {
		t.Fatalf("deleted %v: applied, duplicate and junk must all leave the queue", q.deleted)
	}
	v, _ := st.GetMessage(ctx, app.ID, e.ID)
	if v.Status != store.StatusBounced {
		t.Fatalf("status = %s", v.Status)
	}
}

func TestReceiveErrorKeepsGoing(t *testing.T) {
	q := &fakeSQS{recvErr: errors.New("proxy down")}
	st := store.New(testdb.New(t), []byte("test-pepper-test-pepper-test-pep"))
	c := &feedback.Consumer{SQS: q, QueueURL: "u", Store: st, WaitSeconds: -1, Log: slog.New(slog.NewJSONHandler(io.Discard, nil))}
	if _, err := c.Poll(context.Background()); err == nil {
		t.Fatal("receive error swallowed")
	}
	if err := c.CheckReputation(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestEventName(t *testing.T) {
	re := regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z0-9_]+)+$`) // the event name format
	for in, want := range map[string]string{
		sesevents.Bounce: "feedback.bounce", sesevents.Complaint: "feedback.complaint", sesevents.Delivery: "feedback.delivery",
		sesevents.Reject: "feedback.reject", sesevents.DeliveryDelay: "feedback.delivery_delay", sesevents.Send: "feedback.send",
	} {
		got := feedback.EventName(in)
		if got != want || !re.MatchString(got) {
			t.Errorf("EventName(%q) = %q, want %q (valid event name)", in, got, want)
		}
	}
}

// A delivery is logged at info (event feedback.delivery with the app), so it reaches the logs; other non-problem events stay debug.
func TestDeliveryLoggedAtInfo(t *testing.T) {
	ctx := context.Background()
	st := store.New(testdb.New(t), []byte("test-pepper-test-pepper-test-pep"))
	app, _ := st.CreateApp(ctx, store.App{Slug: "acme", Name: "Acme"})
	tok, _, _ := st.CreateToken(ctx, app.ID, token.Live, nil, "", nil)
	e, err := st.Enqueue(ctx, store.NewMessage{AppID: app.ID, ForAppID: app.ID, TokenID: tok, Mode: "live", IdempotencyKey: "k",
		RequestHash: []byte("h"), Priority: 2, FromAddr: "no-reply@acme.example", Recipients: []string{"iyi@example.com"}, Subject: "s", Text: "t"})
	if err != nil {
		t.Fatal(err)
	}
	o, _ := testdb.ClaimNext(ctx, st, 2, app.ID)
	_ = st.MarkSent(ctx, o.ID, o.ClaimID, "ses-2")
	tags := `"mail":{"messageId":"ses-2","tags":{"kbmail_message":["` + e.ID.String() + `"]}}`
	q := &fakeSQS{queue: []types.Message{
		{Body: snsBody(t, "d1", `{"eventType":"Delivery","delivery":{"recipients":["iyi@example.com"]},`+tags+`}`), ReceiptHandle: aws.String("r1")},
		{Body: snsBody(t, "d2", `{"eventType":"DeliveryDelay",`+tags+`}`), ReceiptHandle: aws.String("r2")},
	}}
	var buf bytes.Buffer
	c := &feedback.Consumer{SQS: q, QueueURL: "u", Store: st, WaitSeconds: -1,
		Log: slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo}))}
	if _, err := c.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if !regexp.MustCompile(`"level":"INFO".*"event":"feedback.delivery","app":"acme"`).MatchString(out) {
		t.Fatalf("no info feedback.delivery line: %s", out)
	}
	if regexp.MustCompile(`feedback.delivery_delay`).MatchString(out) {
		t.Fatalf("delivery delay should stay debug: %s", out)
	}
}

type dsnSender struct {
	mu   sync.Mutex
	sent []ses.Raw
}

func (d *dsnSender) Send(_ context.Context, m ses.Raw) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.sent = append(d.sent, m)
	return "ses-dsn", nil
}

type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}
func (l *lockedBuf) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

// A bounce of relay mail from a DSN domain sends one report to the human sender; app mail, another sender domain and a
// redelivered event send none.
func TestRelayBounceSendsOneDSN(t *testing.T) {
	ctx := context.Background()
	st := store.New(testdb.New(t), []byte("test-pepper-test-pepper-test-pep"))
	app, _ := st.CreateApp(ctx, store.App{Slug: "mailhost", Name: "Mail host", MaxPriority: 1})
	tok, _, _ := st.CreateToken(ctx, app.ID, token.Live, []string{"relay"}, "", nil)
	send := func(key, from string, relay bool) string {
		t.Helper()
		e, err := st.Enqueue(ctx, store.NewMessage{AppID: app.ID, ForAppID: app.ID, TokenID: tok, Mode: "live", IdempotencyKey: key,
			RequestHash: []byte(key), Priority: 1, FromAddr: from, Recipients: []string{"yok@example.com"}, Relay: relay,
			Subject: "s", Text: "t"})
		if err != nil {
			t.Fatal(err)
		}
		claim := e.ID // a relay row's claim is its own id
		if !relay {
			o, err := testdb.ClaimNext(ctx, st, 1, app.ID)
			if err != nil || o.ID != e.ID {
				t.Fatalf("claim %v %v", o.ID, err)
			}
			claim = o.ClaimID
		}
		if err := st.MarkSent(ctx, e.ID, claim, "ses-"+key); err != nil {
			t.Fatal(err)
		}
		return e.ID.String()
	}
	relayQ := send("r1", "ayse@globex.example", true)
	relayK := send("r2", "ali@initech.example", true)
	appQ := send("a1", "no-reply@globex.example", false)
	ev := func(id, key string) string {
		return `{"eventType":"Bounce","bounce":{"bounceType":"Permanent","bounceSubType":"General",
"bouncedRecipients":[{"emailAddress":"yok@example.com","status":"5.1.1","diagnosticCode":"smtp; 550 5.1.1 user unknown"}]},
"mail":{"messageId":"ses-` + key + `","tags":{"kbmail_message":["` + id + `"]}}}`
	}
	q := &fakeSQS{queue: []types.Message{
		{Body: snsBody(t, "b1", ev(relayQ, "r1")), ReceiptHandle: aws.String("h1")},
		{Body: snsBody(t, "b1", ev(relayQ, "r1")), ReceiptHandle: aws.String("h2")}, // redelivered
		{Body: snsBody(t, "b2", ev(relayK, "r2")), ReceiptHandle: aws.String("h3")},
		{Body: snsBody(t, "b3", ev(appQ, "a1")), ReceiptHandle: aws.String("h4")},
	}}
	ds := &dsnSender{}
	var log lockedBuf
	lg := slog.New(slog.NewJSONHandler(&log, nil))
	c := &feedback.Consumer{SQS: q, QueueURL: "u", Store: st, WaitSeconds: -1, Log: lg,
		DSN: &dsn.Notifier{Sender: ds, Domains: map[string]bool{"globex.example": true}, Log: lg}}
	if n, err := c.Poll(ctx); err != nil || n != 3 {
		t.Fatalf("applied %d, %v", n, err)
	}
	for range 100 { // reports go out in the background
		if strings.Contains(log.String(), `"event":"relay.dsn_sent"`) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(ds.sent) != 1 || ds.sent[0].To[0] != "ayse@globex.example" || ds.sent[0].From != "mailer-daemon@globex.example" ||
		!bytes.Contains(ds.sent[0].Data, []byte("Final-Recipient: rfc822; yok@example.com")) {
		t.Fatalf("reports %+v", ds.sent)
	}
	if !strings.Contains(log.String(), `"event":"relay.dsn_sent"`) {
		t.Fatalf("log: %s", log.String())
	}
}
