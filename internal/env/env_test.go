package env_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/kodbrew/openoutbox/internal/env"
)

func TestNewPrefixWins(t *testing.T) {
	t.Setenv("OPENOUTBOX_LISTEN", ":1")
	t.Setenv("KBMAIL_LISTEN", ":2")
	if v, from, ok, err := env.Lookup("LISTEN"); err != nil || !ok || v != ":1" || from != "OPENOUTBOX_LISTEN" {
		t.Fatalf("Lookup = %q %q %v %v", v, from, ok, err)
	}
}

func TestLegacyPrefixIsAccepted(t *testing.T) {
	t.Setenv("KBMAIL_LISTEN", ":2")
	if v, from, ok, _ := env.Lookup("LISTEN"); !ok || v != ":2" || from != "KBMAIL_LISTEN" {
		t.Fatalf("Lookup = %q %q %v", v, from, ok)
	}
	if got := env.Int("NOT_SET_ANYWHERE", 7); got != 7 {
		t.Fatalf("Int default = %d", got)
	}
	t.Setenv("KBMAIL_MAX_RATE", "3.5")
	if got := env.Float("MAX_RATE", 12); got != 3.5 {
		t.Fatalf("Float = %v", got)
	}
}

func TestEmptyCountsAsUnset(t *testing.T) {
	t.Setenv("OPENOUTBOX_SENDER", "")
	t.Setenv("KBMAIL_SENDER", "ses")
	if got := env.Get("SENDER"); got != "ses" {
		t.Fatalf("Get = %q", got)
	}
	if got, _ := env.String("SES_REGION", "eu-central-1"); got != "eu-central-1" {
		t.Fatalf("default = %q", got)
	}
}

func TestFileForms(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	// The new prefix's plain value beats the legacy prefix's file.
	t.Setenv("KBMAIL_DATABASE_URL_FILE", write("legacy", "postgres://legacy\n"))
	t.Setenv("OPENOUTBOX_DATABASE_URL", "postgres://new")
	if got, _ := env.String("DATABASE_URL", ""); got != "postgres://new" {
		t.Fatalf("got %q", got)
	}
	// Within one prefix the file wins, trimmed.
	t.Setenv("OPENOUTBOX_DATABASE_URL_FILE", write("new", "  postgres://file \n"))
	if v, from, _, _ := env.Lookup("DATABASE_URL"); v != "postgres://file" || from != "OPENOUTBOX_DATABASE_URL_FILE" {
		t.Fatalf("got %q from %q", v, from)
	}
	// The legacy file alone still works.
	t.Setenv("OPENOUTBOX_DATABASE_URL_FILE", "")
	t.Setenv("OPENOUTBOX_DATABASE_URL", "")
	if got, _ := env.String("DATABASE_URL", ""); got != "postgres://legacy" {
		t.Fatalf("legacy file: %q", got)
	}
	// A file that cannot be read is an error, not a silent fall-through to another variable.
	t.Setenv("OPENOUTBOX_DATABASE_URL_FILE", filepath.Join(dir, "missing"))
	if _, err := env.String("DATABASE_URL", ""); err == nil {
		t.Fatal("missing file: no error")
	}
}

func TestName(t *testing.T) {
	if env.Name("SMTP_DOMAIN") != "OPENOUTBOX_SMTP_DOMAIN" {
		t.Fatal(env.Name("SMTP_DOMAIN"))
	}
}

func TestBool(t *testing.T) {
	for _, c := range []struct {
		v    string
		def  bool
		want bool
	}{{"", true, true}, {"", false, false}, {"TRUE", false, true}, {"on", false, true}, {"1", false, true}, {"no", true, false}, {"0", true, false}} {
		t.Setenv("OPENOUTBOX_TEST_BOOL", c.v)
		if got, err := env.Bool("TEST_BOOL", c.def); err != nil || got != c.want {
			t.Errorf("%q (default %v): %v %v", c.v, c.def, got, err)
		}
	}
	t.Setenv("OPENOUTBOX_TEST_BOOL", "maybe")
	if _, err := env.Bool("TEST_BOOL", false); err == nil || err.Error() != "OPENOUTBOX_TEST_BOOL must be true or false" {
		t.Fatalf("invalid value: %v", err)
	}
}
