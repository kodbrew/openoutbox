package admin

import (
	"fmt"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"
)

func TestLimiterSameForKnownAndUnknown(t *testing.T) {
	l := newLimiter(10 * time.Minute)
	for _, real := range []bool{true, false} {
		n := 0
		for i := range 20 {
			if l.take(fmt.Sprintf("ip%d-%v", i, real), "acct", real) == allowed {
				n++
			}
		}
		if n != limitPerAccount {
			t.Fatalf("real=%v allowed %d, want %d", real, n, limitPerAccount)
		}
	}
}

func TestLimiterFloodCannotResetAccount(t *testing.T) {
	l := newLimiter(10 * time.Minute)
	for i := range limitPerAccount {
		if l.take(fmt.Sprintf("a%d", i), "user:victim", true) != allowed {
			t.Fatal("early refusal")
		}
	}
	for i := range limiterMaxKeys + 50 {
		l.take(fmt.Sprintf("flood%d", i), fmt.Sprintf("email:x%d", i), false)
	}
	if len(l.ips.items) > limiterMaxKeys || len(l.unknown.items) > limiterMaxKeys {
		t.Fatalf("cap exceeded: %d %d", len(l.ips.items), len(l.unknown.items))
	}
	if l.take("fresh", "user:victim", true) != accountFull {
		t.Fatal("victim counter was reset by the flood")
	}
}

func TestLimiterWindowExpires(t *testing.T) {
	l := newLimiter(time.Minute)
	now := time.Now()
	l.now = func() time.Time { return now }
	for range limitPerIP {
		l.take("ip", fmt.Sprint(now.UnixNano()), false)
		now = now.Add(time.Millisecond)
	}
	if l.take("ip", "other", false) != refused {
		t.Fatal("ip limit not applied")
	}
	now = now.Add(2 * time.Minute)
	if l.take("ip", "other", false) != allowed {
		t.Fatal("window did not expire")
	}
}

// A full account counter alone does not refuse: the attempt is counted against the IP and the caller checks the
// password. A full IP counter refuses whatever the account.
func TestLimiterAccountFullStillCountsIP(t *testing.T) {
	l := newLimiter(10 * time.Minute)
	for i := range limitPerAccount {
		l.take(fmt.Sprint("a", i), "user:x", true)
	}
	for range limitPerIP {
		if v := l.take("guesser", "user:x", true); v != accountFull {
			t.Fatalf("verdict %v, want accountFull", v)
		}
	}
	if v := l.take("guesser", "user:x", true); v != refused {
		t.Fatalf("verdict %v after the IP limit, want refused", v)
	}
}

func TestClientIP(t *testing.T) {
	proxy := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	for _, c := range []struct {
		remote, xff string
		trusted     []netip.Prefix
		want        string
	}{
		{"203.0.113.9:1234", "198.51.100.1", nil, "203.0.113.9"},           // untrusted peer: XFF ignored
		{"10.0.0.2:1234", "198.51.100.1, 10.0.0.3", proxy, "198.51.100.1"}, // right-most untrusted hop
		{"10.0.0.2:1234", "", proxy, "10.0.0.2"},
		{"[2001:db8::1]:443", "", nil, "2001:db8::/64"},
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = c.remote
		if c.xff != "" {
			r.Header.Set("X-Forwarded-For", c.xff)
		}
		if got := clientIP(r, c.trusted); got != c.want {
			t.Errorf("clientIP(%s, %q) = %q, want %q", c.remote, c.xff, got, c.want)
		}
	}
}
