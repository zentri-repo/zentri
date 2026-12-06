// SPDX-License-Identifier: Apache-2.0

package hook

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"zentri.dev/zentri/pkg/paths"
)

// worktree is a session's worktree with its symlinks resolved, so paths can
// be compared with it (on macOS /var is /private/var).
type worktree struct{ root string }

func openWorktree(dir string) (worktree, error) {
	if dir == "" {
		return worktree{}, errors.New("ZENTRI_WORKTREE is not set")
	}
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return worktree{}, fmt.Errorf("worktree: %w", err)
	}
	return worktree{root: root}, nil
}

// claimable maps the paths an agent named to the repository-relative paths
// Zentri claims, in order and without duplicates. A relative path is
// relative to cwd. Paths outside the worktree, under .zentri/, and under any
// .git need no claim and are dropped. A path Zentri cannot claim, such as one
// with invalid UTF-8, is left out and reported in the error.
func (w worktree) claimable(cwd string, named []string) ([]string, error) {
	var out []string
	var errs []error
	seen := map[string]bool{}
	for _, p := range named {
		rel, ok, err := w.rel(cwd, p)
		switch {
		case err != nil:
			errs = append(errs, err)
		case ok && !seen[rel]:
			seen[rel] = true
			out = append(out, rel)
		}
	}
	return out, errors.Join(errs...)
}

func (w worktree) rel(cwd, p string) (string, bool, error) {
	if !filepath.IsAbs(p) {
		p = filepath.Join(cwd, p)
	}
	rel, err := filepath.Rel(w.root, realPath(filepath.Clean(p)))
	if err != nil {
		return "", false, nil // a different volume: outside the worktree
	}
	rel = filepath.ToSlash(rel)
	if rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
		return "", false, nil
	}
	segs := strings.Split(rel, "/")
	// Compared without case: macOS and Windows file systems ignore it.
	if strings.EqualFold(segs[0], ".zentri") {
		return "", false, nil
	}
	for _, s := range segs {
		if strings.EqualFold(s, ".git") {
			return "", false, nil
		}
	}
	n, err := paths.Normalize(rel, paths.Options{})
	if err != nil {
		return "", false, fmt.Errorf("%q: %w", rel, err)
	}
	return n, true, nil
}

// realPath resolves the symlinks of the deepest ancestor of p that exists and
// appends the rest, so a file about to be created resolves like its directory.
func realPath(p string) string {
	rest := ""
	for cur := p; ; {
		if r, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Join(r, rest)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return p
		}
		rest = filepath.Join(filepath.Base(cur), rest)
		cur = parent
	}
}

// generatedDirs and generatedExts name build output and tool caches that a
// shell command leaves behind even in a repository without a .gitignore.
// post-shell skips them: claiming them only blocks other sessions' builds.
var generatedDirs = map[string]bool{
	"__pycache__": true, ".pytest_cache": true, ".mypy_cache": true, ".ruff_cache": true,
	".tox": true, "node_modules": true, ".next": true, ".turbo": true, ".gradle": true,
}

var generatedExts = map[string]bool{".pyc": true, ".pyo": true, ".class": true}

// generated reports whether a repository-relative path is build output.
func generated(rel string) bool {
	if generatedExts[strings.ToLower(filepath.Ext(rel))] || filepath.Base(rel) == ".DS_Store" {
		return true
	}
	for _, s := range strings.Split(rel, "/") {
		if generatedDirs[s] {
			return true
		}
	}
	return false
}
