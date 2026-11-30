// SPDX-License-Identifier: Apache-2.0

package license_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"zentri.dev/zentri/pkg/license"
)

// The table this build ships must parse, so every entry's ID matches its key.
func TestTrustedKeysAreConsistent(t *testing.T) {
	if _, err := license.TrustedKeys(); err != nil {
		t.Fatalf("TrustedKeys: %v", err)
	}
}

func TestKeyIDIsTheFirstEightBytesOfTheKeysSHA256(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(pub)
	if got, want := license.KeyID(pub), hex.EncodeToString(sum[:8]); got != want || len(got) != 16 {
		t.Fatalf("KeyID = %s, want %s", got, want)
	}
}

func TestParseKeys(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	other, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	kid, x := license.KeyID(pub), b64.EncodeToString(pub)

	keys, err := license.ParseKeys(map[string]string{kid: x})
	if err != nil || len(keys) != 1 || !keys[kid].Equal(pub) {
		t.Fatalf("ParseKeys = %v, %v", keys, err)
	}
	if keys, err := license.ParseKeys(nil); err != nil || len(keys) != 0 {
		t.Fatalf("ParseKeys(nil) = %v, %v", keys, err)
	}

	bad := map[string]map[string]string{
		"an ID that is another key's":   {license.KeyID(other): x},
		"an ID that is no key's":        {"0000000000000000": x},
		"padded base64":                 {kid: x + "="},
		"standard base64":               {kid: "+/" + x[2:]},
		"a key too short":               {license.KeyID(pub[:31]): b64.EncodeToString(pub[:31])},
		"a private key in place of one": {kid: b64.EncodeToString(make([]byte, ed25519.PrivateKeySize))},
	}
	for name, table := range bad {
		t.Run(name, func(t *testing.T) {
			if _, err := license.ParseKeys(table); err == nil {
				t.Fatal("ParseKeys accepted it")
			}
		})
	}
}
