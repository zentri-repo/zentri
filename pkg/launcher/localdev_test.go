// SPDX-License-Identifier: Apache-2.0

package launcher

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// sessionID's short ID is its last eight hex digits.
const (
	sessionID = "0b6f3c1e-8d2a-4e5f-9a7b-1c2d3e4f5a6b"
	shortID   = "3e4f5a6b"
)

// fakeTmuxScript logs each call, one argument per line and "----" after the
// call. A session exists while the "alive" file does. A "fail-<subcommand>"
// file makes that subcommand print the file to stderr and exit 1.
const fakeTmuxScript = `#!/bin/sh
d=$(dirname "$0")
for a in "$@"; do printf '%s\n' "$a"; done >> "$d/log"
echo '----' >> "$d/log"
if [ -e "$d/fail-$1" ]; then cat "$d/fail-$1" >&2; exit 1; fi
case "$1" in
new-session) : > "$d/alive" ;;
has-session) [ -e "$d/alive" ] || exit 1 ;;
kill-session) rm "$d/alive" 2>/dev/null || { echo "can't find session: $3" >&2; exit 1; } ;;
attach-session|switch-client) cat ;;
esac
exit 0
`

type fakeTmux struct{ dir string }

func newFakeTmux(t *testing.T) *fakeTmux {
	t.Helper()
	f := &fakeTmux{dir: t.TempDir()}
	if err := os.WriteFile(f.bin(), []byte(fakeTmuxScript), 0o755); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fakeTmux) bin() string { return filepath.Join(f.dir, "tmux") }

func (f *fakeTmux) fail(t *testing.T, subcommand, stderr string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.dir, "fail-"+subcommand), []byte(stderr), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (f *fakeTmux) calls(t *testing.T) [][]string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(f.dir, "log"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var calls [][]string
	var call []string
	for _, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
		if line == "----" {
			calls = append(calls, call)
			call = nil
			continue
		}
		call = append(call, line)
	}
	return calls
}

type env struct {
	l    *LocalDev
	tmux *fakeTmux
	repo string // top of a git repo with one commit, named "my-repo"
	root string // worktree root, not yet created
}

// setup configures NewLocalDev the way the CLI and e2e do, through the
// environment, and keeps git away from the user's config.
func setup(t *testing.T) env {
	t.Helper()
	isolateGit(t)
	e := env{tmux: newFakeTmux(t), repo: newRepo(t), root: filepath.Join(t.TempDir(), "worktrees")}
	t.Setenv("ZENTRI_TMUX", e.tmux.bin())
	t.Setenv("ZENTRI_WORKTREE_ROOT", e.root)
	e.l = NewLocalDev()
	return e
}

func isolateGit(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("TMUX", "")
}

func newRepo(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "my-repo")
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sub", "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitT(t, dir, "-c", "init.defaultBranch=main", "init", "-q")
	gitT(t, dir, "add", ".")
	gitT(t, dir, "-c", "user.name=Zentri Test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false",
		"commit", "-q", "-m", "initial")
	return dir
}

func gitT(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func zentriBranches(t *testing.T, repo string) string {
	t.Helper()
	return gitT(t, repo, "branch", "--list", "zentri/*", "--format=%(refname:short)")
}

func handle(name string) Handle {
	return Handle{Launcher: "local-dev", Name: name}
}

func assertCalls(t *testing.T, got, want [][]string) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("tmux calls:\n got %q\nwant %q", got, want)
	}
}

