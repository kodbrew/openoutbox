// Package vaultcopy seals a freshly issued secret to the operator's age recipients, so the only copy that leaves the
// process is encrypted (an admin job's stdout usually ends up in a log store, so a plaintext secret must never be
// printed there).
//
// Output line, one per secret:
//
//	KBMAIL-SECRET-AGE <name> <base64 of the binary age file>
//
// A host wrapper captures the line and base64-decodes it into <name>.age; only a holder of a recipient's identity can
// decrypt it.
package vaultcopy

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"filippo.io/age"
)

// LinePrefix starts every sealed-secret line. The name is kept from earlier releases: host wrappers look for it.
const LinePrefix = "KBMAIL-SECRET-AGE"

var (
	ErrNoRecipients = errors.New("vaultcopy: no vault recipients (OPENOUTBOX_VAULT_AGE_RECIPIENTS)")
	nameRe          = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,127}$`)
)

// Recipients parses OPENOUTBOX_VAULT_AGE_RECIPIENTS (one public key per line; age1pq hybrid or X25519, not mixed: age
// refuses to combine them).
func Recipients(text string) ([]age.Recipient, error) {
	if strings.TrimSpace(text) == "" {
		return nil, ErrNoRecipients
	}
	//lint:ignore SA1019 X25519 recipients stay supported next to age1pq hybrid ones, so existing vault keys keep working.
	rs, err := age.ParseRecipients(strings.NewReader(text))
	if err != nil {
		return nil, fmt.Errorf("vaultcopy: recipients: %w", err)
	}
	if len(rs) == 0 {
		return nil, ErrNoRecipients
	}
	return rs, nil
}

// Line seals secret for the recipients and returns the output line.
func Line(name, secret string, rs []age.Recipient) (string, error) {
	if !nameRe.MatchString(name) {
		return "", fmt.Errorf("vaultcopy: bad name %q", name)
	}
	var buf bytes.Buffer
	w, err := age.Encrypt(&buf, rs...)
	if err != nil {
		return "", err
	}
	if _, err := w.Write([]byte(secret)); err != nil {
		return "", err
	}
	if err := w.Close(); err != nil {
		return "", err
	}
	return LinePrefix + " " + name + " " + base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}
