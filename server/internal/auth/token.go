// SPDX-License-Identifier: Apache-2.0

// Package auth issues and checks bearer tokens and makes every authorization
// decision through one table (ADR-0003).
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"math/big"
	"regexp"
	"strings"

	"zentri.dev/zentri/server/internal/domain"
)

// bodyLen is the length of 32 random bytes in base62, left-padded.
const bodyLen = 43

// displayLen is how much of a token the API shows back, for example
// "zt_u_AbCdEf". Six base62 characters identify a token to a human without
// weakening it.
const displayLen = 11

// InvitePrefix starts every invite code.
const InvitePrefix = "ztinv_"

var (
	tokenFormat  = regexp.MustCompile(`^zt_([usairb])_[0-9A-Za-z]{43}$`)
	inviteFormat = regexp.MustCompile(`^ztinv_[0-9A-Za-z]{43}$`)
)

var kindLetters = map[domain.TokenKind]string{
	domain.TokenUser:        "u",
	domain.TokenSession:     "s",
	domain.TokenAdmin:       "a",
	domain.TokenIntegration: "i",
	domain.TokenRunner:      "r",
	domain.TokenBrowser:     "b",
}

// Secret is a freshly generated credential. Value is shown to the caller
// once and never stored.
type Secret struct {
	Value         string
	Hash          []byte
	DisplayPrefix string
}

// NewToken generates a bearer token of the given kind.
func NewToken(kind domain.TokenKind) (Secret, error) {
	letter, ok := kindLetters[kind]
	if !ok {
		return Secret{}, fmt.Errorf("auth: unknown token kind %q", kind)
	}
	return newSecret("zt_" + letter + "_")
}

// NewInviteCode generates a one-time invite code.
func NewInviteCode() (Secret, error) { return newSecret(InvitePrefix) }

func newSecret(prefix string) (Secret, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return Secret{}, err
	}
	body := new(big.Int).SetBytes(b[:]).Text(62)
	v := prefix + strings.Repeat("0", bodyLen-len(body)) + body
	return Secret{Value: v, Hash: Hash(v), DisplayPrefix: display(v)}, nil
}

// TokenKindOf returns the kind a well-formed token claims to be.
func TokenKindOf(token string) (domain.TokenKind, bool) {
	m := tokenFormat.FindStringSubmatch(token)
	if m == nil {
		return "", false
	}
	for k, l := range kindLetters {
		if l == m[1] {
			return k, true
		}
	}
	return "", false
}

// ValidInviteCode reports whether code is shaped like an invite code.
func ValidInviteCode(code string) bool { return inviteFormat.MatchString(code) }

// Hash is the stored form of a token or invite code. A 256-bit random
// secret needs no slow hash (ADR-0003).
func Hash(secret string) []byte {
	h := sha256.Sum256([]byte(secret))
	return h[:]
}

func display(v string) string {
	if strings.HasPrefix(v, InvitePrefix) {
		return v[:len(InvitePrefix)+4]
	}
	return v[:displayLen]
}
