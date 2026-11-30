// SPDX-License-Identifier: Apache-2.0

// Package paths normalizes repository-relative file paths and finds them in
// prose. The CLI and the coordinator share it, and the coordinator normalizes again on every request
// instead of trusting the client (ADR-0005).
//
// Symlinks are the client's job: only the client sees the worktree, so it
// resolves them before calling Normalize.
package paths

import (
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// MaxLen is the longest normalized path, in bytes, that Normalize accepts.
const MaxLen = 1024

// Errors returned by Normalize.
var (
	ErrEmpty       = errors.New("path is empty or names the repository root")
	ErrNUL         = errors.New("path contains a NUL byte")
	ErrInvalidUTF8 = errors.New("path is not valid UTF-8")
	ErrAbsolute    = errors.New("path is absolute")
	ErrEscapesRoot = errors.New("path escapes the repository root")
	ErrTooLong     = errors.New("path is too long")
)

// Options changes how Normalize treats a path.
type Options struct {
	// CaseInsensitive folds case, for projects whose files live on a
	// case-insensitive filesystem. Two paths that differ only in case then
	// claim the same file.
	CaseInsensitive bool
}

var driveLetter = regexp.MustCompile(`^[A-Za-z]:`)

// Normalize returns the canonical form of a repository-relative path:
// separators become "/", the text is Unicode NFC, "." and empty segments
// are dropped, and ".." segments are resolved. It rejects empty paths, NUL
// bytes, invalid UTF-8, absolute paths, and paths that leave the root.
func Normalize(p string, opt Options) (string, error) {
	if p == "" {
		return "", ErrEmpty
	}
	if strings.IndexByte(p, 0) >= 0 {
		return "", ErrNUL
	}
	if !utf8.ValidString(p) {
		return "", ErrInvalidUTF8
	}
	p = strings.ReplaceAll(p, `\`, "/")
	p = norm.NFC.String(p)
	if strings.HasPrefix(p, "/") || driveLetter.MatchString(p) {
		return "", ErrAbsolute
	}

	var segs []string
	for _, s := range strings.Split(p, "/") {
		switch s {
		case "", ".":
		case "..":
			if len(segs) == 0 {
				return "", ErrEscapesRoot
			}
			segs = segs[:len(segs)-1]
		default:
			segs = append(segs, s)
		}
	}
	if len(segs) == 0 {
		return "", ErrEmpty
	}
	out := strings.Join(segs, "/")
	if opt.CaseInsensitive {
		// A Caser is not safe for concurrent use, so each call makes one.
		// Folding can produce text that is no longer NFC, so normalize again.
		out = norm.NFC.String(cases.Fold().String(out))
	}
	if len(out) > MaxLen {
		return "", ErrTooLong
	}
	return out, nil
}
