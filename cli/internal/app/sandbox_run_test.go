// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"zentri.dev/zentri/cli/internal/local"
	"zentri.dev/zentri/cli/internal/sandbox"
	"zentri.dev/zentri/pkg/launcher"
	"zentri.dev/zentri/pkg/version"
)

const sandboxBranch = "zentri/task-0000bb01" // sessionID ends in 0000bb01

// fakeTmux runs new-session's command in the foreground, in its -c
// directory with its -e variables, and records the options set before it
// and its argv. Its output and exit status stand for the dead pane that
// display-message and capture-pane then report.
const fakeTmux = `#!/bin/sh
log=$(dirname "$0")/tmux.log
case "$1" in
set-option)
  while [ $# -gt 0 ] && [ "$1" != new-session ]; do printf '%s\n' "$1" >>"$log.opts"; shift; done ;;
esac
case "$1" in
display-message) [ -f "$log.status" ] || exit 1; echo "1 $(cat "$log.status")"; exit 0 ;;
capture-pane) printf '%s\n' "$*" >>"$log"; cat "$log.pane"
  [ -f "$log.status" ] && printf '\nPane is dead (status %s, Thu Dec 10 23:05:16 2026)\n' "$(cat "$log.status")"
  printf '\n\n\n'; exit 0 ;;
kill-session) printf '%s\n' "$*" >>"$log"; exit 0 ;;
new-session) printf '%s\n' "$@" >"$log.argv" ;;
*) exit 2 ;;
esac
shift
while [ $# -gt 0 ]; do
  case "$1" in
  -d) shift ;;
  -s) shift 2 ;;
  -c) dir=$2; shift 2 ;;
  -e) export "$2"; shift 2 ;;
  --) shift; break ;;
  *) exit 3 ;;
  esac
done
cd "$dir" || exit 4
"$@" >"$log.pane" 2>&1
echo $? >"$log.status"
`

// fakeAgent waits for the first heartbeat, records its arguments, and
// commits a file.
const fakeAgent = `#!/bin/sh
set -e
i=0
while [ ! -f "$BEAT_FILE" ] && [ $i -lt 500 ]; do sleep 0.02; i=$((i + 1)); done
printf '%s\n' "$@" >.zentri/agent.args
echo "agent ran"
echo work >work.txt
git add work.txt
git -c user.name=Agent -c user.email=agent@example.com -c commit.gpgsign=false commit -q -m work
`

// fakeZentriHook records each hook call that the git hooks make.
const fakeZentriHook = `#!/bin/sh
echo "$*" >>"$(dirname "$0")/zentri.log"
`

type sandboxRunEnv struct {
	h      *harness
	layout sandboxLayout
	tools  string // the fake tools' directory
	src    string // the host repository the bundle came from
	wt     string
}

