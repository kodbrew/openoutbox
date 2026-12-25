package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/kodbrew/openoutbox/internal/sesevents"
	"github.com/kodbrew/openoutbox/internal/store"
	"github.com/kodbrew/openoutbox/internal/testdb"
)

// sent queues and sends one message to rcpt and returns its id.
func sent(t *testing.T, f fixture, key, rcpt string) string {
	t.Helper()
	ctx := context.Background()
	e, err := f.s.Enqueue(ctx, msg(f, key, 2, rcpt))
	if err != nil {
		t.Fatal(err)
	}
	o, err := testdb.ClaimNext(ctx, f.s, 2, f.app.ID)
	if err != nil || o.ID != e.ID {
		t.Fatalf("claim %v %v", o.ID, err)
	}
	if err := f.s.MarkSent(ctx, o.ID, "ses-"+key); err != nil {
		t.Fatal(err)
	}
	return e.ID.String()
}

func TestHardBounceSuppressesAndIsIdempotent(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	id := sent(t, f, "b1", "kotu@example.com")
	ev := sesevents.Event{ID: "sns-1", Type: sesevents.Bounce, BounceType: "Permanent", BounceSub: "General",
		SESMessageID: "ses-b1", TaggedID: id, Recipients: []string{"kotu@example.com"}}
	res, err := f.s.ApplySESEvent(ctx, ev)
	if err != nil || res.Status != store.StatusBounced || res.Suppressed != 1 || res.App != "acme" {
		t.Fatalf("apply = %+v, %v", res, err)
	}
	again, err := f.s.ApplySESEvent(ctx, ev)
	if err != nil || !again.Duplicate {
		t.Fatalf("duplicate = %+v, %v", again, err)
	}
	// The next message to that address (same sender domain) is suppressed at enqueue.
	e, err := f.s.Enqueue(ctx, msg(f, "b2", 2, "kotu@example.com"))
	if err != nil || e.Status != store.StatusSuppressed {
		t.Fatalf("after bounce: %+v %v", e, err)
	}
	evs, _ := f.s.ListEvents(ctx, f.app.ID, 0, 100)
	last := evs[len(evs)-2] // the bounce, before b2's suppressed event
	if last.Type != "bounced" || last.Detail != "bounce_type=Permanent bounce_subtype=General rcpt_domain=example.com" {
		t.Fatalf("event = %+v", last)
	}
}

func TestMatchBySESIDAndPrecedence(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	sent(t, f, "p1", "a@example.com")
	// No message tag: matched by the SES id. Complaint after delivery wins; a later delivery does not undo it.
	for i, ev := range []sesevents.Event{
		{ID: "d1", Type: sesevents.Delivery, SESMessageID: "ses-p1", Recipients: []string{"a@example.com"}},
		{ID: "c1", Type: sesevents.Complaint, SESMessageID: "ses-p1", Recipients: []string{"a@example.com"}},
		{ID: "d2", Type: sesevents.Delivery, SESMessageID: "ses-p1", Recipients: []string{"a@example.com"}},
	} {
		res, err := f.s.ApplySESEvent(ctx, ev)
		want := []string{store.StatusDelivered, store.StatusComplained, store.StatusComplained}[i]
		if err != nil || res.Status != want {
			t.Fatalf("event %d: %+v %v, want %s", i, res, err, want)
		}
	}
	if e, _ := f.s.Enqueue(ctx, msg(f, "p2", 2, "a@example.com")); e.Status != store.StatusSuppressed {
		t.Fatalf("complainer not suppressed: %s", e.Status)
	}
}

