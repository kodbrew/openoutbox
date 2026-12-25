package store_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/kodbrew/openoutbox/internal/store"
	"github.com/kodbrew/openoutbox/internal/testdb"
)

// age moves a message's creation time back by d.
func age(t *testing.T, f fixture, id string, d time.Duration) {
	t.Helper()
	if _, err := f.s.Pool().Exec(context.Background(), `UPDATE messages SET created_at = now() - $2::interval WHERE id = $1`,
		id, d.String()); err != nil {
		t.Fatal(err)
	}
}

type row struct {
	rcpts               []string
	replyTo, subject    string
	html, text, lastErr string
	headers             string
	purged, reduced     bool
	attachments, events int
	recipientDomain     string
}

func read(t *testing.T, f fixture, id string) (row, bool) {
	t.Helper()
	var r row
	err := f.s.Pool().QueryRow(context.Background(), `SELECT recipients, reply_to, subject, html, body_text, last_error,
		headers::text, content_purged, addresses_reduced, recipient_domain,
		(SELECT count(*) FROM message_attachments WHERE message_id = m.id), (SELECT count(*) FROM events WHERE message_id = m.id)
		FROM messages m WHERE id = $1`, id).Scan(&r.rcpts, &r.replyTo, &r.subject, &r.html, &r.text, &r.lastErr, &r.headers,
		&r.purged, &r.reduced, &r.recipientDomain, &r.attachments, &r.events)
	if err != nil {
		if strings.Contains(err.Error(), "no rows") {
			return r, false
		}
		t.Fatal(err)
	}
	return r, true
}

// sentFull sends one message with every personal field filled.
func sentFull(t *testing.T, f fixture, key string) string {
	t.Helper()
	ctx := context.Background()
	m := msg(f, key, 2, "Veli.Adi@example.com")
	m.ReplyTo = "anne@example.org"
	m.Subject = "Ayşe'nin karnesi"
	m.HTML = "<p>gizli</p>"
	m.Headers = map[string]string{"List-Unsubscribe": "<https://acme.example/u/abc>"}
	m.Attachments = []store.Attachment{{Filename: "karne.pdf", ContentType: "application/pdf", Content: []byte("%PDF")}}
	e, err := f.s.Enqueue(ctx, m)
	if err != nil {
		t.Fatal(err)
	}
	o, err := testdb.ClaimNext(ctx, f.s, 2, f.app.ID)
	if err != nil || o.ID != e.ID {
		t.Fatalf("claim %v %v", o.ID, err)
	}
	if err := f.s.MarkSent(ctx, o.ID, o.ClaimID, "ses-"+key); err != nil {
		t.Fatal(err)
	}
	return e.ID.String()
}

