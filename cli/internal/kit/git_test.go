// SPDX-License-Identifier: Apache-2.0

package kit

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// isolateGit keeps the user's and the system's git config, and any git
// environment the tests run under, away from the test repositories.
func isolateGit(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, k := range []string{"GIT_AUTHOR_NAME", "GIT_COMMITTER_NAME"} {
		t.Setenv(k, "Test")
	}
	for _, k := range []string{"GIT_AUTHOR_EMAIL", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(k, "test@example.invalid")
	}
	for _, k := range []string{"GIT_CONFIG_COUNT", "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_CONFIG_GLOBAL"} {
		t.Setenv(k, "")
		_ = os.Unsetenv(k)
	}
}

func gitT(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// newWorktree makes a repository with one commit and a linked worktree of
// it, as zt start does. It returns the repository and the worktree.
func newWorktree(t *testing.T, setup func(repo string)) (string, string) {
	t.Helper()
	isolateGit(t)
	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	gitT(t, repo, "-c", "init.defaultBranch=main", "init", "-q")
	writeT(t, filepath.Join(repo, "README.md"), "hello\n", 0o644)
	if setup != nil {
		setup(repo)
	}
	gitT(t, repo, "add", ".")
	gitT(t, repo, "commit", "-q", "-m", "init")
	wt := filepath.Join(base, "trees", "task")
	gitT(t, repo, "worktree", "add", "-q", "-b", "zentri/task", wt, "HEAD")
	return repo, wt
}

func writeT(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

// recorder is a hook or a stand-in zentri that appends its name and
// arguments to $HOOK_LOG and exits with $<NAME>_EXIT.
func recorder(name string) string {
	return "#!/bin/sh\nprintf '%s\\n' \"" + name + " $*\" >>\"$HOOK_LOG\"\nexit ${" + strings.ToUpper(strings.ReplaceAll(name, "-", "_")) + "_EXIT:-0}\n"
}

// installT installs the hooks with a stand-in zentri whose path needs
// quoting, and returns the environment a git command in the agent's
// session runs with, plus the log the hooks write.
func installT(t *testing.T, wt string) (Git, []string, string) {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "it's zentri")
	writeT(t, exe, recorder("zentri"), 0o755)
	g, err := InstallGitHooks(context.Background(), wt, exe, os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(t.TempDir(), "hooks.log")
	env := append(os.Environ(), "HOOK_LOG="+log)
	for k, v := range g.Env {
		env = append(env, k+"="+v)
	}
	return g, env, log
}

func readLog(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return string(b)
}

// commit stages a change in wt and commits it with env.
func commit(t *testing.T, wt string, env []string, extra ...string) ([]byte, error) {
	t.Helper()
	writeT(t, filepath.Join(wt, "a.txt"), "edit\n", 0o644)
	gitT(t, wt, "add", "a.txt")
	cmd := exec.Command("git", "-C", wt, "commit", "-q", "-m", "change")
	cmd.Env = append(env, extra...)
	return cmd.CombinedOutput()
}

func TestPreCommitRunsTheRepositoryHookFirstThenZentri(t *testing.T) {
	repo, wt := newWorktree(t, nil)
	writeT(t, filepath.Join(repo, ".git", "hooks", "pre-commit"), recorder("original"), 0o755)
	g, env, log := installT(t, wt)
	if g.HooksPath != "" {
		t.Fatalf("HooksPath = %q, want empty", g.HooksPath)
	}
	if out, err := commit(t, wt, env); err != nil {
		t.Fatalf("commit: %v\n%s", err, out)
	}
	if got, want := readLog(t, log), "original \nzentri hook git pre-commit\n"; got != want {
		t.Fatalf("hooks ran %q, want %q", got, want)
	}
}

func TestAFailingRepositoryPreCommitBlocksTheCommit(t *testing.T) {
	repo, wt := newWorktree(t, nil)
	writeT(t, filepath.Join(repo, ".git", "hooks", "pre-commit"), recorder("original"), 0o755)
	_, env, log := installT(t, wt)
	head := gitT(t, wt, "rev-parse", "HEAD")
	out, err := commit(t, wt, env, "ORIGINAL_EXIT=3")
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		t.Fatalf("commit = %v, want it refused\n%s", err, out)
	}
	if got := gitT(t, wt, "rev-parse", "HEAD"); got != head {
		t.Fatalf("HEAD moved to %s", got)
	}
	if got := readLog(t, log); got != "original \n" {
		t.Fatalf("hooks ran %q; zentri must not run after the repository's hook fails", got)
	}
}

func TestZentriCannotBlockACommit(t *testing.T) {
	_, wt := newWorktree(t, nil)
	_, env, log := installT(t, wt)
	if out, err := commit(t, wt, env, "ZENTRI_EXIT=1"); err != nil {
		t.Fatalf("commit: %v\n%s", err, out)
	}
	if got := readLog(t, log); got != "zentri hook git pre-commit\n" {
		t.Fatalf("hooks ran %q", got)
	}
}

func TestHooksFollowARelativeCoreHooksPath(t *testing.T) {
	_, wt := newWorktree(t, func(repo string) {
		writeT(t, filepath.Join(repo, ".githooks", "pre-commit"), recorder("original"), 0o755)
		gitT(t, repo, "config", "core.hooksPath", ".githooks")
	})
	g, env, log := installT(t, wt)
	if g.HooksPath != ".githooks" {
		t.Fatalf("HooksPath = %q", g.HooksPath)
	}
	// The repository's core.hooksPath must not win over Zentri's override.
	if out, err := commit(t, wt, env); err != nil {
		t.Fatalf("commit: %v\n%s", err, out)
	}
	if got, want := readLog(t, log), "original \nzentri hook git pre-commit\n"; got != want {
		t.Fatalf("hooks ran %q, want %q", got, want)
	}
}

func TestPassThroughHooksKeepArgsStdinAndExitCode(t *testing.T) {
	repo, wt := newWorktree(t, nil)
	writeT(t, filepath.Join(repo, ".git", "hooks", "pre-push"),
		"#!/bin/sh\nprintf '%s|' \"$@\" >\"$HOOK_LOG\"\ncat >>\"$HOOK_LOG\"\nexit 7\n", 0o755)
	_, env, log := installT(t, wt)
	cmd := exec.Command(filepath.Join(wt, GitHooksDir, "pre-push"), "origin", "https://example.invalid/a b.git")
	cmd.Env, cmd.Stdin = env, strings.NewReader("refs/heads/x abc refs/heads/x def\n")
	err := cmd.Run()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 7 {
		t.Fatalf("pre-push = %v, want exit 7", err)
	}
	if got, want := readLog(t, log), "origin|https://example.invalid/a b.git|refs/heads/x abc refs/heads/x def\n"; got != want {
		t.Fatalf("pre-push saw %q, want %q", got, want)
	}
}

func TestAMissingOrNotExecutableHookPasses(t *testing.T) {
	repo, wt := newWorktree(t, nil)
	writeT(t, filepath.Join(repo, ".git", "hooks", "commit-msg"), "#!/bin/sh\nexit 9\n", 0o644)
	_, env, _ := installT(t, wt)
	for _, name := range []string{"commit-msg", "post-checkout"} {
		cmd := exec.Command(filepath.Join(wt, GitHooksDir, name), "x")
		cmd.Env = env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", name, err, out)
		}
	}
}

