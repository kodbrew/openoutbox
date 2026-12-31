package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kodbrew/openoutbox/internal/db"
	"github.com/kodbrew/openoutbox/internal/store"
)

// headsBySort is what Heads was before each head was looked up on its own: it reads and sorts the whole queue.
const headsBySort = `SELECT DISTINCT ON (m.priority, m.for_app_id) m.id, m.recipient_count, m.priority, m.for_app_id, a.slug, m.created_at
	FROM messages m JOIN apps a ON a.id = m.for_app_id
	WHERE m.status = 'queued' AND m.next_attempt_at <= now() AND m.recipient_count <= $1::int AND m.id <> ALL(coalesce($2::uuid[], '{}'))
		AND (m.priority = 1 OR NOT a.reputation_paused)
	ORDER BY m.priority, m.for_app_id, m.created_at, m.id`

// plant inserts n messages of random applications, with the columns given as SQL over g, the message's number.
func plant(t *testing.T, pool *pgxpool.Pool, n int, status, priority, columns, values string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `INSERT INTO messages (id, app_id, for_app_id, token_id, mode, idempotency_key, request_hash,
			from_addr, recipients, recipient_domain, status, priority`+columns+`)
		SELECT gen_random_uuid(), a.id, a.id, 't', 'live', gen_random_uuid()::text, '', 'a@acme.example', '{r@example.com}', 'example.com', `+
		status+`, `+priority+values+`
		FROM (SELECT g, 1 + g % (SELECT count(*) FROM apps) AS app FROM generate_series(1, $1::int) g) g
		JOIN (SELECT id, row_number() OVER (ORDER BY slug) AS n FROM apps) a ON a.n = g.app`, n); err != nil {
		t.Fatal(err)
	}
}

// Heads gives the same messages in the same order as the query that sorted the whole queue, on random queues.
func TestHeadsEqualsSortingTheQueue(t *testing.T) {
	ctx := context.Background()
	f := setup(t)
	pool := f.s.Pool()
	for i := range 6 {
		if _, err := f.s.CreateApp(ctx, store.App{Slug: fmt.Sprintf("app%d", i), Name: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	found := 0
	for round := range 150 {
		if _, err := pool.Exec(ctx, `TRUNCATE messages CASCADE`); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `UPDATE apps SET reputation_paused = random() < 0.3`); err != nil {
			t.Fatal(err)
		}
		// Few distinct times, so that the id decides often; one message in three waits for a retry.
		plant(t, pool, rand.IntN(120), `(ARRAY['queued','queued','queued','queued','sending','sent','failed'])[1 + floor(random() * 7)::int]`,
			`1 + floor(random() * 3)::int`, `, recipient_count, created_at, next_attempt_at, attempts`,
			`, 1 + floor(random() * 50)::int, now() - floor(random() * 5) * interval '1 minute',
			now() + CASE WHEN random() < 0.33 THEN interval '1 hour' ELSE -random() * interval '1 hour' END, floor(random() * 3)::int`)
		if round%2 == 0 {
			if _, err := pool.Exec(ctx, `ANALYZE messages`); err != nil {
				t.Fatal(err)
			}
		}
		room := []int{store.AnySize, 50, 25, 5, 1}[rand.IntN(5)]
		var skip []uuid.UUID
		for range 4 { // leaving out the heads found so far brings the ones behind them
			rows, err := pool.Query(ctx, headsBySort, room, skip)
			if err != nil {
				t.Fatal(err)
			}
			want, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (h store.Head, err error) {
				err = r.Scan(&h.ID, &h.Recipients, &h.Priority, &h.AppID, &h.AppSlug, &h.Oldest)
				return h, err
			})
			if err != nil {
				t.Fatal(err)
			}
			got, err := f.s.Heads(ctx, room, skip...)
			if err != nil {
				t.Fatal(err)
			}
			if len(got)+len(want) > 0 && !reflect.DeepEqual(got, want) {
				t.Fatalf("round %d, room %d, %d left out:\n got %+v\nwant %+v", round, room, len(skip), got, want)
			}
			var one []store.Head
			for _, h := range want {
				if h.Priority == 2 {
					one = append(one, h)
				}
				if rand.IntN(2) == 0 {
					skip = append(skip, h.ID)
				}
			}
			if got, err := f.s.HeadsOf(ctx, []int{2}, room, skip[:len(skip):len(skip)]...); err != nil {
				t.Fatal(err)
			} else if len(skip) == 0 && len(got)+len(one) > 0 && !reflect.DeepEqual(got, one) {
				t.Fatalf("one class: got %+v, want %+v", got, one)
			}
			found += len(want)
		}
	}
	if found < 1000 {
		t.Fatalf("only %d heads compared", found)
	}
}

// caught keeps the statements a store runs.
type caught struct{ q []pgx.TraceQueryStartData }

func (c *caught) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	c.q = append(c.q, q)
	return ctx
}
func (*caught) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

