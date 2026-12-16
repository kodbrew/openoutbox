// Package secretbox encrypts small values the service keeps in Postgres (the ACME account and certificate keys) with
// AES-256-GCM under a key derived from the server pepper (HKDF-SHA256, per-purpose label).
package secretbox

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"errors"
)

var ErrOpen = errors.New("secretbox: cannot decrypt")

type Box struct{ aead cipher.AEAD }

// New derives the key for purpose from secret (32+ bytes).
func New(secret []byte, purpose string) (*Box, error) {
	if len(secret) < 32 {
		return nil, errors.New("secretbox: secret shorter than 32 bytes")
	}
	// The HKDF label keeps the kbmail/ prefix of earlier releases: keys sealed with it must stay readable.
	key, err := hkdf.Key(sha256.New, secret, nil, "kbmail/"+purpose, 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Box{aead: aead}, nil
}

// Seal returns nonce || ciphertext.
func (b *Box) Seal(plain []byte) []byte {
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		panic(err)
	}
	return b.aead.Seal(nonce, nonce, plain, nil)
}

func (b *Box) Open(sealed []byte) ([]byte, error) {
	n := b.aead.NonceSize()
	if len(sealed) < n {
		return nil, ErrOpen
	}
	out, err := b.aead.Open(nil, sealed[:n], sealed[n:], nil)
	if err != nil {
		return nil, ErrOpen
	}
	return out, nil
}
