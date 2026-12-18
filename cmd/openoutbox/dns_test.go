package main

import (
	"net"
	"strings"
	"testing"

	"github.com/kodbrew/openoutbox/internal/domains"
)

// Without OPENOUTBOX_DNS_DOH_URL the domain checks use the system resolver, as before.
func TestDNSResolverDefaultsToTheSystemResolver(t *testing.T) {
	for _, v := range []string{"OPENOUTBOX_DNS_DOH_URL", "OPENOUTBOX_DNS_DOH_URL_FILE", "KBMAIL_DNS_DOH_URL", "KBMAIL_DNS_DOH_URL_FILE"} {
		t.Setenv(v, "")
	}
	res, err := dnsResolver(cmdLogger())
	if err != nil || res != domains.Resolver(net.DefaultResolver) {
		t.Fatalf("dnsResolver = %T, %v", res, err)
	}
}

func TestDNSResolverWithDoHURL(t *testing.T) {
	t.Setenv("OPENOUTBOX_DNS_DOH_URL", "https://cloudflare-dns.com/dns-query")
	res, err := dnsResolver(cmdLogger())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := res.(*domains.DoHResolver); !ok {
		t.Fatalf("dnsResolver = %T", res)
	}
}

// A bad or plain-http URL stops the start with a message that names the variable.
func TestDNSResolverRejectsABadURL(t *testing.T) {
	for _, bad := range []string{"http://cloudflare-dns.com/dns-query", "cloudflare-dns.com", "https://"} {
		t.Setenv("OPENOUTBOX_DNS_DOH_URL", bad)
		_, err := dnsResolver(cmdLogger())
		if err == nil || !strings.HasPrefix(err.Error(), "OPENOUTBOX_DNS_DOH_URL ") {
			t.Fatalf("%q: err = %v", bad, err)
		}
		t.Log(err)
	}
}
