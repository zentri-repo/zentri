// SPDX-License-Identifier: Apache-2.0

package license

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
)

// trustedKeys maps each license signing key's ID to its raw Ed25519 public
// key in base64url without padding. Each key comes from the owner's key
// ceremony (ADR-0013 section 12). The owner removes a key only once every
// license it signed is past grace.
var trustedKeys = map[string]string{
	// One line per key, as web/accounts/scripts/license-keygen.ts prints it.
	"97cae0f56b5d160e": "KlSoOe7u80pMmBdnkQKuTRVr5HySitdgs5Rleay9UEU", // 2026-12-03
}

// Keys maps a key ID to the public key it names.
type Keys map[string]ed25519.PublicKey

// KeyID is the ID both sides derive from a public key: the first 8 bytes of
// its SHA-256, in hex.
func KeyID(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return hex.EncodeToString(sum[:8])
}

// TrustedKeys returns the keys this build trusts to sign licenses.
func TrustedKeys() (Keys, error) { return ParseKeys(trustedKeys) }

// ParseKeys parses a table from key ID to base64url raw public key. It
// fails unless every ID is its key's own.
func ParseKeys(table map[string]string) (Keys, error) {
	keys := make(Keys, len(table))
	for kid, x := range table {
		raw, err := base64.RawURLEncoding.Strict().DecodeString(x)
		if err != nil || len(raw) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("license key %s: not a base64url Ed25519 public key", kid)
		}
		pub := ed25519.PublicKey(raw)
		if got := KeyID(pub); got != kid {
			return nil, fmt.Errorf("license key %s: the key's ID is %s", kid, got)
		}
		keys[kid] = pub
	}
	return keys, nil
}