func TestInstallingTwiceChangesNothing(t *testing.T) {
	_, wt := newWorktree(t, nil)
	exe := filepath.Join(t.TempDir(), "zentri")
	install := func() Git {
		g, err := InstallGitHooks(context.Background(), wt, exe, os.Getenv)
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	first := install()
	path := filepath.Join(wt, GitHooksDir, "pre-commit")
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if again := install(); !reflect.DeepEqual(first, again) {
		t.Fatalf("second install = %+v, want %+v", again, first)
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) {
		t.Fatal("the second install rewrote pre-commit")
	}
	if before.Mode().Perm() != 0o700 {
		t.Fatalf("pre-commit mode = %v", before.Mode())
	}
	entries, err := os.ReadDir(filepath.Join(wt, GitHooksDir))
	if err != nil || len(entries) != len(clientHooks) {
		t.Fatalf("hooks dir has %d entries, %v; want %d", len(entries), err, len(clientHooks))
	}
}

func TestGitConfigEnvAppendsToTheCallersEntries(t *testing.T) {
	env := map[string]string{
		"GIT_CONFIG_COUNT": "2",
		"GIT_CONFIG_KEY_0": "safe.directory", "GIT_CONFIG_VALUE_0": "*",
		"GIT_CONFIG_KEY_1": "color.ui", "GIT_CONFIG_VALUE_1": "",
	}
	got, err := gitConfigEnv(func(k string) string { return env[k] }, "/wt/.zentri/git-hooks")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"GIT_CONFIG_COUNT": "3",
		"GIT_CONFIG_KEY_0": "safe.directory", "GIT_CONFIG_VALUE_0": "*",
		"GIT_CONFIG_KEY_1": "color.ui", "GIT_CONFIG_VALUE_1": "",
		"GIT_CONFIG_KEY_2": "core.hooksPath", "GIT_CONFIG_VALUE_2": "/wt/.zentri/git-hooks",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("env = %v, want %v", got, want)
	}

	got, err = gitConfigEnv(func(string) string { return "" }, "/wt/.zentri/git-hooks")
	if err != nil || len(got) != 3 || got["GIT_CONFIG_COUNT"] != "1" || got["GIT_CONFIG_KEY_0"] != "core.hooksPath" {
		t.Fatalf("env = %v, %v", got, err)
	}

	for _, bad := range []map[string]string{{"GIT_CONFIG_COUNT": "x"}, {"GIT_CONFIG_COUNT": "-1"}, {"GIT_CONFIG_COUNT": "1"}} {
		if _, err := gitConfigEnv(func(k string) string { return bad[k] }, "/d"); err == nil {
			t.Fatalf("gitConfigEnv(%v) succeeded", bad)
		}
	}
}