func TestTransientBounceStreak(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	soft := func(id, sesID string) store.EventResult {
		res, err := f.s.ApplySESEvent(ctx, sesevents.Event{ID: id, Type: sesevents.Bounce, BounceType: "Transient", BounceSub: "MailboxFull",
			SESMessageID: sesID, Recipients: []string{"dolu@example.com"}})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	sent(t, f, "t1", "dolu@example.com")
	sent(t, f, "t2", "dolu@example.com")
	if r := soft("s1", "ses-t1"); r.Suppressed != 0 || r.Status != store.StatusSent {
		t.Fatalf("first soft bounce: %+v", r)
	}
	// A delivery in between resets the streak.
	if _, err := f.s.ApplySESEvent(ctx, sesevents.Event{ID: "ok", Type: sesevents.Delivery, SESMessageID: "ses-t2", Recipients: []string{"dolu@example.com"}}); err != nil {
		t.Fatal(err)
	}
	soft("s2", "ses-t1")
	soft("s3", "ses-t1")
	if r := soft("s4", "ses-t1"); r.Suppressed != 1 {
		t.Fatalf("third consecutive soft bounce did not suppress: %+v", r)
	}
	if e, _ := f.s.Enqueue(ctx, msg(f, "t3", 2, "dolu@example.com")); e.Status != store.StatusSuppressed {
		t.Fatalf("not suppressed after the streak: %s", e.Status)
	}
}

func TestUnmatchedEvent(t *testing.T) {
	f := setup(t)
	res, err := f.s.ApplySESEvent(context.Background(), sesevents.Event{ID: "x", Type: sesevents.Delivery, SESMessageID: "someone-else"})
	if err != nil || !res.Unmatched {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestReputationStop(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	for i := 0; i < 4; i++ {
		id := sent(t, f, "r"+string(rune('a'+i)), "u"+string(rune('a'+i))+"@example.com")
		if i == 0 { // 1 of 4 bounced: 25 %
			if _, err := f.s.ApplySESEvent(ctx, sesevents.Event{ID: "rb", Type: sesevents.Bounce, BounceType: "Permanent", TaggedID: id,
				Recipients: []string{"ua@example.com"}}); err != nil {
				t.Fatal(err)
			}
		}
	}
	pol := store.ReputationPolicy{MinSent: 10, BounceStop: 0.04, ComplaintStop: 0.0008, BounceClean: 0.02, ComplaintClean: 0.0005, MinPaused: 2 * time.Hour}
	// Below the sample size: nothing.
	if _, paused, _, err := f.s.Reputation(ctx, pol); err != nil || len(paused) != 0 {
		t.Fatalf("paused below the sample: %v %v", paused, err)
	}
	pol.MinSent = 4
	rates, paused, _, err := f.s.Reputation(ctx, pol)
	if err != nil || len(paused) != 1 || paused[0] != "acme" {
		t.Fatalf("paused = %v, %v (rates %+v)", paused, err, rates)
	}
	// Paused: TRANSACTIONAL is held, CRITICAL still goes.
	_, _ = f.s.Enqueue(ctx, msg(f, "held", 2, "new@example.com"))
	crit := msg(f, "crit", 1, "new2@example.com")
	_, _ = f.s.Enqueue(ctx, crit)
	heads, _ := f.s.Heads(ctx, store.AnySize, store.AnySize)
	if len(heads) != 1 || heads[0].Priority != 1 {
		t.Fatalf("heads while paused = %+v", heads)
	}
	if err := f.s.ResetReputation(ctx, "acme"); err != nil {
		t.Fatal(err)
	}
	if heads, _ := f.s.Heads(ctx, store.AnySize, store.AnySize); len(heads) != 2 {
		t.Fatalf("heads after reset = %+v", heads)
	}
}

func TestReputationRecoversByItself(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	pol := store.ReputationPolicy{MinSent: 4, BounceStop: 0.04, ComplaintStop: 0.0008, BounceClean: 0.02, ComplaintClean: 0.0005, MinPaused: 2 * time.Hour}
	ids := []string{}
	for i := 0; i < 4; i++ {
		ids = append(ids, sent(t, f, "q"+string(rune('a'+i)), "w"+string(rune('a'+i))+"@example.com"))
	}
	if _, err := f.s.ApplySESEvent(ctx, sesevents.Event{ID: "qb", Type: sesevents.Bounce, BounceType: "Permanent", TaggedID: ids[0],
		Recipients: []string{"wa@example.com"}}); err != nil {
		t.Fatal(err)
	}
	if _, stopped, _, _ := f.s.Reputation(ctx, pol); len(stopped) != 1 {
		t.Fatalf("not stopped: %v", stopped)
	}
	// The stop keeps the rates it saw, and they stay as they were while the live rates move on.
	snap := func() *store.ReputationSnapshot {
		t.Helper()
		a, err := f.s.AppInfoBySlug(ctx, "acme")
		if err != nil {
			t.Fatal(err)
		}
		return a.ReputationSnapshot
	}
	want := store.ReputationSnapshot{Sent: 4, Bounced: 1, BounceRate: 0.25, WindowHours: 24, MinSent: 4, BounceStop: 0.04,
		ComplaintStop: 0.0008}
	if got := snap(); got == nil || *got != want {
		t.Fatalf("snapshot at the stop = %+v, want %+v", got, want)
	}
	setStatus := func(status string) {
		t.Helper()
		if _, err := f.s.Pool().Exec(ctx, `UPDATE messages SET status = $2 WHERE id = $1`, ids[0], status); err != nil {
			t.Fatal(err)
		}
	}
	setStatus(store.StatusDelivered) // the live counts change, the snapshot does not
	if rates, err := f.s.ReputationRates(ctx); err != nil || len(rates) == 0 || rates[0].App != "acme" || rates[0].Bounced != 0 ||
		rates[0].Snapshot == nil || rates[0].Snapshot.Bounced != 1 {
		t.Fatalf("ReputationRates = %+v, %v", rates, err)
	}
	setStatus(store.StatusBounced)
	// Still bad, or not stopped long enough: stays stopped.
	if _, _, resumed, _ := f.s.Reputation(ctx, pol); len(resumed) != 0 {
		t.Fatalf("resumed too early: %v", resumed)
	}
	// Two hours later, the bad sends are older than 24 hours (the window moved on) and the last two hours are clean.
	exec := func(sql string) {
		if _, err := f.s.Pool().Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE apps SET reputation_paused_at = now() - interval '3 hours' WHERE slug = 'acme'`)
	exec(`UPDATE messages SET sent_at = now() - interval '25 hours'`)
	if _, _, resumed, err := f.s.Reputation(ctx, pol); err != nil || len(resumed) != 1 || resumed[0] != "acme" {
		t.Fatalf("not resumed: %v %v", resumed, err)
	}
	if heads, _ := f.s.Heads(ctx, store.AnySize, store.AnySize); len(heads) != 0 { // nothing queued; just make sure the app is open again
		t.Fatalf("heads = %+v", heads)
	}
	var paused bool
	_ = f.s.Pool().QueryRow(ctx, `SELECT reputation_paused FROM apps WHERE slug = 'acme'`).Scan(&paused)
	if paused {
		t.Fatal("still paused")
	}
	if got := snap(); got != nil {
		t.Fatalf("snapshot after the resume = %+v", got)
	}

	// Bad again within 7 days of the automatic resume: stopped with a repeat reason and NOT reopened by itself.
	exec(`UPDATE messages SET sent_at = now() - interval '30 minutes'`)
	if _, stopped, _, _ := f.s.Reputation(ctx, pol); len(stopped) != 1 {
		t.Fatalf("not stopped again: %v", stopped)
	}
	var reason string
	_ = f.s.Pool().QueryRow(ctx, `SELECT reputation_reason FROM apps WHERE slug = 'acme'`).Scan(&reason)
	if reason != "bounce_rate_repeat" {
		t.Fatalf("reason = %q", reason)
	}
	exec(`UPDATE apps SET reputation_paused_at = now() - interval '3 hours' WHERE slug = 'acme'`)
	exec(`UPDATE messages SET sent_at = now() - interval '25 hours'`)
	if _, _, resumed, _ := f.s.Reputation(ctx, pol); len(resumed) != 0 {
		t.Fatalf("resumed by itself twice within 7 days: %v", resumed)
	}
	// Even after the 7 days, a repeat stop waits for the operator.
	exec(`UPDATE apps SET reputation_auto_resumed_at = now() - interval '8 days' WHERE slug = 'acme'`)
	if _, _, resumed, _ := f.s.Reputation(ctx, pol); len(resumed) != 0 {
		t.Fatalf("a repeat stop resumed by itself after 7 days: %v", resumed)
	}
	if got := snap(); got == nil || got.Sent != 4 {
		t.Fatalf("snapshot of the repeat stop = %+v", got)
	}
	if err := f.s.ResetReputation(ctx, "acme"); err != nil { // the operator's fallback
		t.Fatal(err)
	}
	if got := snap(); got != nil {
		t.Fatalf("snapshot after the reset = %+v", got)
	}
}

func TestNewFeedbackRestartsTheSuppressionWindow(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	id := sent(t, f, "w1", "kotu@example.com")
	if _, err := f.s.ApplySESEvent(ctx, sesevents.Event{ID: "w-b", Type: sesevents.Bounce, BounceType: "Permanent", TaggedID: id,
		Recipients: []string{"kotu@example.com"}}); err != nil {
		t.Fatal(err)
	}
	// The suppression is almost 3 years old when a complaint for the same address arrives.
	if _, err := f.s.Pool().Exec(ctx, `UPDATE suppressions SET last_at = now() - interval '1095 days'`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.ApplySESEvent(ctx, sesevents.Event{ID: "w-c", Type: sesevents.Complaint, TaggedID: id,
		Recipients: []string{"kotu@example.com"}}); err != nil {
		t.Fatal(err)
	}
	var reason string
	var permanent, fresh bool
	if err := f.s.Pool().QueryRow(ctx, `SELECT reason, expires_at IS NULL, last_at > now() - interval '1 minute' FROM suppressions`).
		Scan(&reason, &permanent, &fresh); err != nil {
		t.Fatal(err)
	}
	if reason != "bounce" || !permanent || !fresh {
		t.Fatalf("after a new complaint: reason=%s permanent=%v restarted=%v", reason, permanent, fresh)
	}
	if c, err := f.s.Retention(ctx, time.Now().Add(2*24*time.Hour), false); err != nil || c.SuppressionsAged != 0 {
		t.Fatalf("retention two days later = %+v, %v (the restarted suppression must stay)", c, err)
	}
}

// A domain's rates are the gate's sample (live mail sent in 24 hours) narrowed to the From address's domain: for an
// application sending from one domain they equal its own rates.
func TestDomainRates(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	ids := []string{sent(t, f, "d1", "a@example.com"), sent(t, f, "d2", "b@example.com"), sent(t, f, "d3", "c@example.com")}
	if _, err := f.s.ApplySESEvent(ctx, sesevents.Event{ID: "db", Type: sesevents.Bounce, BounceType: "Permanent", TaggedID: ids[0],
		Recipients: []string{"a@example.com"}}); err != nil {
		t.Fatal(err)
	}
	// Outside the sample: a message sent 25 hours ago, and one in test mode.
	if _, err := f.s.Pool().Exec(ctx, `UPDATE messages SET sent_at = now() - interval '25 hours' WHERE id = $1`, ids[2]); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Pool().Exec(ctx, `UPDATE messages SET mode = 'test' WHERE id = $1`, ids[1]); err != nil {
		t.Fatal(err)
	}
	sent(t, f, "d4", "d@example.com")
	got, err := f.s.DomainRates(ctx, "Acme.Example")
	if err != nil || got.Sent != 2 || got.Bounced != 1 || got.Complained != 0 || got.BounceRate() != 0.5 {
		t.Fatalf("DomainRates = %+v, %v", got, err)
	}
	rates, err := f.s.ReputationRates(ctx)
	if err != nil || rates[0].App != "acme" || rates[0].Sent != got.Sent || rates[0].Bounced != got.Bounced {
		t.Fatalf("the application's rates %+v differ from its only domain's %+v (%v)", rates, got, err)
	}
	if other, err := f.s.DomainRates(ctx, "else.example"); err != nil || other.Sent != 0 {
		t.Fatalf("another domain = %+v, %v", other, err)
	}
}
