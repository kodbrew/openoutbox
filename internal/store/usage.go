package store

import (
	"context"
	"math"
	"slices"
	"time"
)

// Usage is what was handed to SES in a rolling 24 hours, in recipients, and when the oldest message of each kind leaves
// the window (zero when none).
type Usage struct {
	App, Relay           int
	Bulk                 int // the queue's BULK mail, a part of App
	AppFrees, RelayFrees time.Time
}

// Total is both kinds together: what SES counts.
func (u Usage) Total() int { return u.App + u.Relay }

// Frees is when the oldest message of either kind leaves the window.
func (u Usage) Frees() time.Time {
	if u.AppFrees.IsZero() || (!u.RelayFrees.IsZero() && u.RelayFrees.Before(u.AppFrees)) {
		return u.RelayFrees
	}
	return u.AppFrees
}

const (
	usageWindow = 24 * time.Hour
	usageChunk  = 10 * time.Second
	// usageSettle: sent_at is when the write began. By then a write is committed or was given up, and a chunk of time that
	// lies this far back does not change any more.
	usageSettle = 30 * time.Second
	// usageSpan is how much is read at once while the past is not known yet (halved when it takes too long).
	usageSpan = time.Hour
	// usageKeep: chunks stay this long past the window, for a caller whose clock reading is a little older.
	usageKeep = time.Minute
)

// usageCache keeps the sums of the past, in chunks of time that do not change any more, so that a day with a million
// messages is read once and not for every message. What was read stays also when a call runs out of time in the middle.
type usageCache struct {
	turn   chan struct{} // capacity 1: held while reading
	from   int64         // the number (time / usageChunk) of chunks[0]
	chunks []usageSum    // without gaps
	span   time.Duration
}

type usageSum struct {
	app, bulk, relay int
	appAt, relayAt   time.Time // the first message of each kind; zero: none
}

func newUsageCache() *usageCache { return &usageCache{turn: make(chan struct{}, 1), span: usageSpan} }

func (a usageSum) plus(b usageSum) usageSum {
	first := func(a, b time.Time) time.Time {
		if a.IsZero() || (!b.IsZero() && b.Before(a)) {
			return b
		}
		return a
	}
	return usageSum{a.app + b.app, a.bulk + b.bulk, a.relay + b.relay, first(a.appAt, b.appAt), first(a.relayAt, b.relayAt)}
}

func chunkOf(t time.Time) int64    { return t.Unix() / int64(usageChunk/time.Second) }
func chunkStart(n int64) time.Time { return time.Unix(n*int64(usageChunk/time.Second), 0) }

// SentUsage counts the recipients handed to SES in the 24 hours before now, by kind. The relay's bounce reports are relay
// mail. Only the last seconds, and the first ones of the window, are read from the database each time.
func (s *Store) SentUsage(ctx context.Context, now time.Time) (Usage, error) {
	c := s.usage
	select {
	case c.turn <- struct{}{}:
		defer func() { <-c.turn }()
	case <-ctx.Done():
		return Usage{}, ctx.Err()
	}
	begin := now.Add(-usageWindow)
	first := chunkOf(begin) + 1 // the first chunk that is in the window as a whole
	if first < c.from || first > c.end() {
		c.from, c.chunks = first, nil
	} else if old := first - int64(usageKeep/usageChunk) - c.from; old > 0 {
		c.chunks = slices.Delete(c.chunks, 0, int(old))
		c.from += old
	}
	// The past that is not known yet, piece by piece.
	for chunkStart(c.end()).Before(now.Add(-c.span)) {
		to := c.end() + int64(c.span/usageChunk)
		sums, settled, err := s.sentChunks(ctx, begin, first, c.end(), to)
		if err != nil {
			c.span = max(usageChunk, c.span/2)
			return Usage{}, err
		}
		c.span = min(usageSpan, 2*c.span)
		if to = min(to, settled); to <= c.end() {
			break // the database's clock is behind
		}
		c.add(sums, to)
	}
	sums, settled, err := s.sentChunks(ctx, begin, first, c.end(), math.MaxInt64)
	if err != nil {
		c.span = max(usageChunk, c.span/2)
		return Usage{}, err
	}
	var sum usageSum
	for _, v := range sums {
		sum = sum.plus(v)
	}
	for _, v := range c.chunks[first-c.from:] {
		sum = sum.plus(v)
	}
	c.add(sums, settled)
	u := Usage{App: sum.app, Bulk: sum.bulk, Relay: sum.relay}
	if !sum.appAt.IsZero() {
		u.AppFrees = sum.appAt.Add(usageWindow)
	}
	if !sum.relayAt.IsZero() {
		u.RelayFrees = sum.relayAt.Add(usageWindow)
	}
	return u, nil
}

