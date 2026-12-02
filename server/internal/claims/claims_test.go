// SPDX-License-Identifier: Apache-2.0

package claims

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/ratelimit"
)

func TestNormalizeSortsAndDedupes(t *testing.T) {
	got, err := normalize([]string{"b.go", "./a.go", "a.go", "dir/../b.go", "Z.go"}, false)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"Z.go", "a.go", "b.go"}
	if !slices.Equal(got, want) {
		t.Fatalf("normalize = %q, want %q", got, want)
	}
}

func TestNormalizeFoldsCaseWhenAsked(t *testing.T) {
	got, err := normalize([]string{"README.md", "readme.md"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("case-insensitive normalize = %q, want one path", got)
	}
}

func TestNormalizeRejectsBadRequests(t *testing.T) {
	tooMany := make([]string, MaxPathsPerRequest+1)
	for i := range tooMany {
		tooMany[i] = "f" + strings.Repeat("x", i%7)
	}
	for name, in := range map[string][]string{
		"empty":    nil,
		"too many": tooMany,
		"escape":   {"ok.go", "../etc/passwd"},
		"absolute": {"/etc/passwd"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := normalize(in, false)
			var ae *apperr.Error
			if !errors.As(err, &ae) || ae.Status != 400 {
				t.Fatalf("normalize(%s) error = %v, want a 400", name, err)
			}
		})
	}
}

// A session past its claim limit gets the 429 that clients branch on, with
// the message the in-memory limiter gave before the count moved to
// Postgres, and that message states the limit the bucket enforces.
func TestRateLimitedErrorShape(t *testing.T) {
	var ae *apperr.Error
	if !errors.As(errRateLimited(), &ae) {
		t.Fatalf("errRateLimited() = %v, want an *apperr.Error", errRateLimited())
	}
	if ae.Status != http.StatusTooManyRequests || ae.Code != "claim_rate_limited" ||
		ae.Message != "at most 60 claim requests a minute per session" {
		t.Fatalf("errRateLimited() = %d %q %q", ae.Status, ae.Code, ae.Message)
	}
	if l := ratelimit.ClaimRequests; l.Burst != 60 || l.PerSecond*60 != 60 {
		t.Fatalf("ClaimRequests = %+v, but the message promises 60 a minute", l)
	}
}
