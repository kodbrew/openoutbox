package token

import (
	"bytes"
	"strings"
	"testing"
)

func TestGenerateFormat(t *testing.T) {
	for _, m := range []Mode{Live, Test} {
		id, secret, err := Generate(m)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(id, "oobk_"+string(m)+"_") || len(id) != len("oobk_"+string(m)+"_")+16 {
			t.Errorf("id %q: bad format", id)
		}
		if !strings.HasPrefix(secret, "oobs_"+string(m)+"_") || len(secret) != len("oobs_"+string(m)+"_")+43 {
			t.Errorf("secret %q: bad format", secret)
		}
		gotID, err := ParseID(id)
		if err != nil || gotID != m {
			t.Errorf("ParseID(%q) = %v, %v", id, gotID, err)
		}
		gotSecret, err := ParseSecret(secret)
		if err != nil || gotSecret != m {
			t.Errorf("ParseSecret = %v, %v", gotSecret, err)
		}
	}
}

func TestGenerateUnique(t *testing.T) {
	_, a, _ := Generate(Live)
	_, b, _ := Generate(Live)
	if a == b {
		t.Fatal("two secrets are equal")
	}
}

func TestParseRejects(t *testing.T) {
	bad := []string{
		"",
		"kbms_live_",
		"oobs_live_",
		"oobs_prod_" + strings.Repeat("a", 43),
		"oobs_live_" + strings.Repeat("a", 42),
		"oobk_live_0123456789abcdef", // an id is not a secret
		"oobk_test_" + strings.Repeat("a", 43),
		"kbmk_live_" + strings.Repeat("a", 43),
		"kbms_prod_" + strings.Repeat("a", 43),
		"kbms_live_" + strings.Repeat("a", 42),
		"kbms_live_" + strings.Repeat("a", 44),
		"kbms_live_" + strings.Repeat("!", 43),
		"kbs_live_" + strings.Repeat("a", 43), // another product's prefix
		"kbmk_live_0123456789abcdef",          // an id is not a secret
	}
	for _, s := range bad {
		if _, err := ParseSecret(s); err == nil {
			t.Errorf("ParseSecret(%q) accepted", s)
		}
	}
	badIDs := []string{"", "kbmk_live_0123", "kbmk_live_0123456789ABCDEF", "kbmk_x_0123456789abcdef", "kbk_live_0123456789abcdef",
		"oobk_live_0123", "oobk_x_0123456789abcdef", "oobs_live_" + strings.Repeat("0a", 8), "kbms_live_" + strings.Repeat("0a", 8)}
	for _, s := range badIDs {
		if _, err := ParseID(s); err == nil {
			t.Errorf("ParseID(%q) accepted", s)
		}
	}
}

func TestHash(t *testing.T) {
	pepper := []byte("0123456789abcdef0123456789abcdef")
	_, s, _ := Generate(Test)
	h1 := Hash(pepper, s)
	h2 := Hash(pepper, s)
	if !bytes.Equal(h1, h2) || len(h1) != 32 {
		t.Fatalf("hash not stable or wrong length")
	}
	if bytes.Equal(h1, Hash([]byte("another pepper, also 32 bytes!!!"), s)) {
		t.Fatal("pepper does not change the hash")
	}
}

func TestRedact(t *testing.T) {
	for in, want := range map[string]string{
		"oobk_live_0123456789abcdef": "oobk_live_0123…",
		"kbmk_live_0123456789abcdef": "kbmk_live_0123…",
		"nonsense":                   "oobk_…",
	} {
		if got := Redact(in); got != want {
			t.Errorf("Redact(%q) = %q, want %q", in, got, want)
		}
	}
}

// Tokens issued by earlier releases (kbmk_ / kbms_) parse forever, with their mode.
func TestLegacyPrefixesAccepted(t *testing.T) {
	body := strings.Repeat("Ab-_", 10) + "xyz" // 43 base64url characters, built at run time
	for _, m := range []Mode{Live, Test} {
		if got, err := ParseSecret(LegacySecretPrefix + string(m) + "_" + body); err != nil || got != m {
			t.Errorf("legacy secret %s: %v, %v", m, got, err)
		}
		if got, err := ParseID(LegacyIDPrefix + string(m) + "_" + strings.Repeat("0a", 8)); err != nil || got != m {
			t.Errorf("legacy id %s: %v, %v", m, got, err)
		}
		if got, err := ParseSecret(secretPrefix + string(m) + "_" + body); err != nil || got != m {
			t.Errorf("new secret %s: %v, %v", m, got, err)
		}
	}
}
