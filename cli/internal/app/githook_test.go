// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"zentri.dev/zentri/cli/internal/hook"
	"zentri.dev/zentri/cli/internal/kit"
	"zentri.dev/zentri/cli/internal/local"
)

// runAsZentri makes the test binary act as zentri, so a real git commit can
// run the real pre-commit hook end to end.
const runAsZentri = "ZENTRI_TEST_RUN_AS_ZENTRI"

func TestMain(m *testing.M) {
	if os.Getenv(runAsZentri) == "1" {
		d := SystemDeps()
		d.Keyring = nil // tests never touch this machine's keychain
		d.HookTimings = hook.DefaultTimings
		if s := os.Getenv("ZENTRI_TEST_COMMIT_DEADLINE"); s != "" {
			var err error
			if d.HookTimings.Commit, err = time.ParseDuration(s); err != nil {
				panic(err)
			}
		}
		if err := NewRoot("zentri", d).ExecuteContext(context.Background()); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(ExitCode(err))
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// gitSession is a repository with a Zentri session's worktree and its git
// hooks installed, and the environment git runs with in that session.
type gitSession struct {
	t        *testing.T
	repo, wt string
	base     string // the commit the session started from
	env      []string
}

func newGitSession(t *testing.T, server string) *gitSession {
	t.Helper()
	home := t.TempDir()
	clean := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, "GIT_") || strings.HasPrefix(kv, "ZENTRI_") || strings.HasPrefix(kv, "HOME=")
	})
	g := &gitSession{t: t, repo: filepath.Join(t.TempDir(), "repo")}
	g.env = append(clean, "HOME="+home, "XDG_CONFIG_HOME="+filepath.Join(home, ".config"), "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.invalid",
		"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.invalid")
	if err := os.MkdirAll(g.repo, 0o755); err != nil {
		t.Fatal(err)
	}
	g.git(g.repo, "-c", "init.defaultBranch=main", "init", "-q")
	g.write(filepath.Join(g.repo, "README.md"), "hello\n", 0o644)
	g.git(g.repo, "add", ".")
	g.git(g.repo, "commit", "-q", "-m", "init")
	g.wt = filepath.Join(filepath.Dir(g.repo), "trees", "task")
	g.git(g.repo, "worktree", "add", "-q", "-b", "zentri/task", g.wt, "HEAD")
	out, err := exec.Command("git", "-C", g.wt, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	g.base = strings.TrimSpace(string(out))
	g.write(filepath.Join(g.wt, ".zentri", ".gitignore"), "*\n", 0o644)
	if err := local.WriteSessionInfo(g.wt, local.SessionInfo{SessionID: sessionID, BaseCommit: g.base}); err != nil {
		t.Fatal(err)
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	inst, err := kit.InstallGitHooks(context.Background(), g.wt, exe, func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	token := filepath.Join(t.TempDir(), "session.token")
	g.write(token, fakeSessionToken+"\n", 0o600)
	g.env = append(g.env, runAsZentri+"=1", "ZENTRI_SERVER="+server, "ZENTRI_SESSION_ID="+sessionID,
		"ZENTRI_SESSION_TOKEN_FILE="+token, "ZENTRI_WORKTREE="+g.wt)
	for k, v := range inst.Env {
		g.env = append(g.env, k+"="+v)
	}
	return g
}

func (g *gitSession) git(dir string, args ...string) {
	g.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = g.env
	if out, err := cmd.CombinedOutput(); err != nil {
		g.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func (g *gitSession) write(path, content string, mode os.FileMode) {
	g.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		g.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		g.t.Fatal(err)
	}
}

// repoHook is the repository's own pre-commit: it says it ran and exits
// with $REPO_HOOK_EXIT.
func (g *gitSession) repoHook() {
	g.write(filepath.Join(g.repo, ".git", "hooks", "pre-commit"),
		"#!/bin/sh\necho 'repository pre-commit ran' >&2\nexit ${REPO_HOOK_EXIT:-0}\n", 0o755)
}

// commit stages a.txt and commits it, returning git's stderr.
func (g *gitSession) commit(extra ...string) (string, error) {
	g.t.Helper()
	g.write(filepath.Join(g.wt, "a.txt"), "edit\n", 0o644)
	g.git(g.wt, "add", "a.txt")
	cmd := exec.Command("git", "-C", g.wt, "commit", "-q", "-m", "change")
	cmd.Env = append(slices.Clone(g.env), extra...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stderr.String(), err
}

func heldByBob(path string) http.HandlerFunc {
	return reply(200, map[string]any{
		"granted": []any{},
		"denied": []any{map[string]any{"path": path, "holder": map[string]any{
			"session_id": otherSessionID, "user_id": userID, "user_handle": "bob",
			"intent_id": intentID, "intent_summary": "parser rework",
			"acquired_at": "2026-11-28T11:00:00Z", "expires_at": "2026-11-28T12:00:00Z",
		}}},
	})
}

func TestACommitOfAHeldFileWarnsAfterTheRepositoryHookAndStillCommits(t *testing.T) {
	api := newFakeAPI(t)
	api.handle("POST /v1/sessions/{id}/claims", heldByBob("a.txt"))
	g := newGitSession(t, api.srv.URL)
	g.repoHook()
	stderr, err := g.commit()
	if err != nil {
		t.Fatalf("commit: %v\n%s", err, stderr)
	}
	ran, warned := strings.Index(stderr, "repository pre-commit ran"), strings.Index(stderr, "zentri: warning: this commit changes files another session holds")
	if ran < 0 || warned < ran || !strings.Contains(stderr, "a.txt") || !strings.Contains(stderr, "@bob") {
		t.Fatalf("stderr = %q", stderr)
	}
	calls := api.find("POST", "/v1/sessions/"+sessionID+"/claims")
	if len(calls) != 1 || calls[0].Auth != "Bearer "+fakeSessionToken || calls[0].Body["already_edited"] != true ||
		fmt.Sprint(calls[0].Body["paths"]) != "[a.txt]" {
		t.Fatalf("claims = %+v", calls)
	}
	if leak.MatchString(stderr) {
		t.Fatalf("stderr leaks a token: %q", stderr)
	}
}

func TestAFailingRepositoryHookBlocksTheCommitBeforeZentriClaims(t *testing.T) {
	api := newFakeAPI(t)
	api.handle("POST /v1/sessions/{id}/claims", heldByBob("a.txt"))
	g := newGitSession(t, api.srv.URL)
	g.repoHook()
	stderr, err := g.commit("REPO_HOOK_EXIT=1")
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		t.Fatalf("commit = %v, want it refused\n%s", err, stderr)
	}
	if n := api.count(); n != 0 {
		t.Fatalf("called the coordinator %d times", n)
	}
}

func TestAnUnreachableCoordinatorLetsTheCommitThroughByTheDeadline(t *testing.T) {
	// A coordinator that takes the connection and never answers.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	conns := make(chan net.Conn, 16)
	t.Cleanup(func() {
		_ = ln.Close()
		for len(conns) > 0 {
			_ = (<-conns).Close()
		}
	})
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			select {
			case conns <- c:
			default:
				_ = c.Close()
			}
		}
	}()
	g := newGitSession(t, "http://"+ln.Addr().String())
	start := time.Now()
	stderr, err := g.commit("ZENTRI_TEST_COMMIT_DEADLINE=500ms")
	if err != nil {
		t.Fatalf("commit: %v\n%s", err, stderr)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("commit took %s", d)
	}
	for _, want := range []string{"zentri: pre-commit: could not record the changed files", "zentri: snapshot not sent: out of time"} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("stderr = %q, want %q", stderr, want)
		}
	}
}

