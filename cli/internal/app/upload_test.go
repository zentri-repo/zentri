// SPDX-License-Identifier: Apache-2.0

package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"zentri.dev/zentri/cli/internal/local"
	"zentri.dev/zentri/pkg/launcher"
)

// uploadSession records a session of this machine whose worktree has the
// .zentri directory a launch leaves, and returns the worktree.
func (h *harness) uploadSession(id, state string) string {
	h.t.Helper()
	wt := filepath.Join(h.t.TempDir(), "task-"+short(id))
	if err := os.MkdirAll(filepath.Join(wt, ".zentri"), 0o700); err != nil {
		h.t.Fatal(err)
	}
	rec := local.Record{
		SessionID: id, IntentID: intentID, ProjectID: projectID, Summary: "task " + short(id), State: state,
		Launcher: launcher.Handle{Launcher: "fake", Name: "zentri-" + short(id), Worktree: wt, Branch: "zentri/task"},
	}
	if err := h.store().Save(rec); err != nil {
		h.t.Fatal(err)
	}
	return wt
}

// source writes a file to upload and returns its path.
func source(t *testing.T, name, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// entries lists the uploads directory of wt, through a symlink if there is
// one, or nil when it is missing or not a directory.
func entries(t *testing.T, wt string) []string {
	t.Helper()
	dir := filepath.Join(wt, ".zentri", "uploads")
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return nil
	}
	des, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, de := range des {
		out = append(out, de.Name())
	}
	return out
}

func TestUploadCopiesIntoTheSessionsUploadsAndPrintsTheAbsolutePath(t *testing.T) {
	h := newHarness(t)
	wt := h.uploadSession(sessionID, local.StateLive)
	src := source(t, "mockup.png", "PNG bytes")

	out, _, err := h.run("upload", src)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(wt, ".zentri", "uploads", "mockup.png")
	if out != want+"\n" || !filepath.IsAbs(strings.TrimSpace(out)) {
		t.Fatalf("stdout = %q, want %q", out, want)
	}
	if b, err := os.ReadFile(want); err != nil || string(b) != "PNG bytes" {
		t.Fatalf("copy = %q, %v", b, err)
	}
	if m := mode(t, filepath.Dir(want)); m != 0o700 {
		t.Fatalf("uploads mode %04o, want 0700", m)
	}
	if got := entries(t, wt); len(got) != 1 {
		t.Fatalf("uploads holds %q, want the copy alone", got)
	}
	if n := h.api.count(); n != 0 {
		t.Fatalf("zt upload made %d requests", n)
	}
}

func TestUploadPicksTheSession(t *testing.T) {
	for _, tc := range []struct {
		name, flag, env, want string // want is the session whose worktree gets the file, or an error
		other                 string // state of otherSessionID
	}{
		{name: "the only live one", other: local.StateDone, want: sessionID},
		{name: "--session by its short form", flag: "0000bb02", other: local.StateLive, want: otherSessionID},
		{name: "ZENTRI_SESSION_ID", env: otherSessionID, other: local.StateLive, want: otherSessionID},
		{name: "--session over ZENTRI_SESSION_ID", flag: sessionID, env: otherSessionID, other: local.StateLive, want: sessionID},
		{name: "none when two are live", other: local.StateLive, want: "2 live sessions on this machine; name one with zt upload SESSION"},
		{name: "not a done one", flag: otherSessionID, other: local.StateDone, want: "session 0000bb02 is done"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			wts := map[string]string{
				sessionID:      h.uploadSession(sessionID, local.StateLive),
				otherSessionID: h.uploadSession(otherSessionID, tc.other),
			}
			if tc.env != "" {
				h.env["ZENTRI_SESSION_ID"] = tc.env
			}
			args := []string{"upload", source(t, "notes.txt", "n")}
			if tc.flag != "" {
				args = append(args, "--session", tc.flag)
			}
			out, _, err := h.run(args...)
			wt, ok := wts[tc.want]
			if !ok {
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("err = %v, want %q", err, tc.want)
				}
				for _, wt := range wts {
					if got := entries(t, wt); got != nil {
						t.Fatalf("wrote %q", got)
					}
				}
				return
			}
			if err != nil || out != filepath.Join(wt, ".zentri", "uploads", "notes.txt")+"\n" {
				t.Fatalf("stdout = %q, err = %v", out, err)
			}
		})
	}
}

func TestUploadNamesTheCopySafely(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{".env", "env"},
		{"-rf", "rf"},
		{"..hidden", "hidden"},
		{"a b$(touch x);.txt", "a_b__touch_x__.txt"},
		{"line\nbreak.txt", "line_break.txt"},
		{"résumé.pdf", "r_sum_.pdf"},
		{"...", "upload"},
		{strings.Repeat("x", 200) + ".md", strings.Repeat("x", 97) + ".md"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			h := newHarness(t)
			wt := h.uploadSession(sessionID, local.StateLive)
			out, _, err := h.run("upload", source(t, tc.src, "data"))
			if err != nil {
				t.Fatal(err)
			}
			want := filepath.Join(wt, ".zentri", "uploads", tc.want)
			if out != want+"\n" {
				t.Fatalf("stdout = %q, want %q", out, want)
			}
			if got := entries(t, wt); len(got) != 1 || got[0] != tc.want {
				t.Fatalf("uploads holds %q", got)
			}
		})
	}
}

