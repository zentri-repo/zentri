// SPDX-License-Identifier: Apache-2.0

// Package app is the GitHub App adapter for the Zentri merge check
// (ADR-0008, 4.7). It takes pull request webhooks, lists the pull request's
// files with an installation token, asks the coordinator for a verdict, and
// creates a check run named zentri/merge-check.
package app

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
)

const redacted = "[REDACTED]"

// Secret holds a credential. Printing, logging, or marshaling it renders
// [REDACTED]. Only Reveal returns the value.
type Secret struct{ value string }

// NewSecret wraps v. Production code reads secrets from files.
func NewSecret(v string) Secret { return Secret{value: v} }

// Reveal returns the value. Use it only to sign or to build a header.
func (s Secret) Reveal() string { return s.value }

// String renders [REDACTED].
func (Secret) String() string { return redacted }

// GoString renders [REDACTED].
func (Secret) GoString() string { return redacted }

// Format renders [REDACTED] for every verb.
func (Secret) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, redacted) }

// MarshalJSON renders "[REDACTED]".
func (Secret) MarshalJSON() ([]byte, error) { return []byte(`"` + redacted + `"`), nil }

// LogValue renders [REDACTED].
func (Secret) LogValue() slog.Value { return slog.StringValue(redacted) }

// readSecretFile reads a secret file of at most maxBytes. It refuses a path
// that is not a regular file and a file that others can read or write.
// Errors never include the file's content.
func readSecretFile(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	if info.Mode().Perm()&0o007 != 0 {
		return nil, fmt.Errorf("%s has mode %04o, which others can read or write; run chmod 600 on it", path, info.Mode().Perm())
	}
	b, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > maxBytes {
		return nil, fmt.Errorf("%s is over %d bytes", path, maxBytes)
	}
	return b, nil
}
