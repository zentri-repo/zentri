// SPDX-License-Identifier: Apache-2.0

// Package oneline makes untrusted text safe to show on one line of an
// agent's context or a terminal: notice digests, session activity, and notes.
package oneline

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Clean returns s as a single line. Invalid UTF-8 becomes U+FFFD, control
// and line-separator characters become spaces, format characters (bidi
// overrides, zero-width marks) are dropped, and runs of spaces collapse.
func Clean(s string) string {
	s = strings.ToValidUTF8(s, "�")
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsControl(r), unicode.In(r, unicode.Zl, unicode.Zp):
			return ' '
		case unicode.Is(unicode.Cf, r):
			return -1
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

// Truncate cuts s to at most n runes. A cut string ends in an ellipsis,
// which counts toward n.
func Truncate(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	i, seen := 0, 0
	for i < len(s) && seen < n-1 {
		_, size := utf8.DecodeRuneInString(s[i:])
		i += size
		seen++
	}
	return s[:i] + "…"
}
