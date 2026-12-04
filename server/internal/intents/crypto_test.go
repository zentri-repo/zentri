// SPDX-License-Identifier: Apache-2.0

package intents

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestSealerRoundTripAndBinding(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 32)
	s, err := NewSealer(key)
	if err != nil {
		t.Fatal(err)
	}
	p, i := uuid.New(), uuid.New()
	msg := []byte("fix the export, token is not here")
	sealed, err := s.Seal(p, i, msg)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, msg) {
		t.Fatal("ciphertext contains the plaintext")
	}
	got, err := s.Open(p, i, sealed)
	if err != nil || !bytes.Equal(got, msg) {
		t.Fatalf("Open = %q, %v", got, err)
	}
	for name, open := range map[string]func() ([]byte, error){
		"other project": func() ([]byte, error) { return s.Open(uuid.New(), i, sealed) },
		"other intent":  func() ([]byte, error) { return s.Open(p, uuid.New(), sealed) },
		"truncated":     func() ([]byte, error) { return s.Open(p, i, sealed[:10]) },
		"bad version":   func() ([]byte, error) { return s.Open(p, i, append([]byte{2}, sealed[1:]...)) },
		"other key": func() ([]byte, error) {
			o, _ := NewSealer(bytes.Repeat([]byte{8}, 32))
			return o.Open(p, i, sealed)
		},
	} {
		if _, err := open(); !errors.Is(err, ErrUnseal) {
			t.Errorf("%s: err %v, want ErrUnseal", name, err)
		}
	}
	again, _ := s.Seal(p, i, msg)
	if bytes.Equal(again, sealed) {
		t.Fatal("two seals share a nonce")
	}
}

// A trigger's webhook key and a raw prompt use different associated data,
// so a sealed prompt never opens as a key under the same IDs, nor the
// reverse (ADR-0021).
func TestTriggerSecretSealIsSeparate(t *testing.T) {
	s, err := NewSealer(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	p, id := uuid.New(), uuid.New()
	key := []byte("0123456789abcdef0123456789abcdef")
	sealed, err := s.SealTriggerSecret(p, id, key)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s.OpenTriggerSecret(p, id, sealed); err != nil || !bytes.Equal(got, key) {
		t.Fatalf("OpenTriggerSecret = %q, %v", got, err)
	}
	if _, err := s.Open(p, id, sealed); !errors.Is(err, ErrUnseal) {
		t.Errorf("a trigger secret opened as a raw prompt: %v", err)
	}
	prompt, _ := s.Seal(p, id, key)
	if _, err := s.OpenTriggerSecret(p, id, prompt); !errors.Is(err, ErrUnseal) {
		t.Errorf("a raw prompt opened as a trigger secret: %v", err)
	}
	if _, err := s.OpenTriggerSecret(p, uuid.New(), sealed); !errors.Is(err, ErrUnseal) {
		t.Errorf("a trigger secret opened under another trigger: %v", err)
	}
}

func TestLoadSealer(t *testing.T) {
	dir := t.TempDir()
	key := bytes.Repeat([]byte{0xab}, 32)
	for name, content := range map[string][]byte{
		"raw":    key,
		"hex":    []byte(hex.EncodeToString(key) + "\n"),
		"base64": []byte(base64.StdEncoding.EncodeToString(key) + "\n"),
	} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadSealer(path); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	secret := "not-a-key-but-secret-looking-0123456789"
	path := filepath.Join(dir, "bad")
	if err := os.WriteFile(path, []byte(secret), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := LoadSealer(path)
	if err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("bad key err %v", err)
	}
	if _, err := LoadSealer(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("missing key file accepted")
	}
}