func TestRetentionWindows(t *testing.T) {
	f := setupApp(t) // the production role's privileges: no TEMPORARY (07.12: a temp table failed live)
	ctx := context.Background()
	fresh := sentFull(t, f, "fresh")
	week := sentFull(t, f, "week")
	month := sentFull(t, f, "month")
	old := sentFull(t, f, "old")
	age(t, f, week, 8*24*time.Hour)
	age(t, f, month, 31*24*time.Hour)
	age(t, f, old, 400*24*time.Hour)
	// A message SES rejected with an error that echoes the address.
	rj, err := f.s.Enqueue(ctx, msg(f, "rejected", 2, "ret@example.com"))
	if err != nil {
		t.Fatal(err)
	}
	o, err := testdb.ClaimNext(ctx, f.s, 2, f.app.ID)
	if err != nil || o.ID != rj.ID {
		t.Fatalf("claim %v %v", o.ID, err)
	}
	if err := f.s.Fail(ctx, rj.ID, o.ClaimID, store.StatusRejected, "MessageRejected: address ret@example.com is blocked"); err != nil {
		t.Fatal(err)
	}
	age(t, f, rj.ID.String(), 31*24*time.Hour)
	// A message still queued keeps everything, however old (a paused application may hold mail).
	q, err := f.s.Enqueue(ctx, msg(f, "queued", 2, "bekleyen@example.com"))
	if err != nil {
		t.Fatal(err)
	}
	age(t, f, q.ID.String(), 40*24*time.Hour)
	// An expired soft-bounce suppression and a stale streak.
	past := time.Now().Add(-time.Hour)
	if err := f.s.Suppress(ctx, "gecici@example.com", "acme.example", "transient", &past); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Suppress(ctx, "kalici@example.com", "acme.example", "bounce", nil); err != nil {
		t.Fatal(err)
	}
	// Two more permanent ones: no bounce or complaint for just over 3 years (goes) and just under (stays).
	for addr, days := range map[string]int{"eski@example.com": 1097, "yakin@example.com": 1095} {
		if err := f.s.Suppress(ctx, addr, "acme.example", "complaint", nil); err != nil {
			t.Fatal(err)
		}
		if _, err := f.s.Pool().Exec(ctx, `UPDATE suppressions SET last_at = now() - make_interval(days => $2)
			WHERE masked = $1`, store.Mask(addr), days); err != nil {
			t.Fatal(err)
		}
	}

	dry, err := f.s.Retention(ctx, time.Now(), true)
	if err != nil {
		t.Fatal(err)
	}
	// The dry run takes the same SQL path and rolls back, so it reports exactly what the live run then does.
	if dry.MessagesDeleted != 1 || dry.ContentPurged != 3 || dry.AddressesReduced != 2 || dry.SuppressionsExpire != 1 ||
		dry.SuppressionsAged != 1 {
		t.Fatalf("dry run = %+v", dry)
	}
	if r, _ := read(t, f, week); r.purged || r.html == "" {
		t.Fatal("dry run changed a row")
	}
	if _, ok := read(t, f, old); !ok {
		t.Fatal("dry run deleted a row")
	}

	got, err := f.s.Retention(ctx, time.Now(), false)
	if err != nil {
		t.Fatal(err)
	}
	if got != dry {
		t.Errorf("live run %+v differs from the dry run %+v", got, dry)
	}
	if got.MessagesDeleted != 1 || got.ContentPurged != 3 || got.AddressesReduced != 2 || got.SuppressionsExpire != 1 ||
		got.SuppressionsAged != 1 {
		t.Fatalf("live run = %+v", got)
	}

	if r, _ := read(t, f, fresh); r.purged || r.reduced || r.html == "" || r.attachments != 1 || r.rcpts[0] != "Veli.Adi@example.com" {
		t.Errorf("fresh message touched: %+v", r)
	}
	r, _ := read(t, f, week)
	if !r.purged || r.html != "" || r.text != "" || r.headers != "{}" || r.attachments != 0 {
		t.Errorf("7-day content not purged: %+v", r)
	}
	if r.reduced || r.subject == "" || r.rcpts[0] != "Veli.Adi@example.com" || r.replyTo != "anne@example.org" {
		t.Errorf("week-old addresses reduced too early: %+v", r)
	}
	r, _ = read(t, f, month)
	if !r.reduced || r.subject != "" || r.lastErr != "" || !strings.HasPrefix(r.rcpts[0], "h:") ||
		!strings.HasPrefix(r.replyTo, "h:") || r.recipientDomain != "example.com" || r.events == 0 {
		t.Errorf("30-day addresses not reduced: %+v", r)
	}
	for _, v := range append(r.rcpts, r.replyTo) {
		if strings.Contains(v, "@") {
			t.Errorf("address left after 30 days: %q", v)
		}
	}
	var detail string
	if err := f.s.Pool().QueryRow(ctx, `SELECT string_agg(detail, '|') FROM events WHERE message_id = $1`, rj.ID).Scan(&detail); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(detail, "@") {
		t.Errorf("rejected event detail kept after 30 days: %q", detail)
	}
	if _, ok := read(t, f, old); ok {
		t.Error("13-month message not deleted")
	}
	if r, _ := read(t, f, q.ID.String()); r.purged || r.reduced {
		t.Errorf("queued message touched: %+v", r)
	}
	// Permanent suppressions stay; the expired soft one went.
	if e, err := f.s.Enqueue(ctx, msg(f, "after-kalici", 2, "kalici@example.com")); err != nil || e.Status != store.StatusSuppressed {
		t.Errorf("permanent suppression lost: %+v %v", e, err)
	}
	if e, err := f.s.Enqueue(ctx, msg(f, "after-gecici", 2, "gecici@example.com")); err != nil || e.Status != store.StatusQueued {
		t.Errorf("expired soft suppression still applies: %+v %v", e, err)
	}
	// After 3 years without feedback the suppression goes; just under 3 years it stays.
	if e, err := f.s.Enqueue(ctx, msg(f, "after-eski", 2, "eski@example.com")); err != nil || e.Status != store.StatusQueued {
		t.Errorf("3-year-old suppression still applies: %+v %v", e, err)
	}
	if e, err := f.s.Enqueue(ctx, msg(f, "after-yakin", 2, "yakin@example.com")); err != nil || e.Status != store.StatusSuppressed {
		t.Errorf("suppression under 3 years lost: %+v %v", e, err)
	}

	again, err := f.s.Retention(ctx, time.Now(), false)
	if err != nil || again != (store.RetentionCounts{}) {
		t.Fatalf("second run = %+v, %v (want nothing left)", again, err)
	}
}

