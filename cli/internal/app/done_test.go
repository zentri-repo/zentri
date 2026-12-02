// SPDX-License-Identifier: Apache-2.0

package app

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"zentri.dev/zentri/cli/internal/forge"
	"zentri.dev/zentri/cli/internal/local"
	"zentri.dev/zentri/pkg/launcher"
)

// requireUntouched fails unless the session is as zt start left it: live
// here and on the coordinator, its agent running, its token in place.
func requireUntouched(t *testing.T, h *harness, l *fakeLauncher) {
	t.Helper()
	if st := h.api.find("POST", "/v1/sessions/"+sessionID+"/status"); len(st) != 1 {
		t.Fatalf("status calls = %+v, want only zt start's", st)
	}
	if len(l.stopped) != 0 {
		t.Fatalf("stopped = %+v", l.stopped)
	}
	if _, err := os.Stat(h.store().TokenPath(sessionID)); err != nil {
		t.Fatalf("the session token: %v", err)
	}
	if recs, _ := h.store().List(); len(recs) != 1 || recs[0].State != local.StateLive {
		t.Fatalf("records = %+v", recs)
	}
}

func TestDoneRefusesUncommittedWorkAndChangesNothing(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.serveNewTask()
	if _, _, err := h.run("start", prompt); err != nil {
		t.Fatal(err)
	}
	changes := []launcher.Change{
		{Code: " M", Path: "sub/README.md"},
		{Code: "R ", Path: "new name.go", From: "old name.go"},
		{Code: "??", Path: "evil\x1b]0;owned\x07.txt"},
	}
	for i := range 50 {
		changes = append(changes, launcher.Change{Code: "??", Path: fmt.Sprintf("gen/%02d.txt", i)})
	}
	h.launch.uncommitted = changes

	out, _, err := h.run("done")
	if err == nil {
		t.Fatal("zt done ended a session with uncommitted work")
	}
	if code := ExitCode(err); code != ExitUncommitted {
		t.Fatalf("exit code = %d, want %d", code, ExitUncommitted)
	}
	want := []string{
		"session 0000bb01 has work that no commit holds, so zt done changed nothing:",
		"   M sub/README.md",
		"  R  old name.go -> new name.go",
		`  ?? "evil\x1b]0;owned\a.txt"`,
	}
	for i := range 47 {
		want = append(want, fmt.Sprintf("  ?? gen/%02d.txt", i))
	}
	want = append(want, "  and 3 more",
		"Commit or remove these files in /work/trees/repo/task-0000bb01, then rerun zt done 0000bb01.")
	if got := err.Error(); got != strings.Join(want, "\n") {
		t.Fatalf("err =\n%s\nwant\n%s", got, strings.Join(want, "\n"))
	}
	if out != "" {
		t.Fatalf("stdout = %q", out)
	}
	requireUntouched(t, h, h.launch)

	// Once the work is committed, zt done ends the session.
	h.launch.uncommitted = nil
	if _, _, err := h.run("done"); err != nil {
		t.Fatal(err)
	}
	if len(h.launch.stopped) != 1 {
		t.Fatalf("stopped = %+v", h.launch.stopped)
	}
}

func TestDoneRefusesWhenItCannotTellWhatIsUncommitted(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.serveNewTask()
	if _, _, err := h.run("start", prompt); err != nil {
		t.Fatal(err)
	}
	h.launch.uncommittedErr = errors.New("git status broke")
	_, _, err := h.run("done")
	if err == nil || !strings.Contains(err.Error(), "zt done changed nothing") || !strings.Contains(err.Error(), "git status broke") {
		t.Fatalf("err = %v", err)
	}
	if code := ExitCode(err); code != ExitError {
		t.Fatalf("exit code = %d, want %d", code, ExitError)
	}
	requireUntouched(t, h, h.launch)
}

