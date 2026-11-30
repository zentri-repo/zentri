// SPDX-License-Identifier: Apache-2.0

package app

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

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
		"To drop them, and the commits on branch zentri/task-0000bb01 with them, "+
		"run openshell sandbox delete zentri-0000bb01, then rerun zt done 0000bb01.") {
		t.Fatalf("err = %v", err)
	}
	requireUntouched(t, h, h.shell.fakeLauncher)
}
