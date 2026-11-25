// SPDX-License-Identifier: Apache-2.0

package modelclient

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

const (
	redacted       = "[REDACTED]"
	maxSecretBytes = 8 << 10
)

// Secret holds an API key. Printing, logging, or marshaling it renders
// [REDACTED]. Only Reveal returns the value.
type Secret struct{ value string }

// NewSecret wraps v. Production code reads keys with ReadSecretFile.
func NewSecret(v string) Secret { return Secret{value: v} }

// ReadSecretFile reads a key from path and trims surrounding whitespace. An
// empty file, a file over 8 KiB, or a key holding control characters is an
// error. Errors never include the file's content.
func ReadSecretFile(path string) (Secret, error) {
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return Secret{}, fmt.Errorf("modelclient: open secret file: %w", err)
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxSecretBytes+1))
	if err != nil {
		return Secret{}, fmt.Errorf("modelclient: read secret file: %w", err)
	}
	if len(b) > maxSecretBytes {
		return Secret{}, fmt.Errorf("modelclient: secret file %s is over %d bytes", path, maxSecretBytes)
	}
	v := strings.TrimSpace(string(b))
	if v == "" {
		return Secret{}, fmt.Errorf("modelclient: secret file %s is empty", path)
	}
	if strings.ContainsFunc(v, unicode.IsControl) {
		return Secret{}, fmt.Errorf("modelclient: secret file %s holds control characters", path)
	}
	return Secret{value: v}, nil
}

// Reveal returns the key. Use it only to build the Authorization header.
func (s Secret) Reveal() string { return s.value }

// Empty reports whether no key is set.
func (s Secret) Empty() bool { return s.value == "" }

// String renders [REDACTED].
func (Secret) String() string { return redacted }

// GoString renders [REDACTED].
func (Secret) GoString() string { return redacted }

// Format renders [REDACTED] for every verb.
func (Secret) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, redacted) }

// MarshalJSON renders "[REDACTED]".
func (Secret) MarshalJSON() ([]byte, error) { return []byte(`"` + redacted + `"`), nil }

// MarshalText renders [REDACTED].
func (Secret) MarshalText() ([]byte, error) { return []byte(redacted), nil }

// LogValue renders [REDACTED].
func (Secret) LogValue() slog.Value { return slog.StringValue(redacted) }