func TestLaunchCreatesWorktreeAndSession(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	spec := Spec{
		SessionID:    sessionID,
		Slug:         "ENG-123: Fix login!",
		RepoDir:      filepath.Join(e.repo, "sub"),
		AgentCommand: []string{"claude", "--model", "opus"},
		Env:          map[string]string{"ZENTRI_TOKEN_FILE": "/run/zt/token", "ZENTRI_SERVER_URL": "http://127.0.0.1:8080"},
		Sidecar:      []string{"zt", "session", "keepalive", sessionID},
	}
	h, err := e.l.Launch(ctx, spec)
	if err != nil {
		t.Fatal(err)
	}

	wt := filepath.Join(e.root, "my-repo", "eng-123-fix-login-"+shortID)
	want := Handle{Launcher: "local-dev", Name: "zentri-" + shortID, Worktree: wt, Branch: "zentri/eng-123-fix-login-" + shortID, Base: "main"}
	if h != want {
		t.Fatalf("handle = %+v, want %+v", h, want)
	}
	if got := gitT(t, wt, "rev-parse", "--abbrev-ref", "HEAD"); got != want.Branch {
		t.Fatalf("worktree is on %q, want %q", got, want.Branch)
	}
	if _, err := os.Stat(filepath.Join(wt, "sub", "README.md")); err != nil {
		t.Fatalf("worktree lacks the committed file: %v", err)
	}
	for _, dir := range []string{e.root, filepath.Join(e.root, "my-repo")} {
		if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o700 {
			t.Fatalf("%s: mode %v, err %v; want 0700", dir, fi.Mode().Perm(), err)
		}
	}

	envFlags := []string{
		"-e", "ZENTRI_SERVER_URL=http://127.0.0.1:8080",
		"-e", "ZENTRI_SESSION_ID=" + sessionID,
		"-e", "ZENTRI_TOKEN_FILE=/run/zt/token",
		"-e", "ZENTRI_WORKTREE=" + wt,
	}
	assertCalls(t, e.tmux.calls(t), [][]string{
		slices.Concat([]string{"new-session", "-d", "-s", "zentri-" + shortID, "-c", wt}, envFlags,
			[]string{"--", "claude", "--model", "opus"}),
		slices.Concat([]string{"new-window", "-d", "-t", "=zentri-" + shortID + ":", "-n", "zentri", "-c", wt}, envFlags,
			[]string{"--", "zt", "session", "keepalive", sessionID}),
	})

	if alive, err := e.l.Alive(ctx, h); err != nil || !alive {
		t.Fatalf("Alive after Launch = %v, %v; want true", alive, err)
	}
	if err := e.l.Stop(ctx, h); err != nil {
		t.Fatal(err)
	}
	if alive, err := e.l.Alive(ctx, h); err != nil || alive {
		t.Fatalf("Alive after Stop = %v, %v; want false", alive, err)
	}
	if err := e.l.Stop(ctx, h); err != nil {
		t.Fatalf("second Stop: %v", err)
	}
	if _, err := os.Stat(wt); err != nil {
		t.Fatalf("Stop removed the worktree: %v", err)
	}
	if got := zentriBranches(t, e.repo); got != want.Branch {
		t.Fatalf("branches after Stop = %q, want %q", got, want.Branch)
	}

	before := len(e.tmux.calls(t))
	if _, err := e.l.Launch(ctx, spec); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("relaunch into the same worktree: err = %v, want fs.ErrExist", err)
	}
	if after := len(e.tmux.calls(t)); after != before {
		t.Fatalf("relaunch reached tmux: %d new calls", after-before)
	}
}

func TestLaunchExecsALoneArgumentWithoutAShell(t *testing.T) {
	e := setup(t)
	upper := strings.ToUpper(sessionID)
	h, err := e.l.Launch(t.Context(), Spec{SessionID: upper, RepoDir: e.repo, AgentCommand: []string{"/opt/my agent/claude"}})
	if err != nil {
		t.Fatal(err)
	}
	wt := filepath.Join(e.root, "my-repo", "task-"+shortID)
	if h.Name != "zentri-"+shortID || h.Worktree != wt {
		t.Fatalf("handle = %+v", h)
	}
	assertCalls(t, e.tmux.calls(t), [][]string{{
		"new-session", "-d", "-s", "zentri-" + shortID, "-c", wt,
		"-e", "ZENTRI_SESSION_ID=" + upper, "-e", "ZENTRI_WORKTREE=" + wt,
		"--", "/usr/bin/env", "--", "/opt/my agent/claude",
	}})
}