type planNode struct {
	Relation string  `json:"Relation Name"`
	Rows     float64 `json:"Actual Rows"`
	Removed  float64 `json:"Rows Removed by Filter"`
	Recheck  float64 `json:"Rows Removed by Index Recheck"`
	Loops    float64 `json:"Actual Loops"`
	Plans    []planNode
}

func (p planNode) read() float64 {
	n := 0.0
	if p.Relation == "messages" {
		n = (p.Rows + p.Removed + p.Recheck) * p.Loops
	}
	for _, c := range p.Plans {
		n += c.read()
	}
	return n
}

// rowsRead is how many rows of messages the database reads for one call.
func rowsRead(t *testing.T, f fixture, call func(*store.Store) error) float64 {
	t.Helper()
	ctx := context.Background()
	c := &caught{}
	pool, err := db.Open(ctx, f.s.Pool().Config().ConnString(), db.WithTracer(c))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	s := store.New(pool, pepper)
	c.q = nil
	if err := call(s); err != nil {
		t.Fatal(err)
	}
	total := 0.0
	for _, q := range c.q {
		if !strings.Contains(q.SQL, "messages") {
			continue
		}
		tx, err := f.s.Pool().Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var out []byte
		err = tx.QueryRow(ctx, `EXPLAIN (ANALYZE, FORMAT JSON) `+q.SQL, q.Args...).Scan(&out)
		_ = tx.Rollback(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var plans []struct{ Plan planNode }
		if err := json.Unmarshal(out, &plans); err != nil {
			t.Fatal(err)
		}
		total += plans[0].Plan.read()
	}
	return total
}

// What the sender reads for each message does not grow with the queue or with the mail that is already sent, whether the
// database has statistics of the tables or not.
func TestSenderReadsLittle(t *testing.T) {
	ctx := context.Background()
	f := setup(t)
	pool := f.s.Pool()
	const n = 30000
	plant(t, pool, n, `'queued'`, `3`, `, recipient_count, created_at, next_attempt_at`, `, 1, now() - g.g * interval '1 second', now() - interval '1 minute'`)
	plant(t, pool, n, `'delivered'`, `2`, `, recipient_count, sent_at, created_at`, `, 1, now() - g.g * interval '2 seconds', now() - g.g * interval '2 seconds'`)
	if _, err := f.s.Enqueue(ctx, msg(f, "critical", 1)); err != nil {
		t.Fatal(err)
	}
	var id uuid.UUID
	for _, statistics := range []bool{false, true} {
		id = uuid.Nil // the message of the round before is claimed already
		if statistics {
			if _, err := pool.Exec(ctx, `ANALYZE`); err != nil {
				t.Fatal(err)
			}
		}
		now := time.Now()
		for name, c := range map[string]struct {
			call func(*store.Store) error
			most float64
		}{
			"heads": {func(s *store.Store) error {
				h, err := s.Heads(ctx, store.AnySize)
				if len(h) != 3 || h[0].Priority != 1 {
					return fmt.Errorf("heads = %+v", h)
				}
				id = h[1].ID
				return err
			}, 10},
			"claim":            {func(s *store.Store) error { _, err := s.Claim(ctx, id, uuid.New()); return err }, 10},
			"sweep":            {func(s *store.Store) error { _, err := s.SweepStuck(ctx, 5*time.Minute); return err }, 10},
			"oldest age":       {func(s *store.Store) error { _, err := s.OldestDue(ctx, 3); return err }, 100},
			"daily use, first": {func(s *store.Store) error { _, err := s.SentUsage(ctx, now); return err }, 2 * n},
		} {
			if name == "claim" && id == uuid.Nil {
				h, err := f.s.Heads(ctx, store.AnySize)
				if err != nil {
					t.Fatal(err)
				}
				id = h[1].ID
			}
			if got := rowsRead(t, f, c.call); got > c.most {
				t.Errorf("%s, statistics %v: %.0f rows read, want at most %.0f", name, statistics, got, c.most)
			} else {
				t.Logf("%s, statistics %v: %.0f rows read", name, statistics, got)
			}
		}
		// Once the day is known, only its two ends are read.
		first := rowsRead(t, f, func(s *store.Store) error { _, err := s.SentUsage(ctx, now); return err })
		second := rowsRead(t, f, func(s *store.Store) error {
			for range 2 {
				if _, err := s.SentUsage(ctx, now); err != nil {
					return err
				}
			}
			return nil
		}) - first
		if first < n || second > 60 {
			t.Errorf("daily use, statistics %v: %.0f rows read at first, then %.0f", statistics, first, second)
		}
	}
}

// The daily use, kept in pieces, is what one sum over the last 24 hours gives, while the window moves and mail goes out.
func TestSentUsageEqualsOneSum(t *testing.T) {
	ctx := context.Background()
	f := setup(t)
	pool := f.s.Pool()
	sent := func(n int, at string) {
		plant(t, pool, n, `'sent'`, `1 + floor(random() * 3)::int`, `, kind, recipient_count, sent_at`,
			`, CASE WHEN random() < 0.3 THEN 'relay' ELSE 'app' END, 1 + floor(random() * 50)::int, `+at)
	}
	sent(5000, `date_trunc('second', now()) - random() * interval '26 hours'`)
	sent(500, `date_trunc('second', now()) - floor(random() * 90000) * interval '1 second'`)
	// Close enough together that some lie in each piece of the window, also in the few seconds before its first whole chunk.
	if _, err := pool.Exec(ctx, `INSERT INTO relay_reports (recipients, sent_at) SELECT 1, now() - g * interval '1.3 seconds' FROM generate_series(1, 72000) g`); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Microsecond)
	for i := range 60 {
		var want store.Usage
		var app, relay *time.Time
		if err := pool.QueryRow(ctx, `SELECT coalesce(sum(n) FILTER (WHERE kind = 'app'), 0), min(sent_at) FILTER (WHERE kind = 'app'),
				coalesce(sum(n) FILTER (WHERE kind = 'relay'), 0), min(sent_at) FILTER (WHERE kind = 'relay'),
				coalesce(sum(n) FILTER (WHERE kind = 'app' AND priority = 3), 0)
			FROM (SELECT kind, priority, recipient_count AS n, sent_at FROM messages WHERE sent_at > $1::timestamptz - interval '24 hours'
				UNION ALL SELECT 'relay', 0, recipients, sent_at FROM relay_reports WHERE sent_at > $1::timestamptz - interval '24 hours') m`, now).
			Scan(&want.App, &app, &want.Relay, &relay, &want.Bulk); err != nil {
			t.Fatal(err)
		}
		if app != nil {
			want.AppFrees = app.Add(24 * time.Hour)
		}
		if relay != nil {
			want.RelayFrees = relay.Add(24 * time.Hour)
		}
		got, err := f.s.SentUsage(ctx, now)
		if err != nil || got.App != want.App || got.Bulk != want.Bulk || got.Relay != want.Relay ||
			!got.AppFrees.Equal(want.AppFrees) || !got.RelayFrees.Equal(want.RelayFrees) {
			t.Fatalf("call %d at %s:\n got %+v, %v\nwant %+v", i, now, got, err, want)
		}
		sent(rand.IntN(4), `now()`)
		if err := f.s.ReportSent(ctx, 1); err != nil {
			t.Fatal(err)
		}
		switch i % 10 {
		case 8: // another caller read its clock a little earlier
			now = now.Add(-3 * time.Second)
		case 9:
			now = now.Add(4 * time.Hour)
		default:
			now = now.Add(time.Duration(rand.Int64N(int64(20 * time.Second)))).Truncate(time.Microsecond)
		}
	}
}

