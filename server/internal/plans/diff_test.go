// SPDX-License-Identifier: Apache-2.0

package plans

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSlicePatchCutsOnCharacterBoundaries(t *testing.T) {
	patch := strings.Repeat("€", 100) // 300 bytes
	for offset := 0; offset <= len(patch); offset++ {
		for _, n := range []int{1, 2, 3, 4, 10} {
			got, start, end := slicePatch(patch, offset, n)
			if !utf8.ValidString(got) || got != patch[start:end] {
				t.Fatalf("slicePatch(_, %d, %d) = %q [%d:%d]", offset, n, got, start, end)
			}
			if start > offset || offset-start > 2 || end-start > n {
				t.Fatalf("slicePatch(_, %d, %d) spans [%d:%d]", offset, n, start, end)
			}
		}
	}
	// Reading on from each end reaches the whole patch.
	var b strings.Builder
	for offset := 0; offset < len(patch); {
		got, _, end := slicePatch(patch, offset, 7)
		b.WriteString(got)
		offset = end
	}
	if b.String() != patch {
		t.Errorf("paging rebuilt %d bytes, want %d", b.Len(), len(patch))
	}
}

const twoFiles = "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n-x\n+y\n" +
	"diff --git a/Dir/b.go b/Dir/b.go\n+z\n" +
	"diff --git \"a/sp\\303\\251c \\\"q\\\".go\" \"b/sp\\303\\251c \\\"q\\\".go\"\n+w\n"

func TestFileSection(t *testing.T) {
	for _, c := range []struct {
		path            string
		caseInsensitive bool
		want            string
	}{
		{"a.go", false, "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n-x\n+y\n"},
		{"Dir/b.go", false, "diff --git a/Dir/b.go b/Dir/b.go\n+z\n"},
		{"dir/b.go", false, ""},
		{"dir/b.go", true, "diff --git a/Dir/b.go b/Dir/b.go\n+z\n"},
		{`spéc "q".go`, false, "diff --git \"a/sp\\303\\251c \\\"q\\\".go\" \"b/sp\\303\\251c \\\"q\\\".go\"\n+w\n"},
		{"b.go", false, ""},
		{"a", false, ""},
	} {
		if got := fileSection(twoFiles, c.path, c.caseInsensitive); got != c.want {
			t.Errorf("fileSection(%q, ci=%v) = %q, want %q", c.path, c.caseInsensitive, got, c.want)
		}
	}
	if got := len(sections("preamble\n" + twoFiles)); got != 3 {
		t.Errorf("sections = %d, want 3 with the preamble dropped", got)
	}
}