func TestLaunchEscapesTmuxSyntax(t *testing.T) {
	e := setup(t)
	e.l.WorktreeRoot = filepath.Join(t.TempDir(), "wt#1")
	_, err := e.l.Launch(t.Context(), Spec{
		SessionID:    sessionID,
		RepoDir:      e.repo,
		AgentCommand: []string{"sh", "-c", "echo hi;"},
		Env:          map[string]string{"NOTE": "a;b;"},
	})
	if err != nil {
		t.Fatal(err)
	}
	wt := filepath.Join(e.l.WorktreeRoot, "my-repo", "task-"+shortID)
	assertCalls(t, e.tmux.calls(t), [][]string{{
		"new-session", "-d", "-s", "zentri-" + shortID, "-c", strings.ReplaceAll(wt, "#", "##"),
		"-e", `NOTE=a;b\;`, "-e", "ZENTRI_SESSION_ID=" + sessionID, "-e", "ZENTRI_WORKTREE=" + wt,
		"--", "sh", "-c", `echo hi\;`,
	}})
}

func TestLaunchSanitizesSlug(t *testing.T) {
	e := setup(t)
	cases := []struct{ slug, want string }{
		{"ENG-123", "eng-123"},
		{"Fix the  login bug!!", "fix-the-login-bug"},
		{"--leading and trailing--", "leading-and-trailing"},
		{"feature/auth..login", "feature-auth-login"},
		{"Ünïcödé café", "n-c-d-caf"},
		{"", "task"},
		{"!!!", "task"},
		{strings.Repeat("a", 50), strings.Repeat("a", 40)},
		{strings.Repeat("a", 39) + " b", strings.Repeat("a", 39)},
	}
	for i, c := range cases {
		t.Run(c.slug, func(t *testing.T) {
			id := fmt.Sprintf("%08x", i)
			h, err := e.l.Launch(t.Context(), Spec{
				SessionID:    "00000000-0000-4000-8000-0000" + id,
				Slug:         c.slug,
				RepoDir:      e.repo,
				AgentCommand: []string{"claude"},
			})
			if err != nil {
				t.Fatal(err)
			}
			if want := "zentri/" + c.want + "-" + id; h.Branch != want {
				t.Fatalf("branch = %q, want %q", h.Branch, want)
			}
		})
	}
}

func TestLaunchRollsBackWhenTmuxFails(t *testing.T) {
	for _, sub := range []string{"new-session", "new-window"} {
		t.Run(sub, func(t *testing.T) {
			e := setup(t)
			e.tmux.fail(t, sub, "fake tmux: "+sub+" failed\n\n")
			spec := Spec{SessionID: sessionID, RepoDir: e.repo, AgentCommand: []string{"claude"}, Sidecar: []string{"zt", "keepalive"}}
			_, err := e.l.Launch(t.Context(), spec)
			if err == nil {
				t.Fatal("Launch succeeded")
			}
			// A failed rollback would join a second line onto the error.
			if msg := err.Error(); !strings.HasSuffix(msg, "fake tmux: "+sub+" failed") || strings.Contains(msg, "\n") {
				t.Fatalf("error = %q, want the trimmed tmux stderr and nothing else", msg)
			}
			assertRolledBack(t, e)
			if alive, err := e.l.Alive(t.Context(), handle("zentri-"+shortID)); err != nil || alive {
				t.Fatalf("Alive = %v, %v; want the session gone", alive, err)
			}

			if err := os.Remove(filepath.Join(e.tmux.dir, "fail-"+sub)); err != nil {
				t.Fatal(err)
			}
			if _, err := e.l.Launch(t.Context(), spec); err != nil {
				t.Fatalf("retry after rollback: %v", err)
			}
		})
	}
}

