package store_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kodbrew/openoutbox/internal/db"
	"github.com/kodbrew/openoutbox/internal/sesevents"
	"github.com/kodbrew/openoutbox/internal/store"
	"github.com/kodbrew/openoutbox/internal/testdb"
)

// frozen stops the caller after the first statement that contains sql, until end is closed.
type frozen struct {
	sql          string
	once         sync.Once
	reached, end chan struct{}
}

type tracedSQL struct{}

func (f *frozen) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	return context.WithValue(ctx, tracedSQL{}, q.SQL)
}

func (f *frozen) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryEndData) {
	if sql, _ := ctx.Value(tracedSQL{}).(string); strings.Contains(sql, f.sql) {
		f.once.Do(func() { close(f.reached); <-f.end })
	}
}

// A replica that is frozen in the middle of any write to a message lets go of the message's row soon: before the
// sender's lease ends (15 s).
func TestFrozenReplicaLetsGoOfTheMessage(t *testing.T) {
	for _, c := range []struct {
		name, after string // the statement after which the replica stops
		prepare     string // applied to the message, which is in "sending"
		within      time.Duration
		write       func(ctx context.Context, f fixture, s *store.Store, m store.Outgoing) error
	}{
		{"recording a sent message", "ses_message_id = $3", "", time.Second,
			func(ctx context.Context, _ fixture, s *store.Store, m store.Outgoing) error {
				return s.MarkSent(ctx, m.ID, m.ClaimID, "ses-1")
			}},
		{"claiming it", "SET status = 'sending'", `status = 'queued'`, time.Second,
			func(ctx context.Context, _ fixture, s *store.Store, m store.Outgoing) error {
				_, err := s.Claim(ctx, m.ID, uuid.New())
				return err
			}},
		{"sweeping it", "outcome unknown", `updated_at = now() - interval '1 hour'`, time.Second,
			func(ctx context.Context, _ fixture, s *store.Store, _ store.Outgoing) error {
				_, err := s.SweepStuck(ctx, time.Minute)
				return err
			}},
		{"applying an event of SES", "FOR UPDATE OF m", `status = 'sent', ses_message_id = 'ses-1'`, 3 * time.Second,
			func(ctx context.Context, _ fixture, s *store.Store, m store.Outgoing) error {
				_, err := s.ApplySESEvent(ctx, sesevents.Event{ID: "e", Type: sesevents.Delivery, SESMessageID: "ses-1", TaggedID: m.ID.String(), Recipients: []string{"veli@example.com"}})
				return err
			}},
		{"reusing its idempotency key after a day", "SET idempotency_key = NULL", `status = 'queued', created_at = now() - interval '25 hours'`, 13 * time.Second,
			func(ctx context.Context, f fixture, s *store.Store, _ store.Outgoing) error {
				_, err := s.Enqueue(ctx, msg(f, "k", 2))
				return err
			}},
		{"retention", "content_purged = true", `status = 'sent', created_at = now() - interval '10 days'`, 13 * time.Second,
			func(ctx context.Context, _ fixture, s *store.Store, _ store.Outgoing) error {
				_, err := s.Retention(ctx, time.Now(), false)
				return err
			}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			f := setup(t)
			if _, err := f.s.Enqueue(ctx, msg(f, "k", 2)); err != nil {
				t.Fatal(err)
			}
			m, err := testdb.ClaimNext(ctx, f.s, 2, f.app.ID)
			if err != nil {
				t.Fatal(err)
			}
			if c.prepare != "" {
				if _, err := f.s.Pool().Exec(ctx, `UPDATE messages SET `+c.prepare); err != nil {
					t.Fatal(err)
				}
			}
			stop := &frozen{sql: c.after, reached: make(chan struct{}), end: make(chan struct{})}
			pool, err := db.Open(ctx, f.s.Pool().Config().ConnString(), db.WithTracer(stop))
			if err != nil {
				t.Fatal(err)
			}
			defer pool.Close()
			done := make(chan struct{})
			go func() { defer close(done); _ = c.write(ctx, f, store.New(pool, pepper), m) }()
			defer func() { close(stop.end); <-done }()
			select {
			case <-stop.reached:
			case <-time.After(10 * time.Second):
				t.Fatal("the statement was not reached")
			}
			start := time.Now()
			wctx, cancel := context.WithTimeout(ctx, 20*time.Second)
			defer cancel()
			if _, err := f.s.Pool().Exec(wctx, `SELECT 1 FROM messages WHERE id = $1 FOR UPDATE`, m.ID); err != nil {
				t.Fatalf("still held after %s: %v", time.Since(start).Round(time.Second), err)
			}
			if d := time.Since(start); d > c.within {
				t.Errorf("held for %s, want at most %s", d, c.within)
			}
		})
	}
}

// The answer to a write may be lost: the second try finds the record of the first. Another SES id is another call.
func TestMarkSentTwice(t *testing.T) {
	ctx := context.Background()
	f := setup(t)
	if _, err := f.s.Enqueue(ctx, msg(f, "k", 2)); err != nil {
		t.Fatal(err)
	}
	m, err := testdb.ClaimNext(ctx, f.s, 2, f.app.ID)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := f.s.MarkSent(ctx, m.ID, m.ClaimID, "ses-1"); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.s.MarkSent(ctx, m.ID, m.ClaimID, "ses-2"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("another SES id: %v", err)
	}
	var events int
	if err := f.s.Pool().QueryRow(ctx, `SELECT count(*) FROM events WHERE type = 'sent'`).Scan(&events); err != nil || events != 1 {
		t.Fatalf("%d sent events, %v", events, err)
	}
}
