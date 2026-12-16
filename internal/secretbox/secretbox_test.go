package secretbox

import (
	"bytes"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	secret := bytes.Repeat([]byte("k"), 32)
	a, err := New(secret, "acme")
	if err != nil {
		t.Fatal(err)
	}
	sealed := a.Seal([]byte("private key"))
	got, err := a.Open(sealed)
	if err != nil || string(got) != "private key" {
		t.Fatalf("open = %q %v", got, err)
	}
	other, _ := New(secret, "other-purpose")
	if _, err := other.Open(sealed); err == nil {
		t.Fatal("another purpose opened the value")
	}
	sealed[len(sealed)-1] ^= 1
	if _, err := a.Open(sealed); err == nil {
		t.Fatal("tampered value opened")
	}
	if _, err := New([]byte("short"), "acme"); err == nil {
		t.Fatal("short secret accepted")
	}
}
