package admin

// Adapted from OpenConsentry's panel (same owner, AGPL-3.0-only).

import (
	"container/list"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// Sign-in limits per window.
const (
	limitPerIP      = 30
	limitPerAccount = 10
	limiterMaxKeys  = 100000
)

// window is a bounded LRU of sliding-window counters. The size cap is enforced
// on every insert in O(1): the least recently used key is evicted.
type window struct {
	max   int
	ll    *list.List // front = most recently used
	items map[string]*list.Element
}

type winEntry struct {
	key  string
	hits []time.Time
}

func newWindow(max int) *window {
	return &window{max: max, ll: list.New(), items: map[string]*list.Element{}}
}

func (w *window) count(key string, cut time.Time) int {
	el, ok := w.items[key]
	if !ok {
		return 0
	}
	e := el.Value.(*winEntry)
	hs := e.hits[:0]
	for _, t := range e.hits {
		if t.After(cut) {
			hs = append(hs, t)
		}
	}
	e.hits = hs
	if len(hs) == 0 {
		w.ll.Remove(el)
		delete(w.items, key)
	}
	return len(hs)
}

func (w *window) add(key string, now time.Time) {
	if el, ok := w.items[key]; ok {
		e := el.Value.(*winEntry)
		e.hits = append(e.hits, now)
		w.ll.MoveToFront(el)
		return
	}
	if w.max > 0 && len(w.items) >= w.max {
		old := w.ll.Back()
		w.ll.Remove(old)
		delete(w.items, old.Value.(*winEntry).key)
	}
	w.items[key] = w.ll.PushFront(&winEntry{key: key, hits: []time.Time{now}})
}

func (w *window) popLast(key string) {
	if el, ok := w.items[key]; ok {
		e := el.Value.(*winEntry)
		if len(e.hits) > 0 {
			e.hits = e.hits[:len(e.hits)-1]
		}
	}
}

func (w *window) forget(key string) {
	if el, ok := w.items[key]; ok {
		w.ll.Remove(el)
		delete(w.items, key)
	}
}

// limiter counts sign-in attempts per client IP and per account.
//
// Memory is bounded and requests are never refused because a table is full:
//   - IP and unknown-email counters live in capped LRUs. Evicting them only
//     forgets attempts against nothing (unknown emails) or one address.
//   - Counters for real accounts are keyed by user id in an uncapped map whose
//     size is bounded by the number of accounts, so no flood can evict them.
//
// Expired entries of the account map are swept at most once a minute.
type limiter struct {
	mu        sync.Mutex
	span      time.Duration
	ips       *window
	unknown   *window
	accounts  *window
	lastSweep time.Time
	now       func() time.Time
}

func newLimiter(span time.Duration) *limiter {
	return &limiter{
		span:     span,
		ips:      newWindow(limiterMaxKeys),
		unknown:  newWindow(limiterMaxKeys),
		accounts: newWindow(0),
		now:      time.Now,
	}
}

func (l *limiter) acct(real bool) *window {
	if real {
		return l.accounts
	}
	return l.unknown
}

// verdict is what take decided about a sign-in attempt.
type verdict int

const (
	allowed     verdict = iota // both counters were under their limits; the attempt is counted against both
	accountFull                // the IP is under its limit (the attempt is counted against it), the account's is full
	refused                    // the IP is over its limit; nothing is counted
)

// take records one attempt from ip against account. A full IP counter refuses the attempt. A full account counter
// alone does not: the caller still checks the password and refuses only a wrong one, so wrong guesses from many
// addresses cannot lock the owner out, while each address stays limited.
func (l *limiter) take(ip, account string, real bool) verdict {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	cut := now.Add(-l.span)
	if now.Sub(l.lastSweep) > time.Minute {
		l.lastSweep = now
		for k := range l.accounts.items {
			l.accounts.count(k, cut)
		}
	}
	if l.ips.count(ip, cut) >= limitPerIP {
		return refused
	}
	l.ips.add(ip, now)
	a := l.acct(real)
	if a.count(account, cut) >= limitPerAccount {
		return accountFull
	}
	a.add(account, now)
	return allowed
}

// succeeded clears the account counter and returns the IP's attempt.
func (l *limiter) succeeded(ip, account string, real bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ips.popLast(ip)
	l.acct(real).forget(account)
}

// limitSearches is how many searches by address (a recipient, a suppressed address) one user may make per window.
const limitSearches = 30

// rateLimit counts events per key in a sliding window.
type rateLimit struct {
	mu   sync.Mutex
	span time.Duration
	max  int
	hits *window
	now  func() time.Time
}

func newRateLimit(span time.Duration, max int) *rateLimit {
	return &rateLimit{span: span, max: max, hits: newWindow(limiterMaxKeys), now: time.Now}
}

// allow counts one event for key unless key is at its limit.
func (l *rateLimit) allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if l.hits.count(key, now.Add(-l.span)) >= l.max {
		return false
	}
	l.hits.add(key, now)
	return true
}

// clientIP is the request's client address: the peer, or with a trusted proxy in front the right-most
// X-Forwarded-For hop that is not a trusted proxy. IPv6 addresses are grouped by /64 (one host cannot mint keys).
func clientIP(r *http.Request, trusted []netip.Prefix) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	peer, err := netip.ParseAddr(host)
	if err != nil {
		return host
	}
	isTrusted := func(a netip.Addr) bool {
		for _, p := range trusted {
			if p.Contains(a.Unmap()) {
				return true
			}
		}
		return false
	}
	client := peer.Unmap()
	if isTrusted(client) {
		hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
		for i := len(hops) - 1; i >= 0; i-- {
			a, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
			if err != nil {
				break
			}
			client = a.Unmap()
			if !isTrusted(client) {
				break
			}
		}
	}
	if client.Is6() {
		p, _ := client.Prefix(64)
		return p.String()
	}
	return client.String()
}
