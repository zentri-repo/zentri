// SPDX-License-Identifier: Apache-2.0

package paths

import (
	"errors"
	"strings"
	"testing"
)

func TestNormalize(t *testing.T) {
	ci := Options{CaseInsensitive: true}
	cases := []struct {
		name string
		in   string
		opt  Options
		want string
		err  error
	}{
		{name: "plain", in: "src/main.go", want: "src/main.go"},
		{name: "backslashes", in: `src\pkg\a.go`, want: "src/pkg/a.go"},
		{name: "dot prefix", in: "./src/a.go", want: "src/a.go"},
		{name: "dot segments", in: "src/./pkg/./a.go", want: "src/pkg/a.go"},
		{name: "double slashes", in: "src//pkg///a.go", want: "src/pkg/a.go"},
		{name: "trailing slash", in: "src/pkg/", want: "src/pkg"},
		{name: "dotdot inside root", in: "src/pkg/../a.go", want: "src/a.go"},
		{name: "mixed separators", in: `.\src/./pkg\..\a.go`, want: "src/a.go"},
		{name: "NFD becomes NFC", in: "docs/cafe\u0301.md", want: "docs/caf\u00e9.md"},
		{name: "NFC stays NFC", in: "docs/caf\u00e9.md", want: "docs/caf\u00e9.md"},
		{name: "case kept by default", in: "README.md", want: "README.md"},
		{name: "case folded", in: "Src/README.md", opt: ci, want: "src/readme.md"},
		{name: "fold handles sharp s", in: "Stra\u00dfe.txt", opt: ci, want: "strasse.txt"},
		{name: "fold handles NFD", in: "CAFE\u0301.md", opt: ci, want: "caf\u00e9.md"},
		{name: "dotfile", in: ".github/workflows/ci.yml", want: ".github/workflows/ci.yml"},
		{name: "triple dot is a name", in: "a/.../b", want: "a/.../b"},

		{name: "empty", in: "", err: ErrEmpty},
		{name: "only dot", in: ".", err: ErrEmpty},
		{name: "only slashes after dot", in: "./", err: ErrEmpty},
		{name: "resolves to root", in: "src/..", err: ErrEmpty},
		{name: "NUL byte", in: "src/a\x00.go", err: ErrNUL},
		{name: "invalid UTF-8", in: "src/\xff.go", err: ErrInvalidUTF8},
		{name: "absolute unix", in: "/etc/passwd", err: ErrAbsolute},
		{name: "absolute windows", in: `C:\Users\a.txt`, err: ErrAbsolute},
		{name: "drive relative", in: "c:a.txt", err: ErrAbsolute},
		{name: "UNC", in: `\\server\share\a`, err: ErrAbsolute},
		{name: "escapes root", in: "../secret", err: ErrEscapesRoot},
		{name: "escapes after descent", in: "src/../../secret", err: ErrEscapesRoot},
		{name: "backslash escape", in: `src\..\..\secret`, err: ErrEscapesRoot},
		{name: "too long", in: strings.Repeat("a/", MaxLen), err: ErrTooLong},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := Normalize(c.in, c.opt)
			if !errors.Is(err, c.err) {
				t.Fatalf("Normalize(%q) error = %v, want %v", c.in, err, c.err)
			}
			if got != c.want {
				t.Fatalf("Normalize(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

// Normalizing twice must not change the result, or the server would see a
// different path from the one the client claimed.
func TestNormalizeIdempotent(t *testing.T) {
	inputs := []string{"src/a.go", `.\a\b\..\c`, "docs/cafe\u0301.md", "Stra\u00dfe/X.txt", "a/.../b"}
	for _, opt := range []Options{{}, {CaseInsensitive: true}} {
		for _, in := range inputs {
			once, err := Normalize(in, opt)
			if err != nil {
				t.Fatal(err)
			}
			twice, err := Normalize(once, opt)
			if err != nil || twice != once {
				t.Fatalf("Normalize(Normalize(%q)) = %q, %v; want %q", in, twice, err, once)
			}
		}
	}
}

func FuzzNormalize(f *testing.F) {
	for _, s := range []string{"src/a.go", "../x", `C:\x`, "a/./b/../c", "caf\u00e9"} {
		f.Add(s, false)
	}
	f.Fuzz(func(t *testing.T, in string, fold bool) {
		out, err := Normalize(in, Options{CaseInsensitive: fold})
		if err != nil {
			return
		}
		if out == "" || strings.HasPrefix(out, "/") || strings.Contains(out, "\x00") || strings.Contains(out, `\`) {
			t.Fatalf("Normalize(%q) = %q, which is not a clean relative path", in, out)
		}
		for _, seg := range strings.Split(out, "/") {
			if seg == "" || seg == "." || seg == ".." {
				t.Fatalf("Normalize(%q) = %q, which has segment %q", in, out, seg)
			}
		}
		again, err := Normalize(out, Options{CaseInsensitive: fold})
		if err != nil || again != out {
			t.Fatalf("not idempotent: %q -> %q -> %q (%v)", in, out, again, err)
		}
	})
}