func TestDoneRefusesUncommittedWorkInASandbox(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.serveNewTask()
	if _, _, err := h.run("start", prompt, "--launcher", "openshell"); err != nil {
		t.Fatal(err)
	}
	h.shell.uncommitted = []launcher.Change{{Code: "??", Path: "notes.md"}}

	_, _, err := h.run("done")
	if ExitCode(err) != ExitUncommitted || !strings.HasSuffix(err.Error(), "\n  ?? notes.md\n"+
		"Commit or remove these files in /sandbox/repo in sandbox zentri-0000bb01, then rerun zt done 0000bb01. "+
		"zt attach 0000bb01 takes you to the agent.") {
		t.Fatalf("err = %v", err)
	}
	requireUntouched(t, h, h.shell.fakeLauncher)

	// Once the agent has exited, nothing in the sandbox can commit.
	h.shell.alive = false
	_, _, err = h.run("done")
	if ExitCode(err) != ExitUncommitted || !strings.HasSuffix(err.Error(), "\n  ?? notes.md\n"+
		"The agent has exited, so nothing can commit these files in sandbox zentri-0000bb01 now. "+
		"openshell sandbox download zentri-0000bb01 /sandbox/repo/PATH DIR copies one out. "+
		"zt done --discard 0000bb01 drops them, brings the commits on branch zentri/task-0000bb01 home, "+
		"and ends the session.") {
		t.Fatalf("err = %v", err)
	}
	requireUntouched(t, h, h.shell.fakeLauncher)
}

// exitedSandbox starts a session in a sandbox whose agent has exited and
// left notes.md uncommitted.
func exitedSandbox(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	h.login()
	h.serveNewTask()
	if _, _, err := h.run("start", prompt, "--launcher", "openshell"); err != nil {
		t.Fatal(err)
	}
	h.shell.uncommitted = []launcher.Change{{Code: "??", Path: "notes.md"}}
	h.shell.alive = false
	return h
}

// requireEnded checks that zt done ended the session and stopped its
// sandbox, which drops the sandbox's files.
func requireEnded(t *testing.T, h *harness, out string) {
	t.Helper()
	if st := h.api.find("POST", "/v1/sessions/"+sessionID+"/status"); len(st) != 2 || st[1].Body["status"] != "done" {
		t.Fatalf("status calls = %+v, want running then done", st)
	}
	if len(h.shell.stopped) != 1 {
		t.Fatalf("stopped = %+v, want the sandbox", h.shell.stopped)
	}
	if recs, _ := h.store().List(); len(recs) != 1 || recs[0].State != local.StateDone {
		t.Fatalf("records = %+v", recs)
	}
	if !strings.Contains(out, "zt dropped the uncommitted work with the sandbox.\n") {
		t.Fatalf("done output does not say the work was dropped:\n%s", out)
	}
}

func TestDoneDiscardDropsAnExitedSandboxsWorkAfterAYes(t *testing.T) {
	h := exitedSandbox(t)
	h.tty, h.stdin = true, "y\n"

	out, errOut, err := h.run("done", "--discard")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(errOut, "  ?? notes.md\n"+
		"Drop these files, bring branch zentri/task-0000bb01 home, and end session 0000bb01? [y/N] ") {
		t.Fatalf("stderr = %q, want the files and the question", errOut)
	}
	requireEnded(t, h, out)
}

func TestDoneDiscardChangesNothingWithoutAYes(t *testing.T) {
	for _, answer := range []string{"n\n", "\n", "", "yep\n"} {
		h := exitedSandbox(t)
		h.tty, h.stdin = true, answer
		_, errOut, err := h.run("done", "--discard")
		if err != nil || !strings.HasSuffix(errOut, "[y/N] Nothing changed.\n") {
			t.Fatalf("answer %q: err = %v, stderr = %q", answer, err, errOut)
		}
		requireUntouched(t, h, h.shell.fakeLauncher)
	}
}

func TestDoneDiscardWithoutATerminalNeedsYes(t *testing.T) {
	h := exitedSandbox(t)
	h.stdin = "y\n" // a pipe never answers for the user

	_, _, err := h.run("done", "--discard")
	if ExitCode(err) != ExitDecision || !strings.Contains(err.Error(), "rerun with --yes") {
		t.Fatalf("err = %v, want exit %d asking for --yes", err, ExitDecision)
	}
	requireUntouched(t, h, h.shell.fakeLauncher)

	out, errOut, err := h.run("done", "--discard", "--yes")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(errOut, "  ?? notes.md\n") || strings.Contains(errOut, "[y/N]") {
		t.Fatalf("stderr = %q, want the files and no question", errOut)
	}
	requireEnded(t, h, out)
}