func TestACommitSendsTheSessionsSnapshotAndPrintsItsOverlaps(t *testing.T) {
	api := newFakeAPI(t)
	api.handle("POST /v1/sessions/{id}/claims", reply(200, map[string]any{"granted": []any{}, "denied": []any{}}))
	api.handle("POST /v1/sessions/{id}/snapshots", reply(201, map[string]any{
		"snapshot_id": "01900000-0000-7000-8000-0000000000a5", "created_at": "2026-11-28T12:00:00Z", "redacted": false,
		"overlaps": []any{map[string]any{
			"kind": "overlap_symbol", "session_id": otherSessionID, "user_handle": "ben",
			"symbol": map[string]any{"kind": "func", "name": "ParseInvoice", "path": "a.txt"},
			"other":  map[string]any{"kind": "func", "name": "ParseInvoice", "path": "billing/parse.go", "source": "snapshot"},
		}},
	}))
	g := newGitSession(t, api.srv.URL)
	stderr, err := g.commit()
	if err != nil {
		t.Fatalf("commit: %v\n%s", err, stderr)
	}
	want := "zentri: overlap_symbol: your func ParseInvoice in a.txt; @ben (session 0000bb02) has func ParseInvoice in billing/parse.go\n"
	if !strings.Contains(stderr, want) {
		t.Fatalf("stderr = %q, want %q", stderr, want)
	}
	snaps := api.find("POST", "/v1/sessions/"+sessionID+"/snapshots")
	if len(snaps) != 1 || snaps[0].Auth != "Bearer "+fakeSessionToken {
		t.Fatalf("snapshots = %+v", snaps)
	}
	body := snaps[0].Body
	if body["base_commit"] != g.base || fmt.Sprint(body["numstat"]) != "[map[added:1 binary:false deleted:0 path:a.txt]]" ||
		!strings.Contains(fmt.Sprint(body["patch"]), "+edit") || body["patch_truncated"] != false || body["symbols"] == nil {
		t.Fatalf("snapshot body = %v", body)
	}
	if claims := api.find("POST", "/v1/sessions/"+sessionID+"/claims"); len(claims) != 1 {
		t.Fatalf("claims = %+v", claims)
	}
	if leak.MatchString(stderr) {
		t.Fatalf("stderr leaks a token: %q", stderr)
	}
}
