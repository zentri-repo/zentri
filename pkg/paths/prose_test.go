// SPDX-License-Identifier: Apache-2.0

package paths_test

import (
	"testing"

	"zentri.dev/zentri/pkg/paths"
)

func TestToken(t *testing.T) {
	cases := []struct {
		tok, want string
		ok        bool
	}{
		{"README.md", "README.md", true},
		{"`cli/internal/app/start.go`,", "cli/internal/app/start.go", true},
		{"server/internal", "server/internal", true},
		{"Makefile.", "Makefile", true},
		{"e.g.", "", false},
		{"v1.2", "", false},
		{"and/or", "", false},
		{"https://example.com/a/b.go", "", false},
		{"/etc/passwd", "", false},
		{"node.js", "", false},
	}
	for _, c := range cases {
		got, ok := paths.Token(c.tok)
		if ok != c.ok || (ok && got != c.want) {
			t.Errorf("Token(%q) = %q, %v; want %q, %v", c.tok, got, ok, c.want, c.ok)
		}
	}
}
