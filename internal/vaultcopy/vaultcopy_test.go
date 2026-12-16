package vaultcopy

import (
	"bytes"
	"encoding/base64"
	"errors"
	"io"
	"strings"
	"testing"

	"filippo.io/age"
)

func TestSealAndOpenWithHybridKey(t *testing.T) {
	id, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	rs, err := Recipients("# vault\n" + id.Recipient().String() + "\n")
	if err != nil {
		t.Fatal(err)
	}
	line, err := Line("sso.live_token", "oobs_live_secretvalue", rs)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(line, "oobs_live_secretvalue") || strings.Count(line, "\n") != 0 {
		t.Fatalf("plaintext or multi-line output: %q", line)
	}
	parts := strings.Fields(line)
	if len(parts) != 3 || parts[0] != LinePrefix || parts[1] != "sso.live_token" {
		t.Fatalf("line = %q", line)
	}
	raw, _ := base64.StdEncoding.DecodeString(parts[2])
	r, err := age.Decrypt(bytes.NewReader(raw), id)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(r)
	if string(got) != "oobs_live_secretvalue" {
		t.Fatalf("decrypted %q", got)
	}
}

func TestRefusals(t *testing.T) {
	if _, err := Recipients("  \n"); !errors.Is(err, ErrNoRecipients) {
		t.Fatalf("empty: %v", err)
	}
	if _, err := Recipients("not-a-key"); err == nil {
		t.Fatal("garbage recipient accepted")
	}
	//lint:ignore SA1019 the package still accepts X25519 recipients, so the test uses one.
	id, _ := age.GenerateX25519Identity()
	rs, _ := Recipients(id.Recipient().String())
	if _, err := Line("Bad Name", "x", rs); err == nil {
		t.Fatal("bad name accepted")
	}
}
