package store_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kodbrew/openoutbox/internal/store"
	"github.com/kodbrew/openoutbox/internal/testdb"
	"github.com/kodbrew/openoutbox/internal/token"
)

var pepper = []byte("test-pepper-test-pepper-test-pep")

type fixture struct {
	s        *store.Store
	app      store.App
	tokenID  string
	secret   string
	authApp  store.App
	authTok  string
	authSecr string
}

func setup(t *testing.T) fixture { t.Helper(); return setupPool(t, testdb.New(t)) }

// setupApp runs the store as a role with the production application role's privileges (no TEMPORARY, not the owner).
func setupApp(t *testing.T) fixture {
	t.Helper()
	_, app := testdb.NewApp(t)
	return setupPool(t, app)
}

func setupPool(t *testing.T, pool *pgxpool.Pool) fixture {
	t.Helper()
	ctx := context.Background()
	s := store.New(pool, pepper)
	app, err := s.CreateApp(ctx, store.App{Slug: "acme", Name: "Acme"})
	if err != nil {
		t.Fatal(err)
	}
	id, secret, err := s.CreateToken(ctx, app.ID, token.Live, nil, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	auth, err := s.CreateApp(ctx, store.App{Slug: "sso", Name: "SSO", MaxPriority: 1, DefaultPriority: 1})
	if err != nil {
		t.Fatal(err)
	}
	aid, asec, err := s.CreateToken(ctx, auth.ID, token.Live, []string{"send"}, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	return fixture{s: s, app: app, tokenID: id, secret: secret, authApp: auth, authTok: aid, authSecr: asec}
}

func msg(f fixture, key string, prio int, to ...string) store.NewMessage {
	if len(to) == 0 {
		to = []string{"veli@example.com"}
	}
	return store.NewMessage{
		AppID: f.app.ID, ForAppID: f.app.ID, TokenID: f.tokenID, Mode: "live", IdempotencyKey: key,
		RequestHash: store.HashRequest([]byte(key), []byte(to[0])), Priority: prio,
		FromAddr: "no-reply@acme.example", Recipients: to, Subject: "s", Text: "t",
	}
}

func TestAuthenticate(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	p, err := f.s.Authenticate(ctx, f.secret, "")
	if err != nil || p.AppSlug != "acme" || p.Mode != token.Live || p.TokenID != f.tokenID {
		t.Fatalf("Authenticate = %+v, %v", p, err)
	}
	if _, err := f.s.Authenticate(ctx, f.secret, f.tokenID); err != nil {
		t.Fatalf("with matching id: %v", err)
	}
	if _, err := f.s.Authenticate(ctx, f.secret, f.authTok); !errors.Is(err, store.ErrUnauthenticated) {
		t.Fatalf("another token's id accepted: %v", err)
	}
	_, other, _ := token.Generate(token.Live)
	if _, err := f.s.Authenticate(ctx, other, ""); !errors.Is(err, store.ErrUnauthenticated) {
		t.Fatalf("unknown secret: %v", err)
	}
	if err := f.s.RevokeToken(ctx, f.tokenID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Authenticate(ctx, f.secret, ""); !errors.Is(err, store.ErrUnauthenticated) {
		t.Fatalf("revoked token accepted: %v", err)
	}
}

// A token issued by an earlier release (kbmk_ id, kbms_ secret) keeps authenticating, with and without its id (SMTP
// AUTH sends the id as the user name); new tokens get the oob prefixes.
func TestLegacyTokenAuthenticates(t *testing.T) {
	pool := testdb.New(t)
	s := store.New(pool, pepper)
	ctx := context.Background()
	app, err := s.CreateApp(ctx, store.App{Slug: "acme", Name: "Acme"})
	if err != nil {
		t.Fatal(err)
	}
	legacyID := token.LegacyIDPrefix + "live_" + strings.Repeat("0a", 8)
	legacySecret := token.LegacySecretPrefix + "live_" + strings.Repeat("Ab-_", 10) + "xyz"
	if _, err := pool.Exec(ctx, `INSERT INTO tokens (id, app_id, mode, secret_hash, scopes) VALUES ($1, $2, 'live', $3, '{send,read}')`,
		legacyID, app.ID, token.Hash(pepper, legacySecret)); err != nil {
		t.Fatal(err)
	}
	for _, wantID := range []string{"", legacyID} {
		if p, err := s.Authenticate(ctx, legacySecret, wantID); err != nil || p.TokenID != legacyID || p.Mode != token.Live {
			t.Fatalf("legacy token (id %q) = %+v, %v", wantID, p, err)
		}
	}
	id, secret, err := s.CreateToken(ctx, app.ID, token.Test, nil, "", nil)
	if err != nil || !strings.HasPrefix(id, "oobk_test_") || !strings.HasPrefix(secret, "oobs_test_") {
		t.Fatalf("new token %q: %v", id, err)
	}
	if p, err := s.Authenticate(ctx, secret, id); err != nil || p.TokenID != id {
		t.Fatalf("new token = %+v, %v", p, err)
	}
}

func TestExpiredToken(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	past := time.Now().Add(-time.Minute)
	_, secret, err := f.s.CreateToken(ctx, f.app.ID, token.Test, nil, "", &past)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Authenticate(ctx, secret, ""); !errors.Is(err, store.ErrUnauthenticated) {
		t.Fatalf("expired token accepted: %v", err)
	}
}

func TestSenderPolicy(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	if err := f.s.AddSenderRule(ctx, f.app.ID, "*@acme.example"); err != nil {
		t.Fatal(err)
	}
	if err := f.s.AddSenderRule(ctx, f.authApp.ID, "noreply@example.org"); err != nil {
		t.Fatal(err)
	}
	if err := f.s.ReserveSender(ctx, f.authApp.ID, "noreply@example.org"); err != nil {
		t.Fatal(err)
	}
	if err := f.s.SetDomainStatus(ctx, "acme.example", "ready", ""); err != nil {
		t.Fatal(err)
	}
	pol, err := f.s.SenderPolicy(ctx, "acme")
	if err != nil {
		t.Fatal(err)
	}
	if err := pol.Check("no-reply@acme.example"); err != nil {
		t.Fatalf("allowed sender refused: %v", err)
	}
	if err := pol.Check("noreply@example.org"); err == nil {
		t.Fatal("reserved sender allowed")
	}
	apol, _ := f.s.SenderPolicy(ctx, "sso")
	if err := apol.Check("noreply@example.org"); err == nil {
		t.Fatal("example.org is not ready yet, but the check passed")
	}
}

func TestEnqueueIdempotency(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	m := msg(f, "k1", 2)
	a, err := f.s.Enqueue(ctx, m)
	if err != nil || a.Status != store.StatusQueued || a.Existing {
		t.Fatalf("first = %+v, %v", a, err)
	}
	b, err := f.s.Enqueue(ctx, m)
	if err != nil || b.ID != a.ID || !b.Existing {
		t.Fatalf("repeat = %+v, %v", b, err)
	}
	m2 := msg(f, "k1", 2, "baska@example.com")
	if _, err := f.s.Enqueue(ctx, m2); !errors.Is(err, store.ErrIdempotencyConflict) {
		t.Fatalf("same key, other body: %v", err)
	}
}

// A key is remembered for 24 hours (issue #11): reused after them, with the same request or another one, it starts a
// new message instead of failing on the unique constraint; the old message keeps its row, without the key.
func TestEnqueueKeyAfterWindow(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	m := msg(f, "k", 2)
	first, err := f.s.Enqueue(ctx, m)
	if err != nil {
		t.Fatal(err)
	}
	age := func(id uuid.UUID) {
		t.Helper()
		if _, err := f.s.Pool().Exec(ctx, `UPDATE messages SET created_at = created_at - interval '25 hours' WHERE id = $1`, id); err != nil {
			t.Fatal(err)
		}
	}
	age(first.ID)
	second, err := f.s.Enqueue(ctx, m)
	if err != nil || second.Existing || second.ID == first.ID || second.Status != store.StatusQueued {
		t.Fatalf("same key and body after 25 hours = %+v, %v (first %v)", second, err, first.ID)
	}
	again, err := f.s.Enqueue(ctx, m)
	if err != nil || !again.Existing || again.ID != second.ID {
		t.Fatalf("repeat within the window = %+v, %v (want %v)", again, err, second.ID)
	}
	var key *string
	if err := f.s.Pool().QueryRow(ctx, `SELECT idempotency_key FROM messages WHERE id = $1`, first.ID).Scan(&key); err != nil || key != nil {
		t.Fatalf("old message key = %v, %v; want NULL", key, err)
	}
	age(second.ID)
	other := msg(f, "k", 2, "baska@example.com")
	third, err := f.s.Enqueue(ctx, other)
	if err != nil || third.Existing || third.ID == second.ID {
		t.Fatalf("same key, other body after 25 hours = %+v, %v", third, err)
	}
}

func TestEnqueueConcurrentSameKey(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	m := msg(f, "race", 2)
	var wg sync.WaitGroup
	ids := make([]uuid.UUID, 4)
	errs := make([]error, 4)
	for i := range ids {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			e, err := f.s.Enqueue(ctx, m)
			ids[i], errs[i] = e.ID, err
		}(i)
	}
	wg.Wait()
	for i := range ids {
		if errs[i] != nil || ids[i] != ids[0] {
			t.Fatalf("concurrent enqueue %d: %v %v (first %v)", i, ids[i], errs[i], ids[0])
		}
	}
}

func TestSuppression(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	if err := f.s.Suppress(ctx, "Kotu@Example.com", "acme.example", "bounce", nil); err != nil {
		t.Fatal(err)
	}
	e, err := f.s.Enqueue(ctx, msg(f, "s1", 2, "kotu@example.com"))
	if err != nil || e.Status != store.StatusSuppressed {
		t.Fatalf("all suppressed: %+v %v", e, err)
	}
	e, err = f.s.Enqueue(ctx, msg(f, "s2", 2, "kotu@example.com", "iyi@example.com"))
	if err != nil || e.Status != store.StatusQueued {
		t.Fatalf("partly suppressed: %+v %v", e, err)
	}
	if store.Mask("veli@example.com") != "v***@example.com" {
		t.Fatal("mask")
	}
}

// Suppressions shows an application only its own sender domains, the same ones Unsuppress may touch.
func TestSuppressionsOwnDomainsOnly(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	// acme sends from acme.example and alone.example; example.org is shared with sso; sso.example is sso's own.
	for _, r := range []string{"*@acme.example", "info@alone.example", "a@example.org"} {
		if err := f.s.AddSenderRule(ctx, f.app.ID, r); err != nil {
			t.Fatal(err)
		}
	}
	for _, r := range []string{"noreply@example.org", "*@sso.example"} {
		if err := f.s.AddSenderRule(ctx, f.authApp.ID, r); err != nil {
			t.Fatal(err)
		}
	}
	const addr = "kotu@example.com"
	expires := time.Now().Add(7 * 24 * time.Hour)
	past := time.Now().Add(-time.Hour)
	for _, c := range []struct {
		domain, reason string
		expires        *time.Time
	}{
		{"acme.example", "bounce", nil},
		{"alone.example", "transient", &expires},
		{"example.org", "complaint", nil},    // shared
		{"sso.example", "manual", nil},       // another application's
		{"elsewhere.example", "bounce", nil}, // nobody's
	} {
		if err := f.s.Suppress(ctx, addr, c.domain, c.reason, c.expires); err != nil {
			t.Fatal(err)
		}
	}
	got, err := f.s.Suppressions(ctx, "acme", "Kotu@Example.com")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("entries = %+v", got)
	}
	if g := got[0]; g.SenderDomain != "acme.example" || g.Reason != "bounce" || g.ExpiresAt != nil ||
		g.CreatedAt.IsZero() || time.Since(g.CreatedAt) > time.Minute {
		t.Fatalf("own domain = %+v", g)
	}
	if g := got[1]; g.SenderDomain != "alone.example" || g.Reason != "transient" || g.ExpiresAt == nil ||
		g.ExpiresAt.Sub(expires).Abs() > time.Second {
		t.Fatalf("transient = %+v", g)
	}

	// An expired transient entry no longer stops sending, so it is not reported either.
	if err := f.s.Suppress(ctx, addr, "alone.example", "transient", &past); err != nil {
		t.Fatal(err)
	}
	if got, err = f.s.Suppressions(ctx, "acme", addr); err != nil || len(got) != 1 || got[0].SenderDomain != "acme.example" {
		t.Fatalf("after expiry = %+v %v", got, err)
	}

	// sso sees only sso.example: example.org is shared, acme's domains are not its own.
	if got, err = f.s.Suppressions(ctx, "sso", addr); err != nil || len(got) != 1 || got[0].SenderDomain != "sso.example" ||
		got[0].Reason != "manual" {
		t.Fatalf("other app = %+v %v", got, err)
	}

	// An unknown address is an empty list, not an error.
	if got, err = f.s.Suppressions(ctx, "acme", "iyi@example.com"); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("unknown address = %#v %v", got, err)
	}
}

