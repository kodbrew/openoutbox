// Package token creates and parses application tokens.
//
// A token is a pair: the id oobk_<mode>_<16 hex> (not a secret; shown in the panel and used as the SMTP user name) and
// the secret oobs_<mode>_<43 base64url> (32 random bytes; shown once). The mode, live or test, is in both prefixes and
// must match the stored token. Only an HMAC-SHA256 of the secret under a server-side pepper is stored.
//
// Tokens of earlier releases (id kbmk_..., secret kbms_..., same structure and lengths) are accepted forever; new
// tokens always get the oob prefixes.
package token

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
)

// Mode is live (sends mail) or test (records only).
type Mode string

const (
	Live Mode = "live"
	Test Mode = "test"
)

const (
	idPrefix     = "oobk_"
	secretPrefix = "oobs_"
	idHexLen     = 16
	secretLen    = 43 // base64url (no padding) of 32 bytes
)

// Prefixes of earlier releases, accepted when parsing.
const (
	LegacyIDPrefix     = "kbmk_"
	LegacySecretPrefix = "kbms_"
)

// ErrFormat is returned for a value that is not a well-formed token id or secret.
var ErrFormat = errors.New("token: malformed")

// Generate returns a new id and secret for mode.
func Generate(m Mode) (id, secret string, err error) {
	if m != Live && m != Test {
		return "", "", ErrFormat
	}
	idBytes := make([]byte, idHexLen/2)
	secretBytes := make([]byte, 32)
	if _, err := rand.Read(idBytes); err != nil {
		return "", "", err
	}
	if _, err := rand.Read(secretBytes); err != nil {
		return "", "", err
	}
	id = idPrefix + string(m) + "_" + hex.EncodeToString(idBytes)
	secret = secretPrefix + string(m) + "_" + base64.RawURLEncoding.EncodeToString(secretBytes)
	return id, secret, nil
}

// splitMode cuts the first of prefixes that s starts with, then the mode. It returns the prefix found.
func splitMode(s string, prefixes ...string) (prefix string, m Mode, body string, err error) {
	for _, p := range prefixes {
		rest, ok := strings.CutPrefix(s, p)
		if !ok {
			continue
		}
		mode, body, ok := strings.Cut(rest, "_")
		if !ok || (Mode(mode) != Live && Mode(mode) != Test) {
			return "", "", "", ErrFormat
		}
		return p, Mode(mode), body, nil
	}
	return "", "", "", ErrFormat
}

// ParseID checks the format of a token id and returns its mode.
func ParseID(id string) (Mode, error) {
	_, m, body, err := splitMode(id, idPrefix, LegacyIDPrefix)
	if err != nil {
		return "", err
	}
	if len(body) != idHexLen {
		return "", ErrFormat
	}
	for _, c := range body {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return "", ErrFormat
		}
	}
	return m, nil
}

// ParseSecret checks the format of a token secret and returns its mode.
func ParseSecret(secret string) (Mode, error) {
	_, m, body, err := splitMode(secret, secretPrefix, LegacySecretPrefix)
	if err != nil {
		return "", err
	}
	if len(body) != secretLen {
		return "", ErrFormat
	}
	if _, err := base64.RawURLEncoding.DecodeString(body); err != nil {
		return "", ErrFormat
	}
	return m, nil
}

// Hash returns HMAC-SHA256(pepper, secret): the value stored and looked up.
func Hash(pepper []byte, secret string) []byte {
	mac := hmac.New(sha256.New, pepper)
	mac.Write([]byte(secret))
	return mac.Sum(nil)
}

// Redact shortens a token id for logs: the prefix (current or legacy), the mode and the first four hex characters.
func Redact(id string) string {
	p, m, body, err := splitMode(id, idPrefix, LegacyIDPrefix)
	if err != nil || len(body) < 4 {
		return idPrefix + "…"
	}
	return p + string(m) + "_" + body[:4] + "…"
}