// end is the number of the first chunk that is not known.
func (c *usageCache) end() int64 { return c.from + int64(len(c.chunks)) }

// add keeps the sums of the chunks before to.
func (c *usageCache) add(sums map[int64]usageSum, to int64) {
	for n := c.end(); n < to; n++ {
		c.chunks = append(c.chunks, sums[n])
	}
}

// sentChunks sums what was sent in the chunks from up to to, and in the piece of the window before its first whole chunk.
// settled is the first chunk that may still change, by the database's clock, which also gives sent_at.
func (s *Store) sentChunks(ctx context.Context, begin time.Time, first, from, to int64) (sums map[int64]usageSum, settled int64, err error) {
	var until *time.Time
	if to != math.MaxInt64 {
		t := chunkStart(to)
		until = &t
	}
	rows, err := s.db.Query(ctx, `SELECT t.now, m.chunk, m.app, m.bulk, m.relay, m.app_at, m.relay_at FROM (SELECT now()) t(now) LEFT JOIN (
			SELECT floor(extract(epoch FROM sent_at) / $5::int)::bigint AS chunk, coalesce(sum(n) FILTER (WHERE kind = 'app'), 0) AS app,
				coalesce(sum(n) FILTER (WHERE kind = 'app' AND priority = 3), 0) AS bulk, coalesce(sum(n) FILTER (WHERE kind = 'relay'), 0) AS relay,
				min(sent_at) FILTER (WHERE kind = 'app') AS app_at, min(sent_at) FILTER (WHERE kind = 'relay') AS relay_at
			FROM (SELECT kind, priority, recipient_count AS n, sent_at FROM messages WHERE sent_at > $1 AND sent_at < $2
				UNION ALL SELECT kind, priority, recipient_count, sent_at FROM messages WHERE sent_at >= $3 AND sent_at < coalesce($4, 'infinity'::timestamptz)
				UNION ALL SELECT 'relay', 0, recipients, sent_at FROM relay_reports
					WHERE sent_at > $1 AND sent_at < $2 OR sent_at >= $3 AND sent_at < coalesce($4, 'infinity'::timestamptz)) x
			GROUP BY 1) m ON true`, begin, chunkStart(first), chunkStart(from), until, int(usageChunk/time.Second))
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	sums = map[int64]usageSum{}
	for rows.Next() {
		var at time.Time
		var chunk *int64
		var app, bulk, relay *int
		var appAt, relayAt *time.Time
		if err := rows.Scan(&at, &chunk, &app, &bulk, &relay, &appAt, &relayAt); err != nil {
			return nil, 0, err
		}
		settled = chunkOf(at.Add(-usageSettle))
		if chunk == nil { // nothing was sent
			continue
		}
		v := usageSum{app: *app, bulk: *bulk, relay: *relay}
		if appAt != nil {
			v.appAt = *appAt
		}
		if relayAt != nil {
			v.relayAt = *relayAt
		}
		sums[*chunk] = v
	}
	return sums, settled, rows.Err()
}