// assertRolledBack checks that a failed Launch left no worktree or branch.
func assertRolledBack(t *testing.T, e env) {
	t.Helper()
	wt := filepath.Join(e.root, "my-repo", "task-"+shortID)
	if _, err := os.Lstat(wt); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("worktree still exists: %v", err)
	}
	if got := zentriBranches(t, e.repo); got != "" {
		t.Fatalf("branches left behind: %q", got)
	}
	if got := gitT(t, e.repo, "worktree", "list", "--porcelain"); strings.Count(got, "worktree ") != 1 {
		t.Fatalf("git still lists the worktree:\n%s", got)
	}
}

func TestLaunchPreparesTheWorktreeBeforeTheAgent(t *testing.T) {
	e := setup(t)
	wt := filepath.Join(e.root, "my-repo", "task-"+shortID)
	var prepared []string
	spec := Spec{
		SessionID:    sessionID,
		RepoDir:      e.repo,
		AgentCommand: []string{"claude", "--model", "opus"},
		Prompt:       "fix the login bug",
		Env:          map[string]string{"ZENTRI_SERVER": "http://127.0.0.1:8080"},
		Sidecar:      []string{"zt", "heartbeat"},
		Prepare: func(_ context.Context, worktree string) (map[string]string, []string, error) {
			prepared = append(prepared, worktree)
			if _, err := os.Stat(filepath.Join(worktree, "sub", "README.md")); err != nil {
				t.Errorf("Prepare ran before the checkout: %v", err)
			}
			if calls := e.tmux.calls(t); calls != nil {
				t.Errorf("tmux ran before Prepare: %q", calls)
			}
			return map[string]string{"GIT_CONFIG_COUNT": "1", "GIT_CONFIG_KEY_0": "core.hooksPath"},
				[]string{"--plugin-dir", worktree + "/.zentri/claude-code"}, nil
		},
	}
	if _, err := e.l.Launch(t.Context(), spec); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(prepared, []string{wt}) {
		t.Fatalf("Prepare ran in %q, want once in %q", prepared, wt)
	}
	env := []string{
		"-e", "GIT_CONFIG_COUNT=1",
		"-e", "GIT_CONFIG_KEY_0=core.hooksPath",
		"-e", "ZENTRI_SERVER=http://127.0.0.1:8080",
		"-e", "ZENTRI_SESSION_ID=" + sessionID,
		"-e", "ZENTRI_WORKTREE=" + wt,
	}
	assertCalls(t, e.tmux.calls(t), [][]string{
		slices.Concat([]string{"new-session", "-d", "-s", "zentri-" + shortID, "-c", wt}, env,
			[]string{"--", "claude", "--model", "opus", "--plugin-dir", wt + "/.zentri/claude-code", "fix the login bug"}),
		slices.Concat([]string{"new-window", "-d", "-t", "=zentri-" + shortID + ":", "-n", "zentri", "-c", wt}, env,
			[]string{"--", "zt", "heartbeat"}),
	})
}

func TestLaunchPutsThePromptLastWithoutPrepare(t *testing.T) {
	e := setup(t)
	if _, err := e.l.Launch(t.Context(), Spec{SessionID: sessionID, RepoDir: e.repo, AgentCommand: []string{"agent"}, Prompt: "go"}); err != nil {
		t.Fatal(err)
	}
	calls := e.tmux.calls(t)
	if len(calls) != 1 || !slices.Equal(calls[0][len(calls[0])-3:], []string{"--", "agent", "go"}) {
		t.Fatalf("tmux calls = %q, want the agent run as [agent go]", calls)
	}
}

