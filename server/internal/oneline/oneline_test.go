// SPDX-License-Identifier: Apache-2.0

package oneline_test

import (
	"testing"
	"unicode/utf8"

	"zentri.dev/zentri/server/internal/oneline"
)

func TestClean(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"plain text", "plain text"},
		{"line one\nline two\r\n\tthree", "line one line two three"},
		{"bell\a and escape \x1b[31mred", "bell and escape [31mred"},
		{"right-to-left \u202eoverride\u202c here", "right-to-left override here"},
		{"zero\u200bwidth", "zerowidth"},
		{"para graph", "para graph"},
		{"bad \xff byte", "bad � byte"},
		{"  spaced   out  ", "spaced out"},
		{"日本語 ok", "日本語 ok"},
	} {
		if got := oneline.Clean(tc.in); got != tc.want {
			t.Errorf("Clean(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestTruncate(t *testing.T) {
	for _, tc := range []struct {
		in   string
		n    int
		want string
	}{
		{"short", 10, "short"},
		{"exactly", 7, "exactly"},
		{"too long", 4, "too…"},
		{"日本語テキスト", 4, "日本語…"},
		{"anything", 1, "…"},
		{"anything", 0, ""},
	} {
		got := oneline.Truncate(tc.in, tc.n)
		if got != tc.want {
			t.Errorf("Truncate(%q, %d) = %q, want %q", tc.in, tc.n, got, tc.want)
		}
		if utf8.RuneCountInString(got) > tc.n {
			t.Errorf("Truncate(%q, %d) has %d runes", tc.in, tc.n, utf8.RuneCountInString(got))
		}
	}
}
