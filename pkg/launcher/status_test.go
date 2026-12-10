// SPDX-License-Identifier: Apache-2.0

package launcher

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestParseStatus(t *testing.T) {
	for name, tc := range map[string]struct {
		in   string
		want []Change
	}{
		"clean": {in: ""},
		"spaces and untracked": {
			in:   " M a b.go\x00?? new dir/c d.txt\x00",
			want: []Change{{Code: " M", Path: "a b.go"}, {Code: "??", Path: "new dir/c d.txt"}},
		},
		"rename then copy": {
			in: "R  new name.go\x00old name.go\x00C  copy.go\x00orig.go\x00 D gone.go\x00",
			want: []Change{
				{Code: "R ", Path: "new name.go", From: "old name.go"},
				{Code: "C ", Path: "copy.go", From: "orig.go"},
				{Code: " D", Path: "gone.go"},
			},
		},
		"rename in the work tree": {
			in:   "RM moved.go\x00was.go\x00",
			want: []Change{{Code: "RM", Path: "moved.go", From: "was.go"}},
		},
		"names git would quote": {
			in:   "?? tab\there\x00?? \"quoted\"\x00?? line\nbreak\x00",
			want: []Change{{Code: "??", Path: "tab\there"}, {Code: "??", Path: `"quoted"`}, {Code: "??", Path: "line\nbreak"}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := parseStatus([]byte(tc.in))
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestParseStatusRefusesGarbage(t *testing.T) {
	for name, in := range map[string]string{
		"no NUL":              "?? a.txt",
		"newline separated":   " M a.go\n M b.go\n",
		"short":               "??\x00",
		"empty path":          "?? \x00",
		"no space":            "??xa.txt\x00",
		"unknown code":        "XY a.txt\x00",
		"branch header":       "## main\x00",
		"rename without from": "R  new.go\x00",
		"rename empty from":   "R  new.go\x00\x00",
		"binary":              "\x1b[2J\x00",
		"too big":             strings.Repeat("?? a\x00", maxStatus/5+1),
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := parseStatus([]byte(in)); err == nil {
				t.Fatalf("parseStatus = %q, want an error", got)
			}
		})
	}
}

// changeLines prints changes the way the tests compare them.
func changeLines(cs []Change) []string {
	var out []string
	for _, c := range cs {
		s := c.Code + " " + c.Path
		if c.From != "" {
			s += " <- " + c.From
		}
		out = append(out, s)
	}
	slices.Sort(out)
	return out
}

func TestLocalDevUncommitted(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	h, err := e.l.Launch(ctx, Spec{SessionID: sessionID, Slug: "task", RepoDir: e.repo, AgentCommand: []string{"agent"}})
	if err != nil {
		t.Fatal(err)
	}
	wt := h.Worktree
	write := func(rel, content string) {
		t.Helper()
		p := filepath.Join(wt, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// What Prepare leaves in .zentri ignores itself.
	write(".zentri/.gitignore", "*\n")
	write(".zentri/state.json", "{}\n")
	if got, err := e.l.Uncommitted(ctx, h); err != nil || got != nil {
		t.Fatalf("Uncommitted of a clean worktree = %q, %v", got, err)
	}

	write(".gitignore", "*.log\n")
	write("old name.txt", "old\n")
	gitT(t, wt, "add", ".gitignore", "old name.txt")
	gitT(t, wt, "-c", "user.name=Agent", "-c", "user.email=agent@example.com", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "setup")
	// The user's config does not hide untracked files or add a header.
	gitT(t, wt, "config", "status.showUntrackedFiles", "no")
	gitT(t, wt, "config", "status.branch", "true")

	write("sub/README.md", "changed\n")
	write("staged file.txt", "new\n")
	gitT(t, wt, "add", "staged file.txt")
	gitT(t, wt, "mv", "old name.txt", "new name.txt")
	write("notes/a.txt", "a\n")
	write("notes/b.txt", "b\n")
	write("debug.log", "ignored\n")

	got, err := e.l.Uncommitted(ctx, h)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{" M sub/README.md", "?? notes/a.txt", "?? notes/b.txt", "A  staged file.txt", "R  new name.txt <- old name.txt"}
	if lines := changeLines(got); !slices.Equal(lines, want) {
		t.Fatalf("Uncommitted = %q, want %q", lines, want)
	}

	if err := os.RemoveAll(wt); err != nil {
		t.Fatal(err)
	}
	if got, err := e.l.Uncommitted(ctx, h); err != nil || got != nil {
		t.Fatalf("Uncommitted of a removed worktree = %q, %v", got, err)
	}
}

func TestOpenShellUncommittedWhileTheAgentRuns(t *testing.T) {
	e := setupOpenShell(t)
	h := e.launch(t)
	ctx := context.Background()
	before := len(e.calls(t))
	if got, err := e.o.Uncommitted(ctx, h); err != nil || got != nil {
		t.Fatalf("Uncommitted of a clean clone = %q, %v", got, err)
	}
	calls := e.calls(t)[before:]
	want := slices.Concat([]string{"sandbox", "exec", h.Name, "--no-tty", "--no-login-shell", "--", SandboxGit, "-C", h.Workdir}, StatusArgs)
	if len(calls) != 2 || !slices.Equal(calls[1].Args, want) {
		t.Fatalf("calls = %q, want get then %q", calls, want)
	}

	if err := os.WriteFile(filepath.Join(e.fake, "status"), []byte("?? my notes.md\x00R  b.go\x00a.go\x00"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := e.o.Uncommitted(ctx, h)
	if err != nil {
		t.Fatal(err)
	}
	if lines := changeLines(got); !slices.Equal(lines, []string{"?? my notes.md", "R  b.go <- a.go"}) {
		t.Fatalf("Uncommitted = %q", lines)
	}

	e.fail(t, "exec", "Error: × exec broke\n")
	if _, err := e.o.Uncommitted(ctx, h); err == nil || !strings.Contains(err.Error(), "exec broke") {
		t.Fatalf("Uncommitted with exec failing = %v", err)
	}
}

func TestOpenShellUncommittedAfterTheAgentExited(t *testing.T) {
	e := setupOpenShell(t)
	h := e.launch(t)
	ctx := context.Background()
	e.setPhase(t, h.Name, "Completed")
	if err := os.MkdirAll(e.sandboxFile(SandboxRoot), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.sandboxFile(SandboxHomeStatus), []byte(" M stub.txt\x00?? left over.txt\x00"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := len(e.calls(t))
	got, err := e.o.Uncommitted(ctx, h)
	if err != nil {
		t.Fatal(err)
	}
	if lines := changeLines(got); !slices.Equal(lines, []string{" M stub.txt", "?? left over.txt"}) {
		t.Fatalf("Uncommitted = %q", lines)
	}
	calls := e.calls(t)[before:]
	if subs := subcommands(calls); !slices.Equal(subs, []string{"get", "download"}) {
		t.Fatalf("calls = %v, want get and download", subs)
	}
	if args := calls[1].Args; args[3] != SandboxHomeStatus {
		t.Fatalf("download = %q", args)
	}
	if _, err := os.Stat(calls[1].Args[4]); !os.IsNotExist(err) {
		t.Fatalf("Uncommitted left the download dir: %v", err)
	}

	if err := os.WriteFile(e.sandboxFile(SandboxHomeStatus), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := e.o.Uncommitted(ctx, h); err != nil || got != nil {
		t.Fatalf("Uncommitted of a clean clone = %q, %v", got, err)
	}
}

func TestOpenShellUncommittedRefusesAHostileStatusFile(t *testing.T) {
	for name, plant := range map[string]func(t *testing.T, p string){
		"missing": func(*testing.T, string) {},
		"symlink": func(t *testing.T, p string) {
			if err := os.Symlink("/etc/passwd", p); err != nil {
				t.Fatal(err)
			}
		},
		"directory": func(t *testing.T, p string) {
			if err := os.Mkdir(p, 0o700); err != nil {
				t.Fatal(err)
			}
		},
		"oversize": func(t *testing.T, p string) {
			if err := os.WriteFile(p, bytes.Repeat([]byte("?? a\x00"), maxStatus/5+1), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"garbage": func(t *testing.T, p string) {
			if err := os.WriteFile(p, []byte("\x1b]0;owned\x07 nothing to see\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := setupOpenShell(t)
			h := e.launch(t)
			e.setPhase(t, h.Name, "Error")
			p := e.sandboxFile(SandboxHomeStatus)
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				t.Fatal(err)
			}
			plant(t, p)
			before := len(e.calls(t))
			got, err := e.o.Uncommitted(context.Background(), h)
			if err == nil {
				t.Fatalf("Uncommitted = %q, want an error", got)
			}
			if strings.Contains(err.Error(), "\x1b") {
				t.Fatalf("the error carries the sandbox's bytes: %q", err)
			}
			if subs := subcommands(e.calls(t)[before:]); !slices.Equal(subs, []string{"get", "download"}) {
				t.Fatalf("calls = %v, want only get and download", subs)
			}
			if !e.sandboxExists(h.Name) {
				t.Fatal("Uncommitted deleted the sandbox")
			}
		})
	}
}

func TestOpenShellUncommittedOfGoneSandbox(t *testing.T) {
	e := setupOpenShell(t)
	h := e.launch(t)
	if err := os.Remove(filepath.Join(e.fake, "sandboxes", h.Name)); err != nil {
		t.Fatal(err)
	}
	if got, err := e.o.Uncommitted(context.Background(), h); err != nil || got != nil {
		t.Fatalf("Uncommitted of a gone sandbox = %q, %v", got, err)
	}
}

// AgentLog downloads the terminal the agent left, and refuses what is not
// a regular file of at most maxAgentLog bytes.
func TestOpenShellAgentLog(t *testing.T) {
	e := setupOpenShell(t)
	h := e.launch(t)
	e.setPhase(t, h.Name, "Completed")
	p := e.sandboxFile(SandboxHomeLog)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("Invalid API key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := e.o.AgentLog(context.Background(), h); err != nil || string(got) != "Invalid API key\n" {
		t.Fatalf("AgentLog = %q, %v", got, err)
	}
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/passwd", p); err != nil {
		t.Fatal(err)
	}
	if got, err := e.o.AgentLog(context.Background(), h); err == nil {
		t.Fatalf("AgentLog of a symlink = %q", got)
	}
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, bytes.Repeat([]byte("x"), maxAgentLog+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := e.o.AgentLog(context.Background(), h); err == nil {
		t.Fatal("AgentLog read an oversize log")
	}
}