func TestLaunchRollsBackWhenPrepareFails(t *testing.T) {
	token := "zt_s_" + strings.Repeat("A1b2C", 8)
	cases := []struct {
		name    string
		env     map[string]string
		args    []string
		err     error
		wantErr error
	}{
		{name: "Prepare fails", err: errors.New("disk full"), wantErr: nil},
		{name: "token in env", env: map[string]string{"OPENCODE_CONFIG_CONTENT": `{"key":"` + token + `"}`}, wantErr: ErrTokenInSpec},
		{name: "token in args", args: []string{"--header", "Bearer " + token}, wantErr: ErrTokenInSpec},
		{name: "bad env key", env: map[string]string{"git-config": "x"}, wantErr: ErrInvalidSpec},
		{name: "env key Env sets", env: map[string]string{"ZENTRI_SERVER": "http://elsewhere"}, wantErr: ErrInvalidSpec},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := setup(t)
			spec := Spec{
				SessionID:    sessionID,
				RepoDir:      e.repo,
				AgentCommand: []string{"claude"},
				Prompt:       "go",
				Env:          map[string]string{"ZENTRI_SERVER": "http://127.0.0.1:8080"},
				Prepare: func(context.Context, string) (map[string]string, []string, error) {
					return c.env, c.args, c.err
				},
			}
			_, err := e.l.Launch(t.Context(), spec)
			switch {
			case err == nil:
				t.Fatal("Launch succeeded")
			case c.wantErr != nil && !errors.Is(err, c.wantErr):
				t.Fatalf("err = %v, want %v", err, c.wantErr)
			case c.err != nil && !errors.Is(err, c.err):
				t.Fatalf("err = %v, want it to wrap %v", err, c.err)
			case strings.Contains(err.Error(), "A1b2C"):
				t.Fatalf("error leaks the token: %v", err)
			case strings.Contains(err.Error(), "\n"):
				t.Fatalf("the rollback failed too: %v", err)
			}
			if calls := e.tmux.calls(t); calls != nil {
				t.Fatalf("tmux ran: %q", calls)
			}
			assertRolledBack(t, e)
		})
	}
}

func TestLaunchRefusesTokens(t *testing.T) {
	token := "zt_u_" + strings.Repeat("A1b2C", 8) + "xyz"
	cases := []struct {
		name string
		edit func(*Spec)
	}{
		{"env value", func(s *Spec) { s.Env = map[string]string{"ZENTRI_TOKEN": token} }},
		{"env value with prefix", func(s *Spec) { s.Env = map[string]string{"AUTH": "Bearer zt_s_AbCd-_12"} }},
		{"invite token", func(s *Spec) { s.Env = map[string]string{"INVITE": "ztinv_AbCdEf12"} }},
		{"agent argv", func(s *Spec) { s.AgentCommand = []string{"claude", "--token=zt_a_AbCdEf12"} }},
		{"sidecar argv", func(s *Spec) { s.Sidecar = []string{"zt", "session", "keepalive", "--token", "zt_i_AbCdEf12"} }},
		{"slug", func(s *Spec) { s.Slug = "zt_u_AbCdEf12" }},
		{"prompt", func(s *Spec) { s.Prompt = "log in with zt_s_AbCdEf12" }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := setup(t)
			spec := Spec{SessionID: sessionID, RepoDir: e.repo, AgentCommand: []string{"claude"}}
			c.edit(&spec)
			_, err := e.l.Launch(t.Context(), spec)
			if !errors.Is(err, ErrTokenInSpec) {
				t.Fatalf("err = %v, want ErrTokenInSpec", err)
			}
			if strings.Contains(err.Error(), "AbCd") || strings.Contains(err.Error(), token) {
				t.Fatalf("error leaks the token: %v", err)
			}
			if calls := e.tmux.calls(t); calls != nil {
				t.Fatalf("tmux ran: %q", calls)
			}
			if _, err := os.Stat(e.root); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("worktree root was created: %v", err)
			}
			if got := zentriBranches(t, e.repo); got != "" {
				t.Fatalf("branch created: %q", got)
			}
		})
	}

	t.Run("near misses launch", func(t *testing.T) {
		e := setup(t)
		_, err := e.l.Launch(t.Context(), Spec{
			SessionID:    sessionID,
			RepoDir:      e.repo,
			AgentCommand: []string{"claude", "zt_u_short"},
			Env:          map[string]string{"NOTE": "zt_x_AbCdEf12"},
		})
		if err != nil {
			t.Fatal(err)
		}
	})
}

