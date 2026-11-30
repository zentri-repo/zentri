// SPDX-License-Identifier: Apache-2.0

package slack

import (
	"testing"
	"time"
)

func TestNewCodeIsSixtyBitsOfCrockford(t *testing.T) {
	seen := map[string]bool{}
	for range 1000 {
		c := newCode()
		if !codeFormat.MatchString(c) {
			t.Fatalf("code %q does not match %s", c, codeFormat)
		}
		if seen[c] {
			t.Fatalf("code %q repeated", c)
		}
		seen[c] = true
	}
}

func TestNormalizeCodeReadsWhatAPersonTypes(t *testing.T) {
	for in, want := range map[string]string{
		"ZL-0123-4567-89AB":     "ZL-0123-4567-89AB",
		"  zl-abcd-efgh-jkmn  ": "ZL-ABCD-EFGH-JKMN",
		"ZL-O1IL-0000-0000":     "ZL-0111-0000-0000",
	} {
		got, ok := normalizeCode(in)
		if !ok || got != want {
			t.Errorf("normalizeCode(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "ZL-0123-4567", "ZL-0123-4567-89AU", "XX-0123-4567-89AB", "ZL0123456789AB", "ZL-0123-4567-89AB-CDEF"} {
		if got, ok := normalizeCode(in); ok {
			t.Errorf("normalizeCode(%q) = %q, want refused", in, got)
		}
	}
}

func TestParseIdentity(t *testing.T) {
	if id, ok := ParseIdentity("T0123ABC:U0456DEF"); !ok || id != (Identity{TeamID: "T0123ABC", UserID: "U0456DEF"}) {
		t.Fatalf("ParseIdentity = %+v, %v", id, ok)
	}
	if _, ok := ParseIdentity("T01:W0456"); !ok {
		t.Fatal("an enterprise W user should parse")
	}
	for _, v := range []string{"", "T0123ABC", "T0123ABC:", ":U0456DEF", "t0123abc:u0456def", "T0123ABC:B0456DEF",
		"T0123ABC:U0456DEF:U1", "T0:U0456DEF", "T0123ABC:U0456DEF ", "T" + string(make([]byte, 21)) + ":U012"} {
		if id, ok := ParseIdentity(v); ok {
			t.Errorf("ParseIdentity(%q) = %+v, want refused", v, id)
		}
	}
}

func TestBackoffDoublesFromBaseUpToTheCap(t *testing.T) {
	base := 10 * time.Second
	for _, c := range []struct {
		attempts   int
		retryAfter time.Duration
		want       time.Duration
	}{
		{1, 0, 10 * time.Second},
		{2, 0, 20 * time.Second},
		{4, 0, 80 * time.Second},
		{7, 0, 640 * time.Second},
		{8, 0, MaxBackoff},
		{1, 45 * time.Second, 45 * time.Second},
		{3, 5 * time.Second, 40 * time.Second},
		{2, time.Hour, MaxBackoff},
	} {
		if got := backoff(base, c.attempts, c.retryAfter); got != c.want {
			t.Errorf("backoff(10s, %d, %v) = %v, want %v", c.attempts, c.retryAfter, got, c.want)
		}
	}
	if got := backoff(time.Hour, 1, 0); got != MaxBackoff {
		t.Errorf("a base above the cap gives %v, want %v", got, MaxBackoff)
	}
}
