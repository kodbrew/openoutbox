package testdb

import (
	"context"
	"net"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kodbrew/openoutbox/internal/db"
)

// Unanswered opens another pool on the database of pool. A query that contains part and runs with a context from Drop
// gets no answer there, and no error: its connection is lost and nobody is told. hit gets a value for each of them.
func Unanswered(t testing.TB, pool *pgxpool.Pool, part string) (lossy *pgxpool.Pool, hit <-chan struct{}) {
	t.Helper()
	tr := &dropper{part: part, hit: make(chan struct{}, 100)}
	// Each lost connection keeps its place in the pool for 15 seconds more.
	lossy, err := db.Open(context.Background(), pool.Config().ConnString(), db.WithMaxConns(10), db.WithTracer(tr), func(c *pgxpool.Config) {
		dial := c.ConnConfig.DialFunc
		c.ConnConfig.DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, err := dial(ctx, network, addr)
			return &lossyConn{Conn: conn}, err
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { go lossy.Close() }) // a lost connection takes 15 seconds, or until New drops the database
	return lossy, tr.hit
}

type dropKey struct{}

// Drop marks the caller whose queries get no answer.
func Drop(ctx context.Context) context.Context { return context.WithValue(ctx, dropKey{}, true) }

type dropper struct {
	part string
	hit  chan struct{}
}

func (d *dropper) TraceQueryStart(ctx context.Context, c *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	if ctx.Value(dropKey{}) != nil && strings.Contains(q.SQL, d.part) {
		c.PgConn().Conn().(*lossyConn).lost.Store(true)
		d.hit <- struct{}{}
	}
	return ctx
}

func (*dropper) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// lossyConn takes what is written and, once lost, sends none of it: the server never answers.
type lossyConn struct {
	net.Conn
	lost atomic.Bool
}

func (c *lossyConn) Write(p []byte) (int, error) {
	if c.lost.Load() {
		return len(p), nil
	}
	return c.Conn.Write(p)
}