func TestLaunchRejectsBadInput(t *testing.T) {
	cases := []struct {
		name string
		edit func(s *Spec, notRepo string)
		want error
	}{
		{"session ID not a UUID", func(s *Spec, _ string) { s.SessionID = "not-a-uuid" }, ErrInvalidSpec},
		{"session ID without dashes", func(s *Spec, _ string) { s.SessionID = strings.ReplaceAll(sessionID, "-", "") }, ErrInvalidSpec},
		{"no agent command", func(s *Spec, _ string) { s.AgentCommand = nil }, ErrInvalidSpec},
		{"empty agent program", func(s *Spec, _ string) { s.AgentCommand = []string{""} }, ErrInvalidSpec},
		{"empty sidecar program", func(s *Spec, _ string) { s.Sidecar = []string{"", "x"} }, ErrInvalidSpec},
		{"lowercase env key", func(s *Spec, _ string) { s.Env = map[string]string{"path": "/x"} }, ErrInvalidSpec},
		{"env key starts with a digit", func(s *Spec, _ string) { s.Env = map[string]string{"1ABC": "x"} }, ErrInvalidSpec},
		{"env key with a dash", func(s *Spec, _ string) { s.Env = map[string]string{"A-B": "x"} }, ErrInvalidSpec},
		{"env key with an equals sign", func(s *Spec, _ string) { s.Env = map[string]string{"A=B": "x"} }, ErrInvalidSpec},
		{"repo dir outside git", func(s *Spec, notRepo string) { s.RepoDir = notRepo }, ErrNotGitRepo},
		{"repo dir missing", func(s *Spec, notRepo string) { s.RepoDir = filepath.Join(notRepo, "missing") }, ErrNotGitRepo},
		{"repo without a commit", func(s *Spec, notRepo string) {
			if out, err := exec.Command("git", "init", "-q", notRepo).CombinedOutput(); err != nil {
				t.Fatalf("git init: %v: %s", err, out)
			}
			s.RepoDir = notRepo
		}, ErrNoCommits},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := setup(t)
			spec := Spec{SessionID: sessionID, RepoDir: e.repo, AgentCommand: []string{"claude"}}
			c.edit(&spec, t.TempDir())
			if _, err := e.l.Launch(t.Context(), spec); !errors.Is(err, c.want) {
				t.Fatalf("err = %v, want %v", err, c.want)
			}
			if calls := e.tmux.calls(t); calls != nil {
				t.Fatalf("tmux ran: %q", calls)
			}
		})
	}
}

