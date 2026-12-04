// SPDX-License-Identifier: Apache-2.0

package intents

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"

	"github.com/google/uuid"
)

// sealVersion prefixes every sealed raw prompt, so the format can change.
const sealVersion = 0x01

// ErrUnseal means a sealed raw prompt did not open with this key and these
// IDs.
var ErrUnseal = errors.New("intents: raw prompt does not decrypt")

// Sealer encrypts raw prompts with AES-256-GCM. The associated data binds
// each ciphertext to its project and intent, so a row copied to another
// project or intent fails to decrypt.
type Sealer struct{ aead cipher.AEAD }

// NewSealer takes a 32-byte key.
func NewSealer(key []byte) (*Sealer, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("intents: data key must be 32 bytes, got %d", len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Sealer{aead: aead}, nil
}

// LoadSealer reads a key file: exactly 32 raw bytes, or 64 hex characters, or
// base64 of 32 bytes, with surrounding whitespace allowed for the text forms.
// Errors never include the file's content.
func LoadSealer(path string) (*Sealer, error) {
	b, err := os.ReadFile(path) //nolint:gosec // The operator names this file.
	if err != nil {
		return nil, fmt.Errorf("intents: read data key file: %w", err)
	}
	if len(b) == 32 {
		return NewSealer(b)
	}
	text := string(bytes.TrimSpace(b))
	if k, err := hex.DecodeString(text); err == nil && len(k) == 32 {
		return NewSealer(k)
	}
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if k, err := enc.DecodeString(text); err == nil && len(k) == 32 {
			return NewSealer(k)
		}
	}
	return nil, errors.New("intents: data key file must hold 32 raw bytes, 64 hex characters, or base64 of 32 bytes")
}

// The labels that start the associated data, one per kind of sealed value,
// so a ciphertext of one kind never opens as another.
const (
	labelRawPrompt     = "zentri/raw_prompt/v1"
	labelTriggerSecret = "zentri/trigger_secret/v1" //nolint:gosec // G101: an AES-GCM label, not a credential.
)

func aad(label string, projectID, ownerID uuid.UUID) []byte {
	out := []byte(label)
	out = append(out, projectID[:]...)
	return append(out, ownerID[:]...)
}

// Seal encrypts a raw prompt for one intent.
func (s *Sealer) Seal(projectID, intentID uuid.UUID, plaintext []byte) ([]byte, error) {
	return s.seal(aad(labelRawPrompt, projectID, intentID), plaintext)
}

// Open decrypts a raw prompt sealed for this project and intent.
func (s *Sealer) Open(projectID, intentID uuid.UUID, sealed []byte) ([]byte, error) {
	return s.open(aad(labelRawPrompt, projectID, intentID), sealed)
}

// SealTriggerSecret encrypts a webhook trigger's HMAC key (ADR-0021).
func (s *Sealer) SealTriggerSecret(projectID, triggerID uuid.UUID, secret []byte) ([]byte, error) {
	return s.seal(aad(labelTriggerSecret, projectID, triggerID), secret)
}

// OpenTriggerSecret decrypts a key sealed for this project and trigger.
func (s *Sealer) OpenTriggerSecret(projectID, triggerID uuid.UUID, sealed []byte) ([]byte, error) {
	return s.open(aad(labelTriggerSecret, projectID, triggerID), sealed)
}

func (s *Sealer) seal(ad, plaintext []byte) ([]byte, error) {
	nonce := make([]byte, s.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	out := append([]byte{sealVersion}, nonce...)
	return s.aead.Seal(out, nonce, plaintext, ad), nil
}

func (s *Sealer) open(ad, sealed []byte) ([]byte, error) {
	n := s.aead.NonceSize()
	if len(sealed) < 1+n+s.aead.Overhead() || sealed[0] != sealVersion {
		return nil, ErrUnseal
	}
	out, err := s.aead.Open(nil, sealed[1:1+n], sealed[1+n:], ad)
	if err != nil {
		return nil, ErrUnseal
	}
	return out, nil
}
