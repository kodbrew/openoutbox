package admin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kodbrew/openoutbox/internal/dispatch"
	lim "github.com/kodbrew/openoutbox/internal/limiter"
	"github.com/kodbrew/openoutbox/internal/sched"
	"github.com/kodbrew/openoutbox/internal/ses"
	"github.com/kodbrew/openoutbox/internal/store"
	"github.com/kodbrew/openoutbox/internal/testdb"
)

type countSES struct{ n atomic.Int64 }

func (c *countSES) Send(context.Context, ses.Raw) (string, error) { c.n.Add(1); return "id", nil }

// The database never answers the panel's read of the daily use, and the browser waits: the sender goes on.
func TestUnansweredPanelDoesNotStopTheQueue(t *testing.T) {
	e := newEnv(t)
	s := e.login("view@example.org")
	ctx, cancel := context.WithCancel(testdb.Drop(context.Background()))
	pool, hit := testdb.Unanswered(t, e.st.Pool(), "relay_reports")
	st := store.New(pool, []byte("test-pepper-test-pepper-test-pep"))
	e.srv.Store, e.srv.Control.Store = st, st
	app, err := st.AppBySlug(ctx, "acme")
	if err != nil {
		t.Fatal(err)
	}
	for i := range 20 {
		if _, err := st.Enqueue(ctx, store.NewMessage{AppID: app.ID, ForAppID: app.ID, TokenID: "t", Mode: "live", IdempotencyKey: string(rune('a' + i)), RequestHash: []byte{0},
			Priority: 1, FromAddr: "a@acme.example", Recipients: []string{"r@example.com"}, Subject: "critical", Text: "t"}); err != nil {
			t.Fatal(err)
		}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ctx.Err() == nil { // the page asks again
			r := httptest.NewRequest("GET", origin+"/admin/api/sending", nil).WithContext(ctx)
			r.AddCookie(&http.Cookie{Name: "__Host-oob_admin", Value: s.cookie})
			w := httptest.NewRecorder()
			e.mux.ServeHTTP(w, r)
			if w.Code < 500 {
				t.Errorf("without an answer of the database: %d %s", w.Code, w.Body)
			}
		}
	}()
	t.Cleanup(func() { cancel(); <-done })
	<-hit

	sent := &countSES{}
	d := dispatch.New(dispatch.Config{Holder: "test", Poll: 10 * time.Millisecond}, st, lim.New(lim.Config{MaxRate: 1000}, time.Now()),
		sched.New(sched.Config{Starve: time.Hour}), sent, discard())
	rctx, stop := context.WithCancel(context.Background())
	ended := make(chan struct{})
	go func() { defer close(ended); _ = d.Run(rctx) }()
	t.Cleanup(func() { stop(); <-ended })
	for end := time.Now().Add(4 * time.Second); sent.n.Load() < 20; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("%d of 20 sent", sent.n.Load())
		}
	}
	select {
	case <-hit: // the request ended by itself, and the next one gets no answer either
	case <-time.After(20 * time.Second):
		t.Error("the request still waits for its first read")
	}
}
