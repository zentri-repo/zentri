// SPDX-License-Identifier: Apache-2.0

package app

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
)

// SignatureHeader carries "sha256=" plus the hex HMAC-SHA256 of the raw body
// under the webhook secret.
const SignatureHeader = "X-Hub-Signature-256"

// Errors VerifySignature returns.
var (
	ErrSignatureMissing   = errors.New("signature header is missing")
	ErrSignatureMalformed = errors.New("signature header is not sha256= and 64 hex digits")
	ErrSignatureMismatch  = errors.New("signature does not match the body")
)

// VerifySignature checks header, the value of X-Hub-Signature-256, against
// body. It compares in constant time.
func VerifySignature(secret, body []byte, header string) error {
	sig, err := parseSignature(header)
	if err != nil {
		return err
	}
	return checkSignature(secret, body, sig)
}

func parseSignature(header string) ([]byte, error) {
	if header == "" {
		return nil, ErrSignatureMissing
	}
	digits, ok := strings.CutPrefix(header, "sha256=")
	if !ok || len(digits) != 2*sha256.Size {
		return nil, ErrSignatureMalformed
	}
	sig, err := hex.DecodeString(digits)
	if err != nil {
		return nil, ErrSignatureMalformed
	}
	return sig, nil
}

func checkSignature(secret, body, sig []byte) error {
	mac := hmac.New(sha256.New, secret)
	mac.Write(body)
	if !hmac.Equal(mac.Sum(nil), sig) {
		return ErrSignatureMismatch
	}
	return nil
}