func TestDoneDiscardNeverDropsWorkThatCanStillBeCommitted(t *testing.T) {
	h := exitedSandbox(t)
	h.shell.alive = true
	_, _, err := h.run("done", "--discard", "--yes")
	if ExitCode(err) != ExitUncommitted || !strings.HasSuffix(err.Error(),
		"zt attach 0000bb01 takes you to the agent. --discard drops work only in a sandbox whose agent has exited.") {
		t.Fatalf("running agent: err = %v", err)
	}
	requireUntouched(t, h, h.shell.fakeLauncher)

	// The agent's state is unknown, which is not the same as exited.
	h.shell.aliveErr = errors.New("openshell is not answering")
	if _, _, err := h.run("done", "--discard", "--yes"); ExitCode(err) != ExitUncommitted {
		t.Fatalf("unknown agent: err = %v", err)
	}
	requireUntouched(t, h, h.shell.fakeLauncher)

	h = newHarness(t)
	h.login()
	h.serveNewTask()
	if _, _, err := h.run("start", prompt); err != nil {
		t.Fatal(err)
	}
	h.launch.uncommitted = []launcher.Change{{Code: " M", Path: "main.go"}}
	if _, _, err := h.run("done", "--discard", "--yes"); ExitCode(err) != ExitUncommitted {
		t.Fatalf("local worktree: err = %v", err)
	}
	requireUntouched(t, h, h.launch)
}

func TestDoneYesNeedsDiscard(t *testing.T) {
	h := exitedSandbox(t)
	if _, _, err := h.run("done", "--yes"); err == nil || !strings.Contains(err.Error(), "give --discard too") {
		t.Fatalf("err = %v", err)
	}
	requireUntouched(t, h, h.shell.fakeLauncher)
}

const branch = "zentri/task-0000bb01"

// pushRepo makes a repository whose origin is a bare repository on disk,
// and a linked worktree on the session's branch with one commit more than
// main. It returns the worktree, the bare repository and the branch's
// commit.
func pushRepo(t *testing.T) (wt, bare, head string) {
	t.Helper()
	isolateGit(t)
	for k, v := range map[string]string{"GIT_AUTHOR_NAME": "Test", "GIT_AUTHOR_EMAIL": "test@example.invalid", "GIT_COMMITTER_NAME": "Test", "GIT_COMMITTER_EMAIL": "test@example.invalid"} {
		t.Setenv(k, v)
	}
	dir := t.TempDir()
	repo, bare := filepath.Join(dir, "repo"), filepath.Join(dir, "origin.git")
	wt = filepath.Join(dir, "trees", "task-0000bb01")
	runGitT(t, "-c", "init.defaultBranch=main", "init", "-q", repo)
	runGitT(t, "-C", repo, "commit", "-q", "--allow-empty", "-m", "init")
	runGitT(t, "init", "-q", "--bare", bare)
	runGitT(t, "-C", repo, "remote", "add", "origin", bare)
	runGitT(t, "-C", repo, "push", "-q", "origin", "main")
	runGitT(t, "-C", repo, "worktree", "add", "-q", "-b", branch, wt, "HEAD")
	runGitT(t, "-C", wt, "commit", "-q", "--allow-empty", "-m", "the agent's work")
	return wt, bare, runGitT(t, "-C", wt, "rev-parse", "HEAD")
}

