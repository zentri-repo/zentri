// SPDX-License-Identifier: Apache-2.0

package version

import (
	"strings"
	"testing"
)

func TestStringIncludesBinaryAndVersion(t *testing.T) {
	Version, Commit = "1.2.3", "abc123"
	got := String("zentri")
	for _, want := range []string{"zentri 1.2.3", "commit abc123"} {
		if !strings.Contains(got, want) {
			t.Fatalf("String() = %q, want substring %q", got, want)
		}
	}
}