func TestHourlyLimit(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		m := msg(f, "h"+string(rune('a'+i)), 2)
		m.HourlyLimit = 2
		if _, err := f.s.Enqueue(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	m := msg(f, "hz", 2)
	m.HourlyLimit = 2
	if _, err := f.s.Enqueue(ctx, m); !errors.Is(err, store.ErrHourlyLimit) {
		t.Fatalf("third message: %v", err)
	}
}

func TestRecordOnly(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	m := msg(f, "t1", 2)
	m.Mode, m.RecordOnly = "test", true
	e, err := f.s.Enqueue(ctx, m)
	if err != nil || e.Status != store.StatusTest {
		t.Fatalf("record only: %+v %v", e, err)
	}
	heads, _ := f.s.Heads(ctx, store.AnySize)
	if len(heads) != 0 {
		t.Fatalf("test message is in the queue: %+v", heads)
	}
}

func TestHeadsClaimAndFinish(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	first, _ := f.s.Enqueue(ctx, msg(f, "a", 2))
	_, _ = f.s.Enqueue(ctx, msg(f, "b", 2))
	am := msg(f, "c", 1)
	am.AppID, am.ForAppID, am.TokenID, am.FromAddr = f.authApp.ID, f.authApp.ID, f.authTok, "noreply@example.org"
	_, _ = f.s.Enqueue(ctx, am)

	heads, err := f.s.Heads(ctx, store.AnySize)
	if err != nil || len(heads) != 2 {
		t.Fatalf("heads = %+v, %v", heads, err)
	}
	if heads[0].Priority != 1 || heads[0].AppSlug != "sso" || heads[1].AppSlug != "acme" {
		t.Fatalf("heads order = %+v", heads)
	}
	o, err := testdb.ClaimNext(ctx, f.s, 2, f.app.ID)
	if err != nil || o.ID != first.ID || o.Attempts != 1 || o.Recipients[0] != "veli@example.com" {
		t.Fatalf("claim = %+v, %v", o, err)
	}
	if err := f.s.MarkSent(ctx, o.ID, o.ClaimID, "ses-1"); err != nil {
		t.Fatal(err)
	}
	if err := f.s.MarkSent(ctx, o.ID, o.ClaimID, "ses-1"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("second finish of the same message: %v", err)
	}
	v, err := f.s.GetMessage(ctx, f.app.ID, o.ID)
	if err != nil || v.Status != store.StatusSent || v.SESMessageID != "ses-1" || len(v.Events) != 2 || v.RecipientDomain != "example.com" {
		t.Fatalf("view = %+v, %v", v, err)
	}
	if _, err := f.s.GetMessage(ctx, f.authApp.ID, o.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("another app read the message: %v", err)
	}
	if u, err := f.s.SentUsage(ctx, time.Now()); err != nil || u.App != 1 || u.Total() != 1 {
		t.Fatalf("sent in window = %+v, %v", u, err)
	}

	// Retry later: not due, so not a head.
	o2, _ := testdb.ClaimNext(ctx, f.s, 2, f.app.ID)
	if err := f.s.Retry(ctx, o2.ID, o2.ClaimID, time.Now().Add(time.Hour), "timeout"); err != nil {
		t.Fatal(err)
	}
	if _, err := testdb.ClaimNext(ctx, f.s, 2, f.app.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("claimed a message that is not due: %v", err)
	}
	// Requeue keeps the attempt count.
	o3, _ := testdb.ClaimNext(ctx, f.s, 1, f.authApp.ID)
	if err := f.s.Requeue(ctx, o3.ID, o3.ClaimID); err != nil {
		t.Fatal(err)
	}
	o3b, _ := testdb.ClaimNext(ctx, f.s, 1, f.authApp.ID)
	if o3b.Attempts != 1 {
		t.Fatalf("attempts after requeue = %d, want 1", o3b.Attempts)
	}
	if err := f.s.Fail(ctx, o3b.ID, o3b.ClaimID, store.StatusRejected, "MessageRejected"); err != nil {
		t.Fatal(err)
	}

	evs, err := f.s.ListEvents(ctx, f.app.ID, 0, 100)
	if err != nil || len(evs) != 3 { // queued a, queued b, sent a
		t.Fatalf("events = %+v, %v", evs, err)
	}
	more, _ := f.s.ListEvents(ctx, f.app.ID, evs[len(evs)-1].ID, 100)
	if len(more) != 0 {
		t.Fatalf("events after cursor = %+v", more)
	}
}

func TestSweepStuck(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	_, _ = f.s.Enqueue(ctx, msg(f, "x", 2))
	o, _ := testdb.ClaimNext(ctx, f.s, 2, f.app.ID)
	if n, err := f.s.SweepStuck(ctx, time.Hour); err != nil || n != 0 {
		t.Fatalf("fresh sending swept: %d %v", n, err)
	}
	if _, err := f.s.Pool().Exec(ctx, `UPDATE messages SET updated_at = now() - interval '2 hours' WHERE id = $1`, o.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := f.s.SweepStuck(ctx, time.Hour); err != nil || n != 1 {
		t.Fatalf("stuck not swept: %d %v", n, err)
	}
	v, _ := f.s.GetMessage(ctx, f.app.ID, o.ID)
	if v.Status != store.StatusFailed {
		t.Fatalf("status = %s", v.Status)
	}
}

func TestLease(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	ok, err := f.s.TryLease(ctx, "sender", "a", time.Minute)
	if err != nil || !ok {
		t.Fatalf("a: %v %v", ok, err)
	}
	if ok, _ := f.s.TryLease(ctx, "sender", "b", time.Minute); ok {
		t.Fatal("b took a live lease")
	}
	if ok, _ := f.s.TryLease(ctx, "sender", "a", time.Minute); !ok {
		t.Fatal("a could not renew")
	}
	if err := f.s.ReleaseLease(ctx, "sender", "a"); err != nil {
		t.Fatal(err)
	}
	if ok, _ := f.s.TryLease(ctx, "sender", "b", time.Minute); !ok {
		t.Fatal("b could not take a released lease")
	}
	if _, err := f.s.Pool().Exec(ctx, `UPDATE leases SET expires_at = now() - interval '1 second'`); err != nil {
		t.Fatal(err)
	}
	if ok, _ := f.s.TryLease(ctx, "sender", "a", time.Minute); !ok {
		t.Fatal("a could not take an expired lease")
	}
}

func TestHourlyLimitCoversTestModeSends(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		m := msg(f, "tm"+string(rune('a'+i)), 2, "mailtest@example.org")
		m.Mode, m.HourlyLimit = "test", 2 // test token, allowlisted recipient: really sent
		if _, err := f.s.Enqueue(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	m := msg(f, "tmz", 2, "mailtest@example.org")
	m.Mode, m.HourlyLimit = "test", 2
	if _, err := f.s.Enqueue(ctx, m); !errors.Is(err, store.ErrHourlyLimit) {
		t.Fatalf("third test-mode send: %v", err)
	}
	// Record-only test messages are not limited.
	r := msg(f, "tmr", 2)
	r.Mode, r.RecordOnly, r.HourlyLimit = "test", true, 2
	if _, err := f.s.Enqueue(ctx, r); err != nil {
		t.Fatalf("record-only limited: %v", err)
	}
}

func TestTraceCarrierRoundTrip(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	m := msg(f, "tc", 2)
	m.TraceCarrier = map[string]string{"traceparent": "00-4500a1df8dc3156e73d262c05d754628-7a1c0f3b9e2d4c61-01"}
	if _, err := f.s.Enqueue(ctx, m); err != nil {
		t.Fatal(err)
	}
	o, err := testdb.ClaimNext(ctx, f.s, 2, f.app.ID)
	if err != nil || o.TraceCarrier["traceparent"] != m.TraceCarrier["traceparent"] {
		t.Fatalf("carrier = %v, %v", o.TraceCarrier, err)
	}
	depth, err := f.s.QueueDepth(ctx)
	if err != nil || depth[2] != 0 || depth[1] != 0 {
		t.Fatalf("depth = %v, %v", depth, err)
	}
}

func TestTakeTokens(t *testing.T) {
	owner, app := testdb.NewApp(t)
	s := store.New(app, pepper)
	ctx := context.Background()
	set := func(tokens float64, ago time.Duration) {
		t.Helper()
		if _, err := owner.Exec(ctx, `UPDATE rate_buckets SET tokens = $1, updated_at = clock_timestamp() - $2::interval WHERE name = 'relay'`,
			tokens, ago.String()); err != nil {
			t.Fatal(err)
		}
	}
	take := func(n int) bool {
		t.Helper()
		ok, err := s.TakeTokens(ctx, "relay", n, 2)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	set(2, 0)
	if !take(5) { // more than the burst needs only a full bucket, and leaves a debt of 3
		t.Fatal("full bucket refused 5")
	}
	if take(1) {
		t.Fatal("bucket in debt gave a token")
	}
	set(-3, 3*time.Second) // three seconds at 2/s pay the debt and refill to the burst (2)
	if !take(2) {
		t.Fatal("refilled bucket refused 2")
	}
	set(0, time.Hour) // a long idle bucket holds one second's worth, not an hour's
	if !take(2) || take(1) {
		t.Fatal("refill is not capped at the burst")
	}
}

func TestInTxRollsBackStoreCalls(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	boom := errors.New("boom")
	err := f.s.InTx(ctx, func(tx *store.Store) error {
		if _, err := tx.CreateApp(ctx, store.App{Slug: "rolled", Name: "Rolled"}); err != nil {
			return err
		}
		// A store function with its own transaction runs as a savepoint inside this one.
		if _, err := tx.RegisterSender(ctx, "rolled", "a@rolled.example"); !errors.Is(err, store.ErrZoneNotAllowed) {
			t.Errorf("RegisterSender in tx = %v", err)
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("InTx = %v", err)
	}
	if _, err := f.s.AppBySlug(ctx, "rolled"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("app survived the rollback: %v", err)
	}
	if err := f.s.InTx(ctx, func(tx *store.Store) error {
		_, err := tx.CreateApp(ctx, store.App{Slug: "kept", Name: "Kept"})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.AppBySlug(ctx, "kept"); err != nil {
		t.Fatalf("committed app missing: %v", err)
	}
}

// Every write that ends a claim touches only its own: one that comes late, after the message went back to the queue and
// was claimed again, changes nothing, although the attempt number is the same.
func TestLateWritesOfAnEndedClaim(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	if _, err := f.s.Enqueue(ctx, msg(f, "late", 2, "r@example.com")); err != nil {
		t.Fatal(err)
	}
	first, err := testdb.ClaimNext(ctx, f.s, 2, f.app.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.Requeue(ctx, first.ID, first.ClaimID); err != nil { // went through, but the answer was lost
		t.Fatal(err)
	}
	second, err := testdb.ClaimNext(ctx, f.s, 2, f.app.ID)
	if err != nil || second.ID != first.ID || second.Attempts != first.Attempts {
		t.Fatalf("%+v, %v", second, err)
	}
	for name, late := range map[string]error{
		"requeue": f.s.Requeue(ctx, first.ID, first.ClaimID),
		"retry":   f.s.Retry(ctx, first.ID, first.ClaimID, time.Now(), "late"),
		"fail":    f.s.Fail(ctx, first.ID, first.ClaimID, store.StatusFailed, "late"),
		"sent":    f.s.MarkSent(ctx, first.ID, first.ClaimID, "late"),
	} {
		if !errors.Is(late, store.ErrNotFound) {
			t.Errorf("a late %s: %v", name, late)
		}
	}
	if err := f.s.MarkSent(ctx, second.ID, second.ClaimID, "ses-1"); err != nil {
		t.Fatalf("the claim in force: %v", err)
	}
}
