package admin

import (
	"context"
	"fmt"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/kodbrew/openoutbox/internal/store"
)

// reserveEnv is the panel with a second application, beta, next to acme.
func reserveEnv(t *testing.T) (*tenv, session) {
	t.Helper()
	e := newEnv(t)
	s := e.login("root@example.org")
	if w := e.do(s, "POST", "/admin/api/apps", map[string]any{"slug": "beta", "name": "Beta"}); w.Code != 201 {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	return e, s
}

// Two applications reserving one address at the same time: exactly one wins, the other gets reserved_by_other and the
// address stays the winner's.
func TestConcurrentReserve(t *testing.T) {
	e, s := reserveEnv(t)
	for i := range 20 {
		addr := fmt.Sprintf("race%d@acme.example", i)
		start := make(chan struct{})
		res := map[string]*httptest.ResponseRecorder{}
		var mu sync.Mutex
		var wg sync.WaitGroup
		for _, app := range []string{"acme", "beta"} {
			wg.Go(func() {
				<-start
				w := e.do(s, "POST", "/admin/api/apps/"+app+"/reserved", map[string]any{"address": addr})
				mu.Lock()
				res[app] = w
				mu.Unlock()
			})
		}
		close(start)
		wg.Wait()
		var winner string
		for app, w := range res {
			switch {
			case w.Code == 200 && winner == "":
				winner = app
			case w.Code == 409 && errCode(t, w) == "reserved_by_other":
			default:
				t.Fatalf("%s: %s: %d %s", addr, app, w.Code, w.Body)
			}
		}
		if winner == "" {
			t.Fatalf("%s: nobody won", addr)
		}
		if owner, err := e.st.ReservedOwner(context.Background(), addr); err != nil || owner != winner {
			t.Fatalf("%s: owner %q (%v), want %s", addr, owner, err, winner)
		}
	}
}

// holdReservation reserves addr for acme in a transaction that stays open until the returned function is called,
// and returns once the reservation is written (uncommitted).
func holdReservation(t *testing.T, e *tenv, addr string) (commit func()) {
	t.Helper()
	ctx := context.Background()
	acme, err := e.st.AppBySlug(ctx, "acme")
	if err != nil {
		t.Fatal(err)
	}
	written, release, done := make(chan error, 1), make(chan struct{}), make(chan error, 1)
	go func() {
		done <- e.st.InTx(ctx, func(tx *store.Store) error {
			owner, err := tx.ClaimSender(ctx, acme.ID, addr)
			if err == nil && owner != "" {
				err = fmt.Errorf("already reserved for %s", owner)
			}
			written <- err
			<-release
			return err
		})
	}()
	if err := <-written; err != nil {
		t.Fatal(err)
	}
	return func() {
		close(release)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}

// afterCommit runs req while acme's reservation of addr is uncommitted, checks that it waits for it, commits it and
// returns req's answer.
func afterCommit(t *testing.T, e *tenv, addr string, req func() *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	t.Helper()
	commit := holdReservation(t, e, addr)
	answer := make(chan *httptest.ResponseRecorder, 1)
	go func() { answer <- req() }()
	select {
	case w := <-answer:
		commit()
		t.Fatalf("answered before the reservation committed: %d %s", w.Code, w.Body)
	case <-time.After(300 * time.Millisecond):
	}
	commit()
	return <-answer
}

// A reserve waits for a concurrent one and then sees it, instead of taking the address over.
func TestReserveWaitsForAConcurrentReserve(t *testing.T) {
	e, s := reserveEnv(t)
	w := afterCommit(t, e, "held@acme.example", func() *httptest.ResponseRecorder {
		return e.do(s, "POST", "/admin/api/apps/beta/reserved", map[string]any{"address": "held@acme.example"})
	})
	if w.Code != 409 || errCode(t, w) != "reserved_by_other" {
		t.Fatalf("reserve during another's: %d %s", w.Code, w.Body)
	}
	if owner, err := e.st.ReservedOwner(context.Background(), "held@acme.example"); err != nil || owner != "acme" {
		t.Fatalf("owner %q (%v)", owner, err)
	}
}

// An exact rule waits for a concurrent reservation of its address and is then refused (sender_reserved), instead of
// passing its check before the reservation commits.
func TestExactRuleWaitsForAConcurrentReserve(t *testing.T) {
	e, s := reserveEnv(t)
	w := afterCommit(t, e, "held@acme.example", func() *httptest.ResponseRecorder {
		return e.do(s, "POST", "/admin/api/apps/beta/rules", map[string]any{"rule": "held@acme.example"})
	})
	if w.Code != 409 || errCode(t, w) != "sender_reserved" {
		t.Fatalf("exact rule during a reservation: %d %s", w.Code, w.Body)
	}
	beta, err := e.st.AppInfoBySlug(context.Background(), "beta")
	if err != nil || len(beta.Rules) != 0 {
		t.Fatalf("beta rules = %v (%v)", beta.Rules, err)
	}
}

// An exact rule and a reservation of its address racing: whichever goes first, the outcome is one of the two orders
// (rule then reservation: both pass and the view lists the overlap; reservation then rule: the rule is refused).
func TestConcurrentExactRuleAndReserve(t *testing.T) {
	e, s := reserveEnv(t)
	ctx := context.Background()
	for i := range 20 {
		addr := fmt.Sprintf("both%d@acme.example", i)
		start := make(chan struct{})
		var rule, reserve *httptest.ResponseRecorder
		var wg sync.WaitGroup
		wg.Go(func() {
			<-start
			rule = e.do(s, "POST", "/admin/api/apps/beta/rules", map[string]any{"rule": addr})
		})
		wg.Go(func() {
			<-start
			reserve = e.do(s, "POST", "/admin/api/apps/acme/reserved", map[string]any{"address": addr})
		})
		close(start)
		wg.Wait()
		if reserve.Code != 200 {
			t.Fatalf("%s: reserve %d %s", addr, reserve.Code, reserve.Body)
		}
		beta, err := e.st.AppInfoBySlug(ctx, "beta")
		if err != nil {
			t.Fatal(err)
		}
		has := false
		for _, r := range beta.Rules {
			has = has || r == addr
		}
		switch {
		case rule.Code == 200 && has:
		case rule.Code == 409 && errCode(t, rule) == "sender_reserved" && !has:
		default:
			t.Fatalf("%s: rule %d %s, rule stored %v", addr, rule.Code, rule.Body, has)
		}
	}
}