func TestUploadSourcePathTraversalStaysInUploads(t *testing.T) {
	h := newHarness(t)
	wt := h.uploadSession(sessionID, local.StateLive)
	src := source(t, "plan.md", "p")
	// A path through .. still names the file by its base name.
	odd := filepath.Join(filepath.Dir(src), "..", filepath.Base(filepath.Dir(src)), "plan.md")
	out, _, err := h.run("upload", odd)
	if err != nil {
		t.Fatal(err)
	}
	if out != filepath.Join(wt, ".zentri", "uploads", "plan.md")+"\n" {
		t.Fatalf("stdout = %q", out)
	}
}

func TestUploadSuffixesATakenNameAndSkipsSymlinks(t *testing.T) {
	h := newHarness(t)
	wt := h.uploadSession(sessionID, local.StateLive)
	src := source(t, "notes.txt", "second")
	dir := filepath.Join(wt, ".zentri", "uploads")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("first"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A dangling symlink at the first suffix must be passed over, not written through.
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.Symlink(outside, filepath.Join(dir, "notes-1.txt")); err != nil {
		t.Fatal(err)
	}

	out, _, err := h.run("upload", src)
	if err != nil {
		t.Fatal(err)
	}
	if out != filepath.Join(dir, "notes-2.txt")+"\n" {
		t.Fatalf("stdout = %q", out)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "notes.txt")); string(b) != "first" {
		t.Fatalf("the first upload changed to %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "notes-2.txt")); string(b) != "second" {
		t.Fatalf("the copy holds %q", b)
	}
	if _, err := os.Lstat(outside); !os.IsNotExist(err) {
		t.Fatalf("wrote through the symlink: %v", err)
	}
}

func TestUploadRefusesAnUnsafeSourceOrDestination(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, wt string) (src string)
		want  string
	}{
		{
			name: "a symlink source",
			setup: func(t *testing.T, _ string) string {
				target := source(t, "real.txt", "r")
				link := filepath.Join(t.TempDir(), "link.txt")
				if err := os.Symlink(target, link); err != nil {
					t.Fatal(err)
				}
				return link
			},
			want: "is a symlink",
		},
		{
			name:  "a directory source",
			setup: func(t *testing.T, _ string) string { return t.TempDir() },
			want:  "is not a regular file",
		},
		{
			name:  "a missing source",
			setup: func(t *testing.T, _ string) string { return filepath.Join(t.TempDir(), "gone.txt") },
			want:  "no such file",
		},
		{
			name: "a source over 50 MiB",
			setup: func(t *testing.T, _ string) string {
				p := source(t, "big.bin", "")
				if err := os.Truncate(p, 50<<20+1); err != nil {
					t.Fatal(err)
				}
				return p
			},
			want: "over the 50 MiB upload limit",
		},
		{
			name: "a symlinked uploads directory",
			setup: func(t *testing.T, wt string) string {
				if err := os.Symlink(t.TempDir(), filepath.Join(wt, ".zentri", "uploads")); err != nil {
					t.Fatal(err)
				}
				return source(t, "a.txt", "a")
			},
			want: "is a symlink; zt upload writes only into a real directory",
		},
		{
			name: "an uploads file",
			setup: func(t *testing.T, wt string) string {
				if err := os.WriteFile(filepath.Join(wt, ".zentri", "uploads"), nil, 0o600); err != nil {
					t.Fatal(err)
				}
				return source(t, "a.txt", "a")
			},
			want: "is not a directory",
		},
		{
			name: "a symlinked .zentri",
			setup: func(t *testing.T, wt string) string {
				elsewhere := t.TempDir()
				if err := os.Mkdir(filepath.Join(elsewhere, "uploads"), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.RemoveAll(filepath.Join(wt, ".zentri")); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(elsewhere, filepath.Join(wt, ".zentri")); err != nil {
					t.Fatal(err)
				}
				return source(t, "a.txt", "a")
			},
			want: ".zentri in the worktree is a symlink",
		},
		{
			name: "a worktree without .zentri",
			setup: func(t *testing.T, wt string) string {
				if err := os.RemoveAll(filepath.Join(wt, ".zentri")); err != nil {
					t.Fatal(err)
				}
				return source(t, "a.txt", "a")
			},
			want: "the worktree has no .zentri directory",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			wt := h.uploadSession(sessionID, local.StateLive)
			src := tc.setup(t, wt)
			out, _, err := h.run("upload", src)
			if err == nil || !strings.Contains(err.Error(), tc.want) || out != "" {
				t.Fatalf("stdout = %q, err = %v, want %q", out, err, tc.want)
			}
			// Nothing lands anywhere: not in the worktree, not through a link.
			var found []string
			_ = filepath.WalkDir(filepath.Dir(wt), func(p string, de os.DirEntry, _ error) error {
				if de != nil && !de.IsDir() && de.Type()&os.ModeSymlink == 0 && filepath.Base(p) == filepath.Base(src) && p != src {
					found = append(found, p)
				}
				return nil
			})
			if len(found) != 0 {
				t.Fatalf("copied to %q", found)
			}
			if got := entries(t, wt); len(got) != 0 {
				t.Fatalf("uploads holds %q", got)
			}
		})
	}
}