// Reading the day takes longer than the caller waits: what was read stays, so a later call gets to the end.
func TestSentUsageGoesOnWhereItStopped(t *testing.T) {
	f := setup(t)
	pool := f.s.Pool()
	plant(t, pool, 40000, `'sent'`, `2`, `, recipient_count, sent_at`, `, 1, now() - g.g * interval '2 seconds'`)
	now, limit := time.Now(), 500*time.Microsecond
	for calls := 1; ; calls++ {
		ctx, cancel := context.WithTimeout(context.Background(), limit)
		u, err := f.s.SentUsage(ctx, now)
		cancel()
		if err == nil {
			if u.App != 40000 {
				t.Fatalf("%d counted", u.App)
			}
			t.Logf("done at call %d", calls)
			if calls == 1 {
				t.Fatal("the first call was not cut short")
			}
			return
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
		if limit = limit * 11 / 10; limit > time.Second { // a call that reads a small piece must fit in
			t.Fatal("no end")
		}
	}
}

// clockStore is a store whose database clock, now(), is the real one moved by what set was called with last.
func clockStore(t *testing.T, f fixture) (s *store.Store, set func(offset string)) {
	t.Helper()
	ctx := context.Background()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := f.s.Pool().Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE SCHEMA clock; CREATE TABLE clock.moved AS SELECT interval '0' AS by`)
	exec(`CREATE FUNCTION clock.now() RETURNS timestamptz LANGUAGE sql STABLE AS 'SELECT pg_catalog.now() + (SELECT by FROM clock.moved)'`)
	pool, err := db.Open(ctx, f.s.Pool().Config().ConnString(), db.WithMaxConns(4), func(c *pgxpool.Config) {
		c.ConnConfig.RuntimeParams["search_path"] = "clock, pg_catalog, public"
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return store.New(pool, pepper), func(offset string) { exec(`UPDATE clock.moved SET by = $1::text::interval`, offset) }
}

func counted(t *testing.T, s *store.Store, now time.Time, want int) {
	t.Helper()
	if u, err := s.SentUsage(context.Background(), now); err != nil || u.Total() != want {
		t.Fatalf("daily use = %+v, %v, want %d", u, err, want)
	}
}

// A message is recorded as sent at the time its write began. One that is committed 25 seconds later counts, also for a
// replica that read the daily use meanwhile.
func TestSentUsageCountsALateRecord(t *testing.T) {
	ctx := context.Background()
	f := setup(t)
	s, clock := clockStore(t, f)
	start := time.Now()
	counted(t, s, start, 0)
	tx, err := s.Pool().Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, `INSERT INTO relay_reports (recipients, sent_at) VALUES (1, now())`); err != nil {
		t.Fatal(err)
	}
	clock("25 seconds")
	counted(t, s, start.Add(25*time.Second), 0)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	counted(t, s, start.Add(26*time.Second), 1)
	clock("2 minutes")
	counted(t, s, start.Add(2*time.Minute), 1)
}

// The database's clock is set back, by its time server or because another server took over: what is sent from then on
// counts at once, and what was sent before still does.
func TestSentUsageAfterTheClockWasSetBack(t *testing.T) {
	ctx := context.Background()
	for _, back := range []string{"-10 minutes", "-3 hours"} {
		t.Run(back, func(t *testing.T) {
			f := setup(t)
			s, clock := clockStore(t, f)
			send := func() {
				t.Helper()
				if _, err := s.Pool().Exec(ctx, `INSERT INTO relay_reports (recipients, sent_at) VALUES (1, now())`); err != nil {
					t.Fatal(err)
				}
			}
			send()
			clock("2 minutes") // the first message is in the known past
			now := time.Now().Add(2 * time.Minute)
			counted(t, s, now, 1)
			counted(t, s, now, 1)
			clock(back)
			send()
			counted(t, s, now, 2)
			send()
			counted(t, s, now.Add(time.Second), 3)
			clock("3 minutes")
			send()
			counted(t, s, now.Add(time.Minute), 4)
		})
	}
}
