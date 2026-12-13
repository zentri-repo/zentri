// SPDX-License-Identifier: Apache-2.0

package auth

import (
	"regexp"
	"strings"
	"testing"
)

func TestUserCode(t *testing.T) {
	shape := regexp.MustCompile(`^[BCDFGHJKLMNPQRSTVWXZ]{4}-[BCDFGHJKLMNPQRSTVWXZ]{4}$`)
	seen := map[string]bool{}
	for range 200 {
		raw, err := newUserCode()
		if err != nil {
			t.Fatal(err)
		}
		shown := FormatUserCode(raw)
		if !shape.MatchString(shown) || seen[shown] {
			t.Fatalf("code %q is malformed or repeated", shown)
		}
		seen[shown] = true
		for _, typed := range []string{shown, raw, strings.ToLower(shown), " " + raw[:4] + "  " + raw[4:] + "\n"} {
			if got, ok := normalizeUserCode(typed); !ok || got != raw {
				t.Fatalf("normalizeUserCode(%q) = %q, %v; want %q", typed, got, ok, raw)
			}
		}
	}
	for _, bad := range []string{"", "BCDF", "BCDF-GHJA", "BCDF-GHJ1", "BCDF-GHJKL", "BCDF_GHJK", strings.Repeat("-", 80) + "BCDFGHJK"} {
		if got, ok := normalizeUserCode(bad); ok {
			t.Errorf("normalizeUserCode(%q) = %q, want refused", bad, got)
		}
	}
}

func TestPlainText(t *testing.T) {
	for in, want := range map[string]string{
		"ana-mbp":                "ana-mbp",
		"  Ana's MacBook ":       "Ana's MacBook",
		"a\x1b[31mb\r\nc":        "a[31mbc",
		"safe\u202egnp.exe":      "safegnp.exe",
		"zero\u200bwidth":        "zerowidth",
		"bad\xff":                "bad",
		"\x00\n":                 "unknown",
		"":                       "unknown",
		strings.Repeat("é", 100): strings.Repeat("é", 64),
	} {
		if got := plainText(in); got != want {
			t.Errorf("plainText(%q) = %q, want %q", in, got, want)
		}
	}
}