// The integration role must match production: a temp table (the 07.12 live failure) is refused.
func TestAppRoleHasNoTemp(t *testing.T) {
	_, app := testdb.NewApp(t)
	_, err := app.Exec(context.Background(), "CREATE TEMP TABLE t_probe (id int)")
	if err == nil || !strings.Contains(err.Error(), "temporary") {
		t.Fatalf("CREATE TEMP TABLE as the app role: %v", err)
	}
}

// Suppressions written before migration 00010 have no last_at. The retention job dates each from the address's latest
// bounce / complaint (plain or already hashed recipients), else created_at, and only then ages them out.
func TestRetentionDatesOldSuppressions(t *testing.T) {
	f := setupApp(t)
	ctx := context.Background()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := f.s.Pool().Exec(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	// recent@: suppressed 4 years ago, bounced again 1 year ago on a message whose recipients are already hashed.
	// fresh@: suppressed 4 years ago, complained 10 days ago on a message with plain recipients.
	// lone@: suppressed 4 years ago, no event left (the message went after 13 months): created_at, so it ages out.
	// other@: an event for the address, but from another sender domain: does not count.
	ids := map[string]string{}
	for _, a := range []string{"recent@example.com", "fresh@example.com", "other@example.com"} {
		ids[a] = sent(t, f, "k-"+a, a)
	}
	for _, a := range []string{"recent@example.com", "fresh@example.com", "lone@example.com", "other@example.com"} {
		if err := f.s.Suppress(ctx, a, "acme.example", "bounce", nil); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE suppressions SET last_at = NULL, created_at = now() - interval '4 years'`)
	exec(`UPDATE messages SET from_addr = 'no-reply@globex.example' WHERE id = $1`, ids["other@example.com"])
	exec(`UPDATE messages SET created_at = now() - interval '1 year', addresses_reduced = true,
		recipients = ARRAY['h:' || (SELECT encode(address_hash, 'hex') FROM suppressions WHERE masked = $2)]
		WHERE id = $1`, ids["recent@example.com"], store.Mask("recent@example.com"))
	for a, ago := range map[string]string{"recent@example.com": "1 year", "fresh@example.com": "10 days",
		"other@example.com": "1 day"} {
		exec(`INSERT INTO events (message_id, app_id, type, detail, occurred_at)
			SELECT id, app_id, $2, '', now() - $3::interval FROM messages WHERE id = $1`,
			ids[a], map[bool]string{true: "complained", false: "bounced"}[a == "fresh@example.com"], ago)
	}

	dry, err := f.s.Retention(ctx, time.Now(), true)
	if err != nil {
		t.Fatal(err)
	}
	got, err := f.s.Retention(ctx, time.Now(), false)
	if err != nil {
		t.Fatal(err)
	}
	if got != dry || got.SuppressionsDated != 4 || got.SuppressionsAged != 2 {
		t.Fatalf("dry %+v, live %+v (want 4 dated, lone@ and other@ aged)", dry, got)
	}
	left := map[string]time.Duration{}
	rows, err := f.s.Pool().Query(ctx, `SELECT masked, now() - last_at FROM suppressions`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var m string
		var d time.Duration
		if err := rows.Scan(&m, &d); err != nil {
			t.Fatal(err)
		}
		left[m] = d
	}
	if rows.Err() != nil {
		t.Fatal(rows.Err())
	}
	day := 24 * time.Hour
	if d, ok := left[store.Mask("recent@example.com")]; !ok || d < 364*day || d > 366*day {
		t.Errorf("recent@ last_at age %v (%v), want ~1 year", d, ok)
	}
	if d, ok := left[store.Mask("fresh@example.com")]; !ok || d < 9*day || d > 11*day {
		t.Errorf("fresh@ last_at age %v (%v), want ~10 days", d, ok)
	}
	if len(left) != 2 {
		t.Errorf("suppressions left: %v", left)
	}
	if again, err := f.s.Retention(ctx, time.Now(), false); err != nil || again.SuppressionsDated != 0 {
		t.Fatalf("second run = %+v, %v", again, err)
	}
}