// remoteHead returns the commit of the branch in the bare repository, or ""
// when it has none.
func remoteHead(t *testing.T, bare string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", bare, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// startPushable starts a session whose fake worktree is a real one with an
// origin.
func startPushable(t *testing.T) (h *harness, wt, bare, head string) {
	t.Helper()
	wt, bare, head = pushRepo(t)
	h = newHarness(t)
	h.login()
	h.serveNewTask()
	h.launch.worktree, h.launch.base = wt, "main"
	if _, _, err := h.run("start", prompt); err != nil {
		t.Fatal(err)
	}
	return h, wt, bare, head
}

func TestDonePushesTheBranch(t *testing.T) {
	h, wt, bare, head := startPushable(t)
	out, _, err := h.run("done", "--push")
	if err != nil {
		t.Fatal(err)
	}
	if got := remoteHead(t, bare); got != head {
		t.Fatalf("origin has %s at %q, want %s", branch, got, head)
	}
	if got := runGitT(t, "-C", wt, "rev-parse", "--abbrev-ref", branch+"@{upstream}"); got != "origin/"+branch {
		t.Fatalf("upstream = %q", got)
	}
	if !strings.HasSuffix(out, "  worktree  "+wt+"\nzt pushed branch "+branch+" to origin.\n") {
		t.Fatalf("stdout =\n%s", out)
	}
	if len(h.launch.stopped) != 1 || len(h.forge.remotes) != 0 {
		t.Fatalf("stopped = %+v, forge calls = %q", h.launch.stopped, h.forge.remotes)
	}
}

func TestDonePushNeverForces(t *testing.T) {
	h, wt, bare, head := startPushable(t)
	// Someone else pushed the branch first, from a commit the session's
	// branch does not hold.
	theirs := runGitT(t, "-C", wt, "commit-tree", "-p", "main", "-m", "their work", "main^{tree}")
	runGitT(t, "-C", wt, "push", "-q", "origin", theirs+":refs/heads/"+branch)

	_, stderr, err := h.run("done", "--push")
	want := "session 0000bb01 is done, but pushing branch " + branch + " to origin failed; rerun zt done --push 0000bb01: "
	if err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(stderr, "rejected") {
		t.Fatalf("git's own account of the push is missing:\n%s", stderr)
	}
	if got := remoteHead(t, bare); got != theirs {
		t.Fatalf("origin's %s moved to %s", branch, got)
	}
	if len(h.launch.stopped) != 1 {
		t.Fatalf("stopped = %+v", h.launch.stopped)
	}

	// Once the remote branch is out of the way, the rerun only pushes.
	runGitT(t, "-C", bare, "update-ref", "-d", "refs/heads/"+branch)
	out, _, err := h.run("done", "--push", "0000bb01")
	if err != nil {
		t.Fatal(err)
	}
	if got := remoteHead(t, bare); got != head {
		t.Fatalf("origin has %s at %q, want %s", branch, got, head)
	}
	if !strings.HasPrefix(out, "Session 0000bb01 was already done.\n") {
		t.Fatalf("stdout =\n%s", out)
	}
	if st := h.api.find("POST", "/v1/sessions/"+sessionID+"/status"); len(st) != 2 || len(h.launch.stopped) != 1 {
		t.Fatalf("the rerun ended the session again: status calls = %d, stopped = %d", len(st), len(h.launch.stopped))
	}
}

func TestDoneWithoutTheRemoteChangesNothing(t *testing.T) {
	h, _, bare, _ := startPushable(t)
	_, _, err := h.run("done", "--push", "--remote", "upstream")
	if err == nil || !strings.HasPrefix(err.Error(), "session 0000bb01: zt done changed nothing: find git remote upstream: ") {
		t.Fatalf("err = %v", err)
	}
	requireUntouched(t, h, h.launch)
	if got := remoteHead(t, bare); got != "" {
		t.Fatalf("origin has %s at %s", branch, got)
	}
}

func TestDoneRefusesBadPushFlags(t *testing.T) {
	for _, args := range [][]string{
		{"done", "--remote", "origin"},
		{"done", "--push", "--remote="},
		{"done", "--pr", "--remote=--force"},
	} {
		h := newHarness(t)
		h.login()
		h.serveNewTask()
		if _, _, err := h.run("start", prompt); err != nil {
			t.Fatal(err)
		}
		if _, _, err := h.run(args...); err == nil || !strings.Contains(err.Error(), "--remote") {
			t.Fatalf("zt %q: err = %v", args, err)
		}
		requireUntouched(t, h, h.launch)
	}
}

func TestDoneOpensAPullRequest(t *testing.T) {
	h, _, bare, head := startPushable(t)
	out, _, err := h.run("done", "--pr")
	if err != nil {
		t.Fatal(err)
	}
	if got := remoteHead(t, bare); got != head {
		t.Fatalf("origin has %s at %q, want %s", branch, got, head)
	}
	if !slices.Equal(h.forge.remotes, []string{bare}) {
		t.Fatalf("forge remotes = %q", h.forge.remotes)
	}
	want := forge.PR{
		Head: branch, Base: "main", Title: "Add CSV export to the reports page", // the intent's summary
		Body: "Zentri session " + sessionID + " made this branch, for intent " + intentID + ".",
	}
	if len(h.forge.opened) != 1 || h.forge.opened[0] != want {
		t.Fatalf("opened = %+v, want %+v", h.forge.opened, want)
	}
	if !strings.HasSuffix(out, "zt pushed branch "+branch+" to origin.\n"+
		"zt opened a pull request on acme/app on FakeHub: https://fakehub.example/acme/app/pull/9\n") {
		t.Fatalf("stdout =\n%s", out)
	}
}

// The coordinator's report becomes the pull request's body, read with the
// user's token: the session's token is gone by then.
func TestDonePullRequestCarriesTheReport(t *testing.T) {
	h, _, _, _ := startPushable(t)
	md := "<!-- zentri:report v1 session=" + sessionID + " risk=high -->\n## Summary\n"
	h.api.handle("GET /v1/sessions/{id}/report", reply(200, map[string]any{"risk": "high", "markdown": md}))
	_, errOut, err := h.run("done", "--pr")
	if err != nil {
		t.Fatal(err)
	}
	if len(h.forge.opened) != 1 || h.forge.opened[0].Body != md {
		t.Fatalf("opened = %+v", h.forge.opened)
	}
	if strings.Contains(errOut, "could not read the report") {
		t.Fatalf("stderr = %s", errOut)
	}
	reads := h.api.find("GET", "/v1/sessions/"+sessionID+"/report")
	if len(reads) != 1 || reads[0].Auth != "Bearer "+fakeUserToken {
		t.Fatalf("report reads = %+v", reads)
	}
}

// When the coordinator gives no report, the pull request opens anyway and
// zt says why.
func TestDonePullRequestWithoutAReport(t *testing.T) {
	h, _, _, _ := startPushable(t)
	h.api.handle("GET /v1/sessions/{id}/report", func(w http.ResponseWriter, _ *http.Request) {
		apiError(w, 500, "internal", "boom")
	})
	_, errOut, err := h.run("done", "--pr")
	if err != nil {
		t.Fatal(err)
	}
	if len(h.forge.opened) != 1 || h.forge.opened[0].Body != "Zentri session "+sessionID+" made this branch, for intent "+intentID+"." {
		t.Fatalf("opened = %+v", h.forge.opened)
	}
	if !strings.Contains(errOut, "zt could not read the report of session 0000bb01, so the pull request names only the session") {
		t.Fatalf("stderr = %s", errOut)
	}
}

func TestDonePullRequestOnAnUnknownForge(t *testing.T) {
	h, _, bare, head := startPushable(t)
	_, h.forge.forErr = forge.For(bare, forge.Env{})
	_, _, err := h.run("done", "--pr")
	if err == nil || err.Error() != "session 0000bb01 is done and branch "+branch+" is pushed, but zt cannot open a pull request: "+
		"zt opens pull requests only on GitHub (github.com), and the remote is at a local path" {
		t.Fatalf("err = %v", err)
	}
	if got := remoteHead(t, bare); got != head {
		t.Fatalf("origin has %s at %q, want %s", branch, got, head)
	}
}

func TestDonePullRequestFailing(t *testing.T) {
	h, _, _, _ := startPushable(t)
	h.forge.openErr = errors.New("GitHub POST /repos/acme/app/pulls: 422 Unprocessable Entity: Validation Failed")
	_, _, err := h.run("done", "--pr")
	if err == nil || !strings.HasPrefix(err.Error(), "session 0000bb01 is done and branch "+branch+" is pushed, "+
		"but opening a pull request on acme/app on FakeHub failed; rerun zt done --pr 0000bb01: GitHub POST") {
		t.Fatalf("err = %v", err)
	}

	// The rerun pushes again, which changes nothing, and opens it.
	h.forge.openErr = nil
	out, _, err := h.run("done", "--pr", "0000bb01")
	if err != nil {
		t.Fatal(err)
	}
	if len(h.forge.opened) != 2 || !strings.Contains(out, "zt opened a pull request") {
		t.Fatalf("opened = %+v, stdout =\n%s", h.forge.opened, out)
	}
}

func TestDoneOnADoneSessionWithoutPush(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.serveNewTask()
	if _, _, err := h.run("start", prompt); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.run("done"); err != nil {
		t.Fatal(err)
	}
	out, _, err := h.run("done", "0000bb01")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "Session 0000bb01 was already done.\n") || !strings.Contains(out, "zt pushed nothing.") {
		t.Fatalf("stdout =\n%s", out)
	}
	if len(h.launch.stopped) != 1 {
		t.Fatalf("stopped = %+v", h.launch.stopped)
	}
}