func newSandboxRunEnv(t *testing.T) sandboxRunEnv {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, k := range []string{"GIT_CONFIG_COUNT", "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_CONFIG_GLOBAL"} {
		t.Setenv(k, "")
		_ = os.Unsetenv(k)
	}
	gitBin, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not installed")
	}
	dir := t.TempDir()
	e := sandboxRunEnv{h: newHarness(t), tools: filepath.Join(dir, "tools"), src: filepath.Join(dir, "src")}
	up := filepath.Join(dir, "up")
	e.layout = sandboxLayout{
		Root:       filepath.Join(dir, "sandbox"),
		Bundle:     filepath.Join(up, "repo.bundle"),
		Prompt:     filepath.Join(up, "prompt"),
		Ready:      filepath.Join(up, "ready"),
		HomeBundle: filepath.Join(dir, "sandbox", ".zentri-home.bundle"),
		HomeStatus: filepath.Join(dir, "sandbox", ".zentri-home.status"),
		HomeLog:    filepath.Join(dir, "sandbox", ".zentri-home.log"),
		PushStatus: filepath.Join(dir, "sandbox", ".zentri-push.status"),
		Zentri:     filepath.Join(e.tools, "zentri"),
		Git:        gitBin,
		Tmux:       filepath.Join(e.tools, "tmux"),
		ReadyWait:  5 * time.Second,
		Poll:       time.Millisecond,
	}
	e.wt = filepath.Join(e.layout.Root, "repo")
	for _, d := range []string{e.layout.Root, up, e.tools} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for name, script := range map[string]string{"tmux": fakeTmux, "agent": fakeAgent, "zentri": fakeZentriHook} {
		if err := os.WriteFile(filepath.Join(e.tools, name), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{
		{"-c", "init.defaultBranch=main", "init", "-q", e.src},
		{"-C", e.src, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-q", "--allow-empty", "-m", "init"},
		{"-C", e.src, "branch", sandboxBranch},
		{"-C", e.src, "bundle", "create", "--quiet", e.layout.Bundle, "refs/heads/" + sandboxBranch},
	} {
		runGitT(t, args...)
	}
	tokenFile, err := e.h.store().WriteToken(sessionID, fakeSessionToken)
	if err != nil {
		t.Fatal(err)
	}
	e.h.env["ZENTRI_SERVER"] = e.h.api.srv.URL
	e.h.env["ZENTRI_SESSION_ID"] = sessionID
	e.h.env["ZENTRI_SESSION_TOKEN_FILE"] = tokenFile
	e.h.env["ZENTRI_WORKTREE"] = e.wt
	e.h.sandbox = trustedMarker(t)
	return e
}

// ready uploads the prompt and the ready marker, as the launcher does last.
func (e sandboxRunEnv) ready(t *testing.T, prompt string) {
	t.Helper()
	if prompt != "" {
		if err := os.WriteFile(e.layout.Prompt, []byte(prompt), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(e.layout.Ready, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func (e sandboxRunEnv) run(t *testing.T, argv ...string) (string, error) {
	t.Helper()
	var stderr bytes.Buffer
	d := Deps{
		Stderr:            &stderr,
		Getenv:            func(k string) string { return e.h.env[k] },
		Now:               func() time.Time { return e.h.now },
		HeartbeatInterval: time.Millisecond,
		Sandbox:           e.h.sandbox,
	}
	err := d.sandboxRun(context.Background(), e.layout, sessionID, argv)
	if leak.MatchString(stderr.String()) {
		t.Fatalf("sandbox run printed something shaped like a secret:\n%s", stderr.String())
	}
	return stderr.String(), err
}

func trustedMarker(t *testing.T) sandbox.Marker {
	t.Helper()
	p := filepath.Join(t.TempDir(), "zentri", "sandbox")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(sandbox.MarkerText), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
	return sandbox.Marker{Path: p, Owner: os.Getuid()}
}

func runGitT(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func readT(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestSandboxRunClonesRunsTheAgentAndBundlesTheBranch(t *testing.T) {
	e := newSandboxRunEnv(t)
	beat := filepath.Join(e.tools, "beat")
	t.Setenv("BEAT_FILE", beat)
	e.h.api.handle("POST /v1/sessions/{id}/heartbeat", func(w http.ResponseWriter, r *http.Request) {
		_ = os.WriteFile(beat, nil, 0o600)
		writeReply(w, 200, map[string]any{"session": sessionFix(r.PathValue("id"), "running", intentID), "claims_extended": 0})
	})
	e.ready(t, "Fix the login page.\nKeep it short.")

	stderr, err := e.run(t, filepath.Join(e.tools, "agent"), "--fast")
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	if !strings.Contains(stderr, "tmux session zentri-0000bb01") || !strings.Contains(stderr, "bundled for zt done") {
		t.Fatalf("stderr = %q", stderr)
	}

	env := map[string]string{
		"GIT_CONFIG_COUNT":   "1",
		"GIT_CONFIG_KEY_0":   "core.hooksPath",
		"GIT_CONFIG_VALUE_0": filepath.Join(e.wt, ".zentri", "git-hooks"),
	}
	want := launcher.NewSessionArgs("zentri-0000bb01", e.wt, env,
		[]string{filepath.Join(e.tools, "agent"), "--fast", "Fix the login page.\nKeep it short."})
	// The fake prints one argument per line, and the prompt has two lines.
	if got := readT(t, filepath.Join(e.tools, "tmux.log.argv")); got != strings.Join(want, "\n")+"\n" {
		t.Fatalf("tmux argv =\n%q\nwant\n%q", got, want)
	}
	// The pane outlives the agent, so its terminal is kept, with the exit
	// status in place of tmux's "Pane is dead" line, and then the session
	// is ended.
	if got := readT(t, filepath.Join(e.tools, "tmux.log.opts")); got != "set-option\n-g\nremain-on-exit\non\n;\nset-option\n-g\nhistory-limit\n5000\n;\n" {
		t.Fatalf("tmux options = %q", got)
	}
	if got := readT(t, e.layout.HomeLog); got != "agent ran\nzentri: the agent exited with status 0.\n" {
		t.Fatalf("agent log = %q", got)
	}
	if got := readT(t, filepath.Join(e.tools, "tmux.log")); got != "capture-pane -p -J -S - -t =zentri-0000bb01:\nkill-session -t =zentri-0000bb01\n" {
		t.Fatalf("tmux calls = %q", got)
	}
	if got := readT(t, filepath.Join(e.wt, ".zentri", "agent.args")); got != "--fast\nFix the login page.\nKeep it short.\n" {
		t.Fatalf("agent args = %q", got)
	}
	if got := runGitT(t, "-C", e.wt, "rev-parse", "--abbrev-ref", "HEAD"); got != sandboxBranch {
		t.Fatalf("clone is on %q", got)
	}
	if got := runGitT(t, "-C", e.wt, "remote"); got != "" {
		t.Fatalf("clone has remotes %q", got)
	}
	if got := readT(t, filepath.Join(e.wt, ".zentri", ".gitignore")); got != "*\n" {
		t.Fatalf(".gitignore = %q", got)
	}
	if fi, err := os.Stat(filepath.Join(e.wt, uploadsDir)); err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 {
		t.Fatalf("uploads dir: %v, %v", fi, err)
	}
	// The pre-commit snapshot diffs against the clone's first commit.
	info, err := local.ReadSessionInfo(e.wt)
	if err != nil {
		t.Fatal(err)
	}
	if base := runGitT(t, "-C", e.src, "rev-parse", sandboxBranch); info.SessionID != sessionID || info.BaseCommit != base || !strings.HasPrefix(info.Server, "http://127.0.0.1:") {
		t.Fatalf("session.json = %+v, want session %s at base %s", info, sessionID, base)
	}
	if got := readT(t, filepath.Join(e.tools, "zentri.log")); got != "hook git pre-commit\n" {
		t.Fatalf("the zentri pre-commit hook ran as %q", got)
	}
	if got := runGitT(t, "-C", e.wt, "status", "--porcelain"); got != "" {
		t.Fatalf("status = %q, want .zentri ignored and the work committed", got)
	}
	if got := readT(t, e.layout.HomeStatus); got != "" {
		t.Fatalf("home status = %q, want none", got)
	}
	if strings.Contains(stderr, "uncommitted") {
		t.Fatalf("stderr = %q", stderr)
	}

	// The home bundle is what Stop fetches into the host branch.
	runGitT(t, "-C", e.src, "fetch", "--quiet", e.layout.HomeBundle, "refs/heads/"+sandboxBranch)
	if got := runGitT(t, "-C", e.src, "show", "FETCH_HEAD:work.txt"); got != "work" {
		t.Fatalf("work.txt in the home bundle = %q", got)
	}
	hb := e.h.api.find("POST", "/v1/sessions/"+sessionID+"/heartbeat")
	if len(hb) == 0 || hb[0].Auth != "Bearer "+fakeSessionToken {
		t.Fatalf("heartbeats = %+v", hb)
	}
}

func TestSandboxRunWithoutPrompt(t *testing.T) {
	e := newSandboxRunEnv(t)
	t.Setenv("BEAT_FILE", e.layout.Ready) // the agent need not wait
	e.ready(t, "")
	if stderr, err := e.run(t, filepath.Join(e.tools, "agent")); err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	if got := readT(t, filepath.Join(e.wt, ".zentri", "agent.args")); got != "\n" {
		t.Fatalf("agent args = %q, want none", got)
	}
}

// messyAgent commits like fakeAgent and then leaves work uncommitted. It
// plants a symlink where `zentri sandbox run` writes the status.
const messyAgent = fakeAgent + `echo more >>work.txt
echo notes >"left over.txt"
ln -s "$PLANT" ../.zentri-home.status
`

func TestSandboxRunListsUncommittedWorkForZtDone(t *testing.T) {
	e := newSandboxRunEnv(t)
	t.Setenv("BEAT_FILE", e.layout.Ready) // the agent need not wait
	plant := filepath.Join(e.tools, "planted")
	if err := os.WriteFile(plant, []byte("keep\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PLANT", plant)
	agent := filepath.Join(e.tools, "messy")
	if err := os.WriteFile(agent, []byte(messyAgent), 0o700); err != nil {
		t.Fatal(err)
	}
	e.ready(t, "")
	stderr, err := e.run(t, agent)
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	if !strings.Contains(stderr, "bundled for zt done") || !strings.Contains(stderr, "the agent left uncommitted work") {
		t.Fatalf("stderr = %q", stderr)
	}
	if fi, err := os.Lstat(e.layout.HomeStatus); err != nil || !fi.Mode().IsRegular() {
		t.Fatalf("home status: %v, %v; want a regular file in place of the symlink", fi, err)
	}
	entries := strings.Split(strings.TrimSuffix(readT(t, e.layout.HomeStatus), "\x00"), "\x00")
	slices.Sort(entries)
	if want := []string{" M work.txt", "?? left over.txt"}; !slices.Equal(entries, want) {
		t.Fatalf("home status = %q, want %q", entries, want)
	}
	if got := readT(t, plant); got != "keep\n" {
		t.Fatalf("sandbox run wrote through the symlink: %q", got)
	}
}

func TestSandboxRunRefuses(t *testing.T) {
	cases := map[string]struct {
		setup func(t *testing.T, e *sandboxRunEnv)
		want  string
	}{
		"no marker": {func(_ *testing.T, e *sandboxRunEnv) { e.h.sandbox = sandbox.Marker{} }, "not a Zentri sandbox"},
		"forged marker": {func(t *testing.T, e *sandboxRunEnv) {
			if err := os.Chmod(e.h.sandbox.Path, 0o666); err != nil {
				t.Fatal(err)
			}
		}, "lets others write it"},
		"another session": {func(_ *testing.T, e *sandboxRunEnv) {
			e.h.env["ZENTRI_SESSION_ID"] = "01900000-0000-7000-8000-00000000bb02"
		}, "is not ZENTRI_SESSION_ID"},
		"worktree outside the root": {func(_ *testing.T, e *sandboxRunEnv) {
			e.h.env["ZENTRI_WORKTREE"] = filepath.Join(e.layout.Root, "a", "b")
		}, "is not a directory in"},
		"dot worktree": {func(_ *testing.T, e *sandboxRunEnv) {
			e.h.env["ZENTRI_WORKTREE"] = filepath.Join(e.layout.Root, ".ssh")
		}, "is not a directory in"},
		"worktree exists": {func(t *testing.T, e *sandboxRunEnv) {
			if err := os.Mkdir(e.wt, 0o700); err != nil {
				t.Fatal(err)
			}
		}, "exists"},
		"never ready": {func(t *testing.T, e *sandboxRunEnv) {
			e.layout.ReadyWait = 20 * time.Millisecond
			if err := os.Remove(e.layout.Ready); err != nil {
				t.Fatal(err)
			}
		}, "did not appear"},
		"no token": {func(t *testing.T, e *sandboxRunEnv) {
			if err := os.Remove(e.h.env["ZENTRI_SESSION_TOKEN_FILE"]); err != nil {
				t.Fatal(err)
			}
		}, "session token"},
		"another session's branch": {func(t *testing.T, e *sandboxRunEnv) {
			runGitT(t, "-C", e.src, "branch", "zentri/task-deadbeef")
			runGitT(t, "-C", e.src, "bundle", "create", "--quiet", e.layout.Bundle, "refs/heads/zentri/task-deadbeef")
		}, "is not session"},
		"two branches": {func(t *testing.T, e *sandboxRunEnv) {
			runGitT(t, "-C", e.src, "bundle", "create", "--quiet", e.layout.Bundle, "refs/heads/"+sandboxBranch, "refs/heads/main")
		}, "has 2 refs"},
		"oversized prompt": {func(t *testing.T, e *sandboxRunEnv) {
			if err := os.WriteFile(e.layout.Prompt, bytes.Repeat([]byte("x"), maxPrompt+1), 0o600); err != nil {
				t.Fatal(err)
			}
		}, "at most"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			e := newSandboxRunEnv(t)
			e.ready(t, "")
			c.setup(t, &e)
			_, err := e.run(t, filepath.Join(e.tools, "agent"))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want it to mention %q", err, c.want)
			}
			if _, err := os.Stat(filepath.Join(e.tools, "tmux.log.argv")); err == nil {
				t.Fatal("the agent started")
			}
		})
	}
}

func TestSandboxRunCommand(t *testing.T) {
	h := newHarness(t)
	_, _, err := h.run("sandbox", "run", "--session", sessionID, "--", "claude")
	if err == nil || !strings.Contains(err.Error(), "not a Zentri sandbox") {
		t.Fatalf("outside a sandbox: err = %v", err)
	}
	h.sandbox = trustedMarker(t)
	if _, _, err := h.run("sandbox", "run", "--session", sessionID, "claude"); err == nil || !strings.Contains(err.Error(), "after --") {
		t.Fatalf("without --: err = %v", err)
	}
}

func TestSandboxImage(t *testing.T) {
	h := newHarness(t)
	out, _, err := h.run("sandbox", "image", "stub")
	if err != nil {
		t.Fatal(err)
	}
	if want := "zentri-agent-stub:" + launcher.ImageTag(version.Version) + "\n"; out != want {
		t.Fatalf("out = %q, want %q", out, want)
	}
	if _, _, err := h.run("sandbox", "image", "vim"); err == nil || !strings.Contains(err.Error(), "claude-code, codex, opencode, stub") {
		t.Fatalf("unknown kit: err = %v", err)
	}
}