func TestAliveAndStop(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	h := handle("zentri-" + shortID)

	if alive, err := e.l.Alive(ctx, h); err != nil || alive {
		t.Fatalf("Alive with no session = %v, %v; want false", alive, err)
	}
	if err := e.l.Stop(ctx, h); err != nil {
		t.Fatalf("Stop with no session: %v", err)
	}

	if err := os.WriteFile(filepath.Join(e.tmux.dir, "alive"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	e.tmux.fail(t, "kill-session", "permission denied\n")
	if err := e.l.Stop(ctx, h); err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("Stop on a live session tmux cannot kill: err = %v", err)
	}
	if !slices.ContainsFunc(e.tmux.calls(t), func(c []string) bool {
		return slices.Equal(c, []string{"kill-session", "-t", "=zentri-" + shortID})
	}) {
		t.Fatalf("Stop never sent an exact-match kill-session: %q", e.tmux.calls(t))
	}

	e.l.Tmux = filepath.Join(t.TempDir(), "no-such-tmux")
	if _, err := e.l.Alive(ctx, h); err == nil {
		t.Fatal("Alive hid a missing tmux binary as a dead session")
	}
}

func TestForeignHandlesAreRejected(t *testing.T) {
	e := setup(t)
	ctx := t.Context()
	for _, h := range []Handle{
		{Launcher: "openshell", Name: "zentri-" + shortID},
		handle("work"),
		handle("zentri-" + shortID + "-old"),
		handle("zentri-*"),
		{},
	} {
		if _, err := e.l.Alive(ctx, h); err == nil {
			t.Errorf("Alive(%+v) succeeded", h)
		}
		if err := e.l.Stop(ctx, h); err == nil {
			t.Errorf("Stop(%+v) succeeded", h)
		}
		if err := e.l.Attach(ctx, h); err == nil {
			t.Errorf("Attach(%+v) succeeded", h)
		}
		if _, err := e.l.Uncommitted(ctx, h); err == nil {
			t.Errorf("Uncommitted(%+v) succeeded", h)
		}
	}
	if calls := e.tmux.calls(t); calls != nil {
		t.Fatalf("tmux ran: %q", calls)
	}
}

func TestAttach(t *testing.T) {
	for _, c := range []struct{ tmuxEnv, sub string }{
		{"", "attach-session"},
		{"/tmp/tmux-501/default,1234,0", "switch-client"},
	} {
		t.Run(c.sub, func(t *testing.T) {
			e := setup(t)
			t.Setenv("TMUX", c.tmuxEnv)
			var out bytes.Buffer
			e.l.Stdin, e.l.Stdout = strings.NewReader("keystrokes"), &out
			if err := e.l.Attach(t.Context(), handle("zentri-"+shortID)); err != nil {
				t.Fatal(err)
			}
			if out.String() != "keystrokes" {
				t.Fatalf("tmux stdio not wired to the LocalDev: stdout = %q", out.String())
			}
			assertCalls(t, e.tmux.calls(t), [][]string{{c.sub, "-t", "=zentri-" + shortID}})
		})
	}

	t.Run("failure", func(t *testing.T) {
		e := setup(t)
		e.tmux.fail(t, "attach-session", "can't find session\n")
		var stderr bytes.Buffer
		e.l.Stderr = &stderr
		if err := e.l.Attach(t.Context(), handle("zentri-"+shortID)); err == nil {
			t.Fatal("Attach succeeded")
		}
		if !strings.Contains(stderr.String(), "can't find session") {
			t.Fatalf("tmux stderr did not reach the LocalDev: %q", stderr.String())
		}
	})
}

func TestNewLocalDevDefaults(t *testing.T) {
	cases := []struct {
		name, root, xdg, want string
	}{
		{"ZENTRI_WORKTREE_ROOT wins", "/srv/wt", "/xdg", "/srv/wt"},
		{"XDG_DATA_HOME", "", "/xdg", "/xdg/zentri/worktrees"},
		{"relative XDG_DATA_HOME is ignored", "", "rel", "HOME/.local/share/zentri/worktrees"},
		{"home", "", "", "HOME/.local/share/zentri/worktrees"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("ZENTRI_WORKTREE_ROOT", c.root)
			t.Setenv("XDG_DATA_HOME", c.xdg)
			want := strings.Replace(c.want, "HOME", home, 1)
			if got := NewLocalDev().WorktreeRoot; got != want {
				t.Fatalf("WorktreeRoot = %q, want %q", got, want)
			}
		})
	}

	t.Setenv("ZENTRI_TMUX", "")
	l := NewLocalDev()
	if l.Tmux != "tmux" || l.Git != "git" || l.Stdin != os.Stdin || l.Stdout != os.Stdout || l.Stderr != os.Stderr {
		t.Fatalf("defaults = %+v", l)
	}
	t.Setenv("ZENTRI_TMUX", "/opt/fake/tmux")
	if got := NewLocalDev().Tmux; got != "/opt/fake/tmux" {
		t.Fatalf("Tmux = %q, want $ZENTRI_TMUX", got)
	}
	if l.Name() != "local-dev" || !strings.Contains(l.Warning(), "INSECURE") {
		t.Fatalf("Name = %q, Warning = %q", l.Name(), l.Warning())
	}
}

func TestHandleJSON(t *testing.T) {
	b, err := json.Marshal(Handle{Launcher: "local-dev", Name: "zentri-" + shortID, Worktree: "/w", Branch: "zentri/x"})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"launcher":"local-dev","name":"zentri-3e4f5a6b","worktree":"/w","branch":"zentri/x"}`
	if string(b) != want {
		t.Fatalf("JSON = %s, want %s", b, want)
	}
}
