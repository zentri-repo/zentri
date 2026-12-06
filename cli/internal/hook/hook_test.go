// SPDX-License-Identifier: Apache-2.0

package hook

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"zentri.dev/zentri/cli/internal/client"
	"zentri.dev/zentri/cli/internal/local"
)

const sid = "0199a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b"

// fakeCoord stands in for the coordinator. answer decides each claim; nil
// grants every path.
type fakeCoord struct {
	mu        sync.Mutex
	claims    []client.ClaimInput
	answer    func(n int, in client.ClaimInput) (client.ClaimResult, error)
	digest    string
	digestErr error
	digests   int
	snapshots []client.SnapshotInput
	// snapshot answers each snapshot; nil accepts it with no overlaps.
	snapshot func(ctx context.Context, in client.SnapshotInput) (client.SnapshotResult, error)
}

func (f *fakeCoord) CreateSnapshot(ctx context.Context, id string, in client.SnapshotInput) (client.SnapshotResult, error) {
	if id != sid {
		return client.SnapshotResult{}, fmt.Errorf("snapshot for session %q", id)
	}
	f.mu.Lock()
	f.snapshots = append(f.snapshots, in)
	answer := f.snapshot
	f.mu.Unlock()
	if answer == nil {
		return client.SnapshotResult{SnapshotID: "sn1"}, nil
	}
	return answer(ctx, in)
}

func (f *fakeCoord) sent() []client.SnapshotInput {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]client.SnapshotInput(nil), f.snapshots...)
}

func (f *fakeCoord) Claim(ctx context.Context, id string, in client.ClaimInput) (client.ClaimResult, error) {
	if id != sid {
		return client.ClaimResult{}, fmt.Errorf("claim for session %q", id)
	}
	f.mu.Lock()
	n := len(f.claims)
	f.claims = append(f.claims, client.ClaimInput{Paths: append([]string(nil), in.Paths...), AlreadyEdited: in.AlreadyEdited})
	answer := f.answer
	f.mu.Unlock()
	if answer == nil {
		return grant(in), nil
	}
	return answer(n, in)
}

func (f *fakeCoord) HeartbeatDigest(context.Context, string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.digests++
	return f.digest, f.digestErr
}

func (f *fakeCoord) calls() []client.ClaimInput {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]client.ClaimInput(nil), f.claims...)
}

func grant(in client.ClaimInput) client.ClaimResult {
	var r client.ClaimResult
	for _, p := range in.Paths {
		r.Granted = append(r.Granted, client.Claim{Path: p, SessionID: sid})
	}
	return r
}

// holdBy denies the named paths to a session of @bob's and grants the rest.
func holdBy(held ...string) func(int, client.ClaimInput) (client.ClaimResult, error) {
	return func(_ int, in client.ClaimInput) (client.ClaimResult, error) {
		var r client.ClaimResult
		for _, p := range in.Paths {
			if contains(held, p) {
				r.Denied = append(r.Denied, client.Denial{Path: p, Holder: client.Holder{
					SessionID: "0199a1b2-0000-7000-8000-00000000beef", UserHandle: "bob",
					IntentSummary: "rework \x1b[31mthe parser",
				}})
			} else {
				r.Granted = append(r.Granted, client.Claim{Path: p, SessionID: sid})
			}
		}
		return r, nil
	}
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

var errConn = errors.New("dial tcp 127.0.0.1:1: connect: connection refused")

var fast = Timings{
	Budget:  400 * time.Millisecond,
	Attempt: 100 * time.Millisecond,
	Hard:    2 * time.Second,
	Quick:   400 * time.Millisecond,
	Commit:  400 * time.Millisecond,
	Backoff: 10 * time.Millisecond,
}

type fixture struct {
	t       *testing.T
	wt      string // the worktree as the agent sees it
	coord   *fakeCoord
	tim     Timings
	cwd     string
	token   string // ZENTRI_SESSION_TOKEN_FILE; nothing is written there
	symbols SymbolsFunc
	// sandboxed and sandboxFailOpen are Env.Sandboxed and
	// Env.SandboxFailOpen.
	sandboxed, sandboxFailOpen bool
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	// t.TempDir is under /var on macOS, which is a symlink to /private/var:
	// the hook must see through it.
	wt := filepath.Join(t.TempDir(), "wt")
	if err := os.MkdirAll(filepath.Join(wt, "src"), 0o700); err != nil {
		t.Fatal(err)
	}
	token := filepath.Join(t.TempDir(), "sessions", sid+".token")
	return &fixture{t: t, wt: wt, coord: &fakeCoord{}, tim: fast, cwd: wt, token: token}
}

func (f *fixture) env(stdin string) (Env, *bytes.Buffer, *bytes.Buffer) {
	var out, errOut bytes.Buffer
	return Env{
		SessionID:   sid,
		Worktree:    f.wt,
		TokenFile:   f.token,
		Coordinator: f.coord,
		Getwd:       func() (string, error) { return f.cwd, nil },
		Git:         testGit,
		Stdin:       strings.NewReader(stdin),
		Stdout:      &out,
		Stderr:      &errOut,
		Timings:     f.tim,
		Symbols:     f.symbols,

		Sandboxed:       f.sandboxed,
		SandboxFailOpen: f.sandboxFailOpen,
	}, &out, &errOut
}

func (f *fixture) run(a Agent, e Event, stdin string) (stdout, stderr string) {
	f.t.Helper()
	env, out, errOut := f.env(stdin)
	if err := Run(context.Background(), a, e, env); err != nil {
		f.t.Fatalf("Run(%s %s): %v", a, e, err)
	}
	return out.String(), errOut.String()
}

// failOpen writes the session state file zt start writes for a project
// with edits_fail_open.
func (f *fixture) failOpen() {
	f.t.Helper()
	f.writeState(payload(local.SessionState{SessionID: sid, EditsFailOpen: true}), 0o600)
}

func (f *fixture) writeState(body string, mode os.FileMode) {
	f.t.Helper()
	p := local.StatePath(f.token)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		f.t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		f.t.Fatal(err)
	}
}

func testGit(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	return cmd.Output()
}

func payload(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func claudeEdit(path string) string {
	return payload(map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Edit", "tool_input": map[string]any{"file_path": path}})
}

// hookOutput is what Claude Code and Codex read.
type hookOutput struct {
	HookSpecificOutput struct {
		HookEventName            string `json:"hookEventName"`
		PermissionDecision       string `json:"permissionDecision"`
		PermissionDecisionReason string `json:"permissionDecisionReason"`
		AdditionalContext        string `json:"additionalContext"`
	} `json:"hookSpecificOutput"`
}

func decode(t *testing.T, stdout string) hookOutput {
	t.Helper()
	var o hookOutput
	if err := json.Unmarshal([]byte(stdout), &o); err != nil {
		t.Fatalf("output %q is not JSON: %v", stdout, err)
	}
	return o
}

type openCodeOutput struct {
	Decision string `json:"decision"`
	Reason   string `json:"reason"`
	Context  string `json:"context"`
}

func decodeOpenCode(t *testing.T, stdout string) openCodeOutput {
	t.Helper()
	var o openCodeOutput
	if err := json.Unmarshal([]byte(stdout), &o); err != nil {
		t.Fatalf("output %q is not JSON: %v", stdout, err)
	}
	return o
}

func claimed(calls []client.ClaimInput) [][]string {
	var out [][]string
	for _, c := range calls {
		out = append(out, c.Paths)
	}
	return out
}

func TestPatchPathsFindsEveryFileAPatchTouches(t *testing.T) {
	patch := strings.Join([]string{
		"*** Begin Patch",
		"*** Add File: docs/new.md",
		"+*** Delete File: not/a/header.go",
		"*** Update File: src/old.go\r",
		"*** Move to: src/renamed.go",
		"@@ func main()",
		"-old",
		"+new",
		"*** Delete File: src/gone.go",
		"*** Update File: docs/new.md",
		"*** End Patch",
	}, "\n")
	got := patchPaths(patch)
	want := []string{"docs/new.md", "src/old.go", "src/renamed.go", "src/gone.go"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("patchPaths = %q, want %q", got, want)
	}
}

func TestPreEditClaimsTheFilesTheAgentNames(t *testing.T) {
	patch := "*** Begin Patch\n*** Update File: src/a.go\n*** Move to: src/b.go\n@@\n-x\n+y\n*** Add File: src/c.go\n+c\n*** End Patch\n"
	cases := []struct {
		name    string
		agent   Agent
		payload func(wt string) string
		want    []string
	}{
		{"claude edit, absolute", ClaudeCode, func(wt string) string { return claudeEdit(filepath.Join(wt, "src", "a.go")) }, []string{"src/a.go"}},
		{"claude write, relative to the payload cwd", ClaudeCode, func(wt string) string {
			return payload(map[string]any{"cwd": filepath.Join(wt, "src"), "tool_name": "Write", "tool_input": map[string]any{"file_path": "new.go", "content": "package src"}})
		}, []string{"src/new.go"}},
		{"claude notebook, notebook_path", ClaudeCode, func(wt string) string {
			return payload(map[string]any{"tool_name": "NotebookEdit", "tool_input": map[string]any{"notebook_path": filepath.Join(wt, "nb.ipynb")}})
		}, []string{"nb.ipynb"}},
		{"claude notebook, file_path", ClaudeCode, func(wt string) string {
			return payload(map[string]any{"tool_name": "NotebookEdit", "tool_input": map[string]any{"file_path": filepath.Join(wt, "nb.ipynb")}})
		}, []string{"nb.ipynb"}},
		{"codex apply_patch, a rename claims both names", Codex, func(wt string) string {
			return payload(map[string]any{"cwd": wt, "tool_name": "apply_patch", "tool_input": map[string]any{"command": patch}})
		}, []string{"src/a.go", "src/b.go", "src/c.go"}},
		{"codex shell carrying a patch", Codex, func(wt string) string {
			return payload(map[string]any{"cwd": wt, "tool_name": "Bash", "tool_input": map[string]any{"command": "apply_patch <<'EOF'\n" + patch + "EOF\n"}})
		}, []string{"src/a.go", "src/b.go", "src/c.go"}},
		{"codex shell as argv", Codex, func(wt string) string {
			return payload(map[string]any{"cwd": wt, "tool_name": "Bash", "tool_input": map[string]any{"command": []string{"apply_patch", patch}}})
		}, []string{"src/a.go", "src/b.go", "src/c.go"}},
		{"opencode edit", OpenCode, func(wt string) string {
			return payload(map[string]any{"tool": "edit", "cwd": wt, "input": map[string]any{"path": "src/a.go", "oldString": "x", "newString": "y"}})
		}, []string{"src/a.go"}},
		{"opencode write", OpenCode, func(wt string) string {
			return payload(map[string]any{"tool": "write", "cwd": wt, "input": map[string]any{"path": filepath.Join(wt, "src", "w.go"), "content": "w"}})
		}, []string{"src/w.go"}},
		{"opencode patch", OpenCode, func(wt string) string {
			return payload(map[string]any{"tool": "patch", "cwd": wt, "input": map[string]any{"patchText": patch}})
		}, []string{"src/a.go", "src/b.go", "src/c.go"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			out, _ := f.run(c.agent, PreEdit, c.payload(f.wt))
			if got := claimed(f.coord.calls()); !reflect.DeepEqual(got, [][]string{c.want}) {
				t.Fatalf("claims = %q, want one claim of %q", got, c.want)
			}
			if f.coord.calls()[0].AlreadyEdited {
				t.Fatal("a pre-edit claim says already_edited")
			}
			if c.agent == OpenCode {
				if o := decodeOpenCode(t, out); o.Decision != "allow" || o.Reason != "" {
					t.Fatalf("opencode output = %+v, want allow", o)
				}
			} else if out != "" {
				t.Fatalf("a grant printed %q; it must print no decision", out)
			}
		})
	}
}

func TestPreEditResolvesRelativePathsAgainstTheHooksOwnDirectory(t *testing.T) {
	f := newFixture(t)
	f.cwd = filepath.Join(f.wt, "src")
	f.run(ClaudeCode, PreEdit, claudeEdit("../README.md"))
	if got := claimed(f.coord.calls()); !reflect.DeepEqual(got, [][]string{{"README.md"}}) {
		t.Fatalf("claims = %q", got)
	}
}

func TestPreEditSeesThroughSymlinks(t *testing.T) {
	f := newFixture(t)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(f.wt, link); err != nil {
		t.Fatal(err)
	}
	// The agent names the file through a symlink, in a directory that does
	// not exist yet.
	f.run(ClaudeCode, PreEdit, claudeEdit(filepath.Join(link, "src", "deep", "new.go")))
	if got := claimed(f.coord.calls()); !reflect.DeepEqual(got, [][]string{{"src/deep/new.go"}}) {
		t.Fatalf("claims = %q", got)
	}
}

func TestPreEditLetsPathsThatNeedNoClaimThrough(t *testing.T) {
	for _, name := range []string{"outside", ".zentri/session.json", ".git/config", "vendor/x/.git/HEAD", "."} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			path := filepath.Join(f.wt, name)
			if name == "outside" {
				path = filepath.Join(t.TempDir(), "elsewhere.go")
			}
			for _, a := range []Agent{ClaudeCode, Codex} {
				in := claudeEdit(path)
				if a == Codex {
					in = payload(map[string]any{"tool_name": "apply_patch", "tool_input": map[string]any{"command": "*** Begin Patch\n*** Add File: " + path + "\n+x\n*** End Patch"}})
				}
				if out, _ := f.run(a, PreEdit, in); out != "" {
					t.Fatalf("%s printed %q", a, out)
				}
			}
			if calls := f.coord.calls(); len(calls) != 0 {
				t.Fatalf("claimed %q", claimed(calls))
			}
		})
	}
}

func TestPreEditLeavesOtherShellCommandsToPostShell(t *testing.T) {
	f := newFixture(t)
	out, _ := f.run(Codex, PreEdit, payload(map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": "go test ./... && echo '*** Add File: x'"}}))
	if out != "" || len(f.coord.calls()) != 0 {
		t.Fatalf("out = %q, claims = %q", out, claimed(f.coord.calls()))
	}
}

func TestPreEditDeniesAFileAnotherSessionHolds(t *testing.T) {
	f := newFixture(t)
	f.coord.answer = func(n int, in client.ClaimInput) (client.ClaimResult, error) {
		r, _ := holdBy("src/a.go")(n, in)
		r.Digest = "1 new notice: alice posted a note."
		return r, nil
	}
	for _, a := range []Agent{ClaudeCode, Codex} {
		in := claudeEdit(filepath.Join(f.wt, "src", "a.go"))
		if a == Codex {
			in = payload(map[string]any{"cwd": f.wt, "tool_name": "apply_patch", "tool_input": map[string]any{"command": "*** Begin Patch\n*** Update File: src/a.go\n*** End Patch"}})
		}
		out, _ := f.run(a, PreEdit, in)
		o := decode(t, out).HookSpecificOutput
		if o.HookEventName != "PreToolUse" || o.PermissionDecision != "deny" {
			t.Fatalf("%s output = %+v", a, o)
		}
		for _, want := range []string{"src/a.go", "@bob", "session 0000beef", `"rework [31mthe parser"`, "Do not write the file another way.\n\n1 new notice: alice posted a note."} {
			if !strings.Contains(o.PermissionDecisionReason, want) {
				t.Fatalf("%s reason %q lacks %q", a, o.PermissionDecisionReason, want)
			}
		}
		if strings.ContainsRune(o.PermissionDecisionReason, '\x1b') {
			t.Fatalf("the reason carries a terminal escape: %q", o.PermissionDecisionReason)
		}
	}
	out, _ := f.run(OpenCode, PreEdit, payload(map[string]any{"tool": "edit", "cwd": f.wt, "input": map[string]any{"path": "src/a.go"}}))
	if o := decodeOpenCode(t, out); o.Decision != "deny" || !strings.Contains(o.Reason, "@bob") {
		t.Fatalf("opencode output = %+v", o)
	}
}

func TestPreEditHandsTheAgentItsDigestOnAGrant(t *testing.T) {
	f := newFixture(t)
	f.coord.answer = func(_ int, in client.ClaimInput) (client.ClaimResult, error) {
		r := grant(in)
		r.Digest = "Notices:\n- bob released src/a.go"
		return r, nil
	}
	out, _ := f.run(ClaudeCode, PreEdit, claudeEdit(filepath.Join(f.wt, "src", "a.go")))
	o := decode(t, out).HookSpecificOutput
	if o.HookEventName != "PreToolUse" || o.PermissionDecision != "" || o.AdditionalContext != "Notices:\n- bob released src/a.go" {
		t.Fatalf("output = %+v", o)
	}
}

func TestPreEditRetriesUntilTheCoordinatorAnswers(t *testing.T) {
	f := newFixture(t)
	f.coord.answer = func(n int, in client.ClaimInput) (client.ClaimResult, error) {
		switch n {
		case 0:
			return client.ClaimResult{}, errConn
		case 1:
			return client.ClaimResult{}, &client.Error{Status: http.StatusServiceUnavailable, Message: "starting"}
		case 2:
			return client.ClaimResult{}, context.DeadlineExceeded
		}
		return grant(in), nil
	}
	if out, _ := f.run(ClaudeCode, PreEdit, claudeEdit(filepath.Join(f.wt, "a.go"))); out != "" {
		t.Fatalf("out = %q", out)
	}
	if n := len(f.coord.calls()); n != 4 {
		t.Fatalf("claim attempts = %d, want 4", n)
	}
}

func TestPreEditWaitsAsLongAsRetryAfterSays(t *testing.T) {
	f := newFixture(t)
	f.coord.answer = func(n int, in client.ClaimInput) (client.ClaimResult, error) {
		if n == 0 {
			return client.ClaimResult{}, &client.Error{Status: http.StatusTooManyRequests, Message: "slow down", RetryAfter: 150 * time.Millisecond}
		}
		return grant(in), nil
	}
	start := time.Now()
	if out, _ := f.run(ClaudeCode, PreEdit, claudeEdit(filepath.Join(f.wt, "a.go"))); out != "" {
		t.Fatalf("out = %q", out)
	}
	if took := time.Since(start); took < 150*time.Millisecond {
		t.Fatalf("retried after %s, before Retry-After", took)
	}
}

func TestPreEditGivesUpWhenRetryAfterOutlastsTheBudget(t *testing.T) {
	f := newFixture(t)
	f.coord.answer = func(int, client.ClaimInput) (client.ClaimResult, error) {
		return client.ClaimResult{}, &client.Error{Status: http.StatusTooManyRequests, RetryAfter: time.Minute}
	}
	start := time.Now()
	out, _ := f.run(ClaudeCode, PreEdit, claudeEdit(filepath.Join(f.wt, "a.go")))
	if o := decode(t, out).HookSpecificOutput; o.PermissionDecisionReason != unreachableReason+noWorkaround {
		t.Fatalf("output = %+v", o)
	}
	if took := time.Since(start); took > f.tim.Budget {
		t.Fatalf("took %s", took)
	}
}

func TestPreEditDeniesWhenTheCoordinatorIsUnreachable(t *testing.T) {
	f := newFixture(t)
	f.coord.answer = func(int, client.ClaimInput) (client.ClaimResult, error) { return client.ClaimResult{}, errConn }
	start := time.Now()
	out, _ := f.run(ClaudeCode, PreEdit, claudeEdit(filepath.Join(f.wt, "a.go")))
	o := decode(t, out).HookSpecificOutput
	if o.PermissionDecision != "deny" || o.PermissionDecisionReason != "Zentri coordinator unreachable. Wait and retry this edit. Do not write the file another way." {
		t.Fatalf("output = %+v", o)
	}
	if took := time.Since(start); took < f.tim.Budget/2 || took > f.tim.Budget+200*time.Millisecond {
		t.Fatalf("gave up after %s; the budget is %s", took, f.tim.Budget)
	}
	if n := len(f.coord.calls()); n < 3 {
		t.Fatalf("tried %d times", n)
	}
}

func TestPreEditLetsTheEditThroughWhenTheProjectFailsOpen(t *testing.T) {
	f := newFixture(t)
	f.failOpen()
	f.coord.answer = func(int, client.ClaimInput) (client.ClaimResult, error) { return client.ClaimResult{}, errConn }
	out, _ := f.run(ClaudeCode, PreEdit, claudeEdit(filepath.Join(f.wt, "src", "a.go")))
	o := decode(t, out).HookSpecificOutput
	if o.PermissionDecision != "" || !strings.Contains(o.AdditionalContext, "unreachable") || !strings.Contains(o.AdditionalContext, "src/a.go") {
		t.Fatalf("output = %+v", o)
	}
	out, _ = f.run(OpenCode, PreEdit, payload(map[string]any{"tool": "write", "cwd": f.wt, "input": map[string]any{"path": "x.go"}}))
	if o := decodeOpenCode(t, out); o.Decision != "allow" || !strings.Contains(o.Context, "edits_fail_open") {
		t.Fatalf("opencode output = %+v", o)
	}
}

func TestPreEditStillDeniesAHeldFileWhenTheProjectFailsOpen(t *testing.T) {
	f := newFixture(t)
	f.failOpen()
	f.coord.answer = holdBy("a.go")
	out, _ := f.run(ClaudeCode, PreEdit, claudeEdit(filepath.Join(f.wt, "a.go")))
	if o := decode(t, out).HookSpecificOutput; o.PermissionDecision != "deny" {
		t.Fatalf("output = %+v", o)
	}
}

func TestPreEditFailsClosedWhenTheStateFileCannotBeTrusted(t *testing.T) {
	cases := map[string]func(f *fixture){
		"missing":       func(*fixture) {},
		"other session": func(f *fixture) { f.writeState(`{"session_id":"someone-else","edits_fail_open":true}`, 0o600) },
		"readable by others": func(f *fixture) {
			f.writeState(payload(local.SessionState{SessionID: sid, EditsFailOpen: true}), 0o644)
		},
		"not json":        func(f *fixture) { f.writeState("edits_fail_open: true", 0o600) },
		"no token file":   func(f *fixture) { f.failOpen(); f.token = "" },
		"fail open false": func(f *fixture) { f.writeState(payload(local.SessionState{SessionID: sid}), 0o600) },
		// .zentri/session.json is in the worktree, which the agent can write.
		"session.json says so": func(f *fixture) {
			writeFile(f.t, local.SessionInfoPath(f.wt), `{"session_id":"`+sid+`","edits_fail_open":true}`)
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			setup(f)
			f.coord.answer = func(int, client.ClaimInput) (client.ClaimResult, error) { return client.ClaimResult{}, errConn }
			out, _ := f.run(ClaudeCode, PreEdit, claudeEdit(filepath.Join(f.wt, "a.go")))
			if o := decode(t, out).HookSpecificOutput; o.PermissionDecision != "deny" || !strings.Contains(o.PermissionDecisionReason, "unreachable") {
				t.Fatalf("output = %+v", o)
			}
		})
	}
}

func TestPreEditInASandboxReadsOnlyTheVariable(t *testing.T) {
	cases := map[string]struct {
		sandboxed, variable, stateFile bool
		allow                          bool
	}{
		"sandbox, variable true":                 {sandboxed: true, variable: true, allow: true},
		"sandbox, variable false":                {sandboxed: true},
		"sandbox ignores the state file":         {sandboxed: true, stateFile: true},
		"outside a sandbox the variable is moot": {variable: true},
		"outside a sandbox the state file rules": {stateFile: true, allow: true},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.sandboxed, f.sandboxFailOpen = c.sandboxed, c.variable
			if c.stateFile {
				f.failOpen()
			}
			f.coord.answer = func(int, client.ClaimInput) (client.ClaimResult, error) { return client.ClaimResult{}, errConn }
			out, _ := f.run(ClaudeCode, PreEdit, claudeEdit(filepath.Join(f.wt, "a.go")))
			o := decode(t, out).HookSpecificOutput
			if denied := o.PermissionDecision == "deny"; denied == c.allow {
				t.Fatalf("output = %+v, want allow %v", o, c.allow)
			}
		})
	}
}

func TestPreEditDeniesWhenTheSessionHasEnded(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			f := newFixture(t)
			f.failOpen() // an answer is not an outage
			f.coord.answer = func(int, client.ClaimInput) (client.ClaimResult, error) {
				return client.ClaimResult{}, &client.Error{Status: status, Message: "no"}
			}
			out, _ := f.run(ClaudeCode, PreEdit, claudeEdit(filepath.Join(f.wt, "a.go")))
			o := decode(t, out).HookSpecificOutput
			if o.PermissionDecision != "deny" || !strings.Contains(o.PermissionDecisionReason, "session may have ended") {
				t.Fatalf("output = %+v", o)
			}
			if n := len(f.coord.calls()); n != 1 {
				t.Fatalf("tried %d times; an answer needs no retry", n)
			}
		})
	}
}

func TestPreEditDeniesWhatItCannotRead(t *testing.T) {
	cases := map[string]struct {
		agent Agent
		in    string
	}{
		"not JSON":           {ClaudeCode, "{not json"},
		"claude, no path":    {ClaudeCode, payload(map[string]any{"tool_name": "Write", "tool_input": map[string]any{}})},
		"codex, empty patch": {Codex, payload(map[string]any{"tool_name": "apply_patch", "tool_input": map[string]any{"command": "*** Begin Patch\n*** End Patch"}})},
		"codex, odd command": {Codex, payload(map[string]any{"tool_name": "apply_patch", "tool_input": map[string]any{"command": 7}})},
		"opencode, no path":  {OpenCode, payload(map[string]any{"tool": "edit", "input": map[string]any{}})},
		"path with a NUL":    {ClaudeCode, `{"tool_name":"Edit","tool_input":{"file_path":"bad\u0000.go"}}`},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			out, _ := f.run(c.agent, PreEdit, c.in)
			if c.agent == OpenCode {
				if o := decodeOpenCode(t, out); o.Decision != "deny" {
					t.Fatalf("output = %+v", o)
				}
				return
			}
			if o := decode(t, out).HookSpecificOutput; o.PermissionDecision != "deny" || o.PermissionDecisionReason == "" {
				t.Fatalf("output = %+v", o)
			}
		})
	}
}

// stuckCoord ignores its context, like a request the network swallowed.
type stuckCoord struct{ fakeCoord }

func (s *stuckCoord) Claim(context.Context, string, client.ClaimInput) (client.ClaimResult, error) {
	time.Sleep(time.Minute)
	return client.ClaimResult{}, nil
}

func TestPreEditDecidesByTheHardDeadline(t *testing.T) {
	f := newFixture(t)
	f.tim.Budget, f.tim.Attempt, f.tim.Hard = time.Hour, time.Hour, 200*time.Millisecond
	env, out, _ := f.env(claudeEdit(filepath.Join(f.wt, "a.go")))
	env.Coordinator = &stuckCoord{}
	start := time.Now()
	if err := Run(context.Background(), ClaudeCode, PreEdit, env); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > time.Second {
		t.Fatalf("decided after %s", took)
	}
	if o := decode(t, out.String()).HookSpecificOutput; o.PermissionDecision != "deny" {
		t.Fatalf("output = %+v", o)
	}
}

func TestPreEditDecidesWhenStdinNeverCloses(t *testing.T) {
	f := newFixture(t)
	f.tim.Hard = 200 * time.Millisecond
	env, out, _ := f.env("")
	r, w := io.Pipe()
	defer w.Close()
	env.Stdin = r
	if err := Run(context.Background(), Codex, PreEdit, env); err != nil {
		t.Fatal(err)
	}
	if o := decode(t, out.String()).HookSpecificOutput; o.PermissionDecision != "deny" {
		t.Fatalf("output = %+v", o)
	}
}

type panicCoord struct{ fakeCoord }

func (p *panicCoord) Claim(context.Context, string, client.ClaimInput) (client.ClaimResult, error) {
	panic("boom")
}

func TestPreEditDeniesWhenItPanics(t *testing.T) {
	f := newFixture(t)
	env, out, _ := f.env(claudeEdit(filepath.Join(f.wt, "a.go")))
	env.Coordinator = &panicCoord{}
	if err := Run(context.Background(), ClaudeCode, PreEdit, env); err != nil {
		t.Fatal(err)
	}
	if o := decode(t, out.String()).HookSpecificOutput; o.PermissionDecision != "deny" || !strings.Contains(o.PermissionDecisionReason, "boom") {
		t.Fatalf("output = %+v", o)
	}
}

func TestPreEditDeniesWithoutASessionClient(t *testing.T) {
	f := newFixture(t)
	env, out, _ := f.env(claudeEdit(filepath.Join(f.wt, "a.go")))
	env.Coordinator, env.CoordinatorErr = nil, errors.New("no session token")
	if err := Run(context.Background(), ClaudeCode, PreEdit, env); err != nil {
		t.Fatal(err)
	}
	if o := decode(t, out.String()).HookSpecificOutput; o.PermissionDecision != "deny" || !strings.Contains(o.PermissionDecisionReason, "no session token") {
		t.Fatalf("output = %+v", o)
	}
}

func TestRunRefusesHooksZentriDoesNotHave(t *testing.T) {
	f := newFixture(t)
	for _, c := range [][2]string{{"claude-code", "pre-commit"}, {"git", "pre-edit"}, {"cursor", "pre-edit"}, {"codex", "stop"}} {
		env, _, _ := f.env("")
		if err := Run(context.Background(), Agent(c[0]), Event(c[1]), env); err == nil {
			t.Fatalf("Run(%s %s) accepted it", c[0], c[1])
		}
	}
}

func TestContextHooksHandTheAgentItsDigest(t *testing.T) {
	f := newFixture(t)
	f.coord.digest = "2 new notices:\n- bob \x07took src/x.go"
	for e, name := range map[Event]string{SessionStart: "SessionStart", Prompt: "UserPromptSubmit"} {
		for _, a := range []Agent{ClaudeCode, Codex} {
			out, _ := f.run(a, e, `{"prompt":"hi"}`)
			o := decode(t, out).HookSpecificOutput
			if o.HookEventName != name || o.AdditionalContext != "2 new notices:\n- bob  took src/x.go" || o.PermissionDecision != "" {
				t.Fatalf("%s %s output = %+v", a, e, o)
			}
		}
		out, _ := f.run(OpenCode, e, `{}`)
		if o := decodeOpenCode(t, out); o.Context == "" || o.Decision != "allow" {
			t.Fatalf("opencode %s output = %+v", e, o)
		}
	}
}

func TestContextHooksSayNothingWithoutADigest(t *testing.T) {
	f := newFixture(t)
	if out, _ := f.run(ClaudeCode, SessionStart, `{}`); out != "" {
		t.Fatalf("out = %q", out)
	}
	f.coord.digestErr = errConn
	out, errOut := f.run(Codex, Prompt, `{}`)
	if out != "" || !strings.Contains(errOut, "notices") {
		t.Fatalf("out = %q, stderr = %q", out, errOut)
	}
}

func TestRenderCapsWhatTheAgentReads(t *testing.T) {
	var b bytes.Buffer
	if err := render(&b, ClaudeCode, SessionStart, Outcome{Context: strings.Repeat("é", 20000)}); err != nil {
		t.Fatal(err)
	}
	if n := len([]rune(decode(t, b.String()).HookSpecificOutput.AdditionalContext)); n != maxText {
		t.Fatalf("context is %d runes", n)
	}
}

// --- post-shell and pre-commit, against a real git repository ---

func isolateGit(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_AUTHOR_NAME", "Zentri Test")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "Zentri Test")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@example.com")
}

func gitT(t *testing.T, dir string, args ...string) {
	t.Helper()
	if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// gitFixture is a fixture whose worktree is a git repository with
// src/keep.go, src/edit.go and src/move.go committed. Its hooks run real
// git, which a loaded CI runner can keep past the fast 400 ms deadlines,
// and a killed git looks like an empty result. So the deadlines that bound
// git are generous here; a test about a deadline sets its own.
func gitFixture(t *testing.T) *fixture {
	t.Helper()
	isolateGit(t)
	f := newFixture(t)
	f.tim.Quick = 10 * time.Second
	f.tim.Commit = 10 * time.Second
	for _, n := range []string{"keep", "edit", "move"} {
		writeFile(t, filepath.Join(f.wt, "src", n+".go"), "package src // "+n+"\n")
	}
	gitT(t, f.wt, "-c", "init.defaultBranch=main", "init", "-q")
	gitT(t, f.wt, "add", ".")
	gitT(t, f.wt, "-c", "commit.gpgsign=false", "commit", "-q", "-m", "initial")
	return f
}

func TestPostShellClaimsWhatTheCommandChanged(t *testing.T) {
	f := gitFixture(t)
	writeFile(t, filepath.Join(f.wt, "src", "edit.go"), "package src // changed\n")
	writeFile(t, filepath.Join(f.wt, "new dir", "new file.txt"), "new\n")
	writeFile(t, filepath.Join(f.wt, ".zentri", "session.json"), "{}")
	writeFile(t, filepath.Join(f.wt, "__pycache__", "edit.cpython-314.pyc"), "x")
	writeFile(t, filepath.Join(f.wt, "web", "node_modules", "a", "index.js"), "x")
	writeFile(t, filepath.Join(f.wt, "Main.class"), "x")
	gitT(t, f.wt, "mv", "src/move.go", "src/moved.go")
	out, _ := f.run(ClaudeCode, PostShell, `{"tool_name":"Bash"}`)
	if out != "" {
		t.Fatalf("out = %q", out)
	}
	calls := f.coord.calls()
	if len(calls) != 1 || !calls[0].AlreadyEdited {
		t.Fatalf("claims = %+v", calls)
	}
	got := map[string]bool{}
	for _, p := range calls[0].Paths {
		got[p] = true
	}
	want := map[string]bool{"src/edit.go": true, "new dir/new file.txt": true, "src/move.go": true, "src/moved.go": true}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("claimed %q", calls[0].Paths)
	}
}

func TestPostShellTellsTheAgentToRevertAHeldFile(t *testing.T) {
	f := gitFixture(t)
	f.coord.answer = holdBy("src/edit.go")
	writeFile(t, filepath.Join(f.wt, "src", "edit.go"), "package src // changed\n")
	for _, a := range []Agent{ClaudeCode, Codex} {
		out, _ := f.run(a, PostShell, `{}`)
		o := decode(t, out).HookSpecificOutput
		if o.HookEventName != "PostToolUse" || o.PermissionDecision != "" {
			t.Fatalf("%s output = %+v", a, o)
		}
		for _, want := range []string{"Revert", "src/edit.go", "@bob"} {
			if !strings.Contains(o.AdditionalContext, want) {
				t.Fatalf("%s context %q lacks %q", a, o.AdditionalContext, want)
			}
		}
	}
	out, _ := f.run(OpenCode, PostShell, `{}`)
	if o := decodeOpenCode(t, out); o.Decision != "allow" || !strings.Contains(o.Context, "Revert") {
		t.Fatalf("opencode output = %+v", o)
	}
}

func TestPostShellClaimsInBatchesTheAPIAccepts(t *testing.T) {
	f := gitFixture(t)
	for i := range client.MaxClaimPaths*2 + 1 {
		writeFile(t, filepath.Join(f.wt, "gen", fmt.Sprintf("f%04d.txt", i)), "x")
	}
	f.run(ClaudeCode, PostShell, `{}`)
	var sizes []int
	for _, c := range f.coord.calls() {
		sizes = append(sizes, len(c.Paths))
	}
	if !reflect.DeepEqual(sizes, []int{500, 500, 1}) {
		t.Fatalf("batch sizes = %v", sizes)
	}
}

func TestPostShellNeverBlocks(t *testing.T) {
	f := gitFixture(t)
	f.coord.answer = func(int, client.ClaimInput) (client.ClaimResult, error) { return client.ClaimResult{}, errConn }
	writeFile(t, filepath.Join(f.wt, "src", "edit.go"), "changed")
	out, errOut := f.run(Codex, PostShell, `{}`)
	if out != "" || !strings.Contains(errOut, "could not record") {
		t.Fatalf("out = %q, stderr = %q", out, errOut)
	}
	f.wt = filepath.Join(t.TempDir(), "not-a-repo")
	if err := os.Mkdir(f.wt, 0o700); err != nil {
		t.Fatal(err)
	}
	if out, _ := f.run(ClaudeCode, PostShell, `{}`); out != "" {
		t.Fatalf("out = %q", out)
	}
}

func TestPreCommitClaimsTheStagedFilesAndWarnsAboutHeldOnes(t *testing.T) {
	f := gitFixture(t)
	f.coord.answer = holdBy("src/edit.go")
	writeFile(t, filepath.Join(f.wt, "src", "edit.go"), "changed")
	writeFile(t, filepath.Join(f.wt, "src", "unstaged.go"), "not staged")
	gitT(t, f.wt, "add", "src/edit.go")
	gitT(t, f.wt, "mv", "src/move.go", "src/moved.go")
	out, errOut := f.run(Git, PreCommit, "")
	if out != "" {
		t.Fatalf("stdout = %q", out)
	}
	calls := f.coord.calls()
	if len(calls) != 1 || !calls[0].AlreadyEdited {
		t.Fatalf("claims = %+v", calls)
	}
	if got, want := calls[0].Paths, []string{"src/edit.go", "src/move.go", "src/moved.go"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("claimed %q, want %q", got, want)
	}
	for _, want := range []string{"warning", "src/edit.go", "@bob", "committing anyway"} {
		if !strings.Contains(errOut, want) {
			t.Fatalf("stderr %q lacks %q", errOut, want)
		}
	}
}

func TestPreCommitGivesUpAtItsDeadline(t *testing.T) {
	f := gitFixture(t)
	// The claims get half of this. Under -race with every package running,
	// git diff can take longer than 100ms, and a killed git diff never
	// reaches the stuck claim this test is about.
	f.tim.Commit = time.Second
	writeFile(t, filepath.Join(f.wt, "src", "edit.go"), "changed")
	gitT(t, f.wt, "add", ".")
	env, _, errOut := f.env("")
	env.Coordinator = &stuckCoord{}
	start := time.Now()
	if err := Run(context.Background(), Git, PreCommit, env); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 3*time.Second {
		t.Fatalf("took %s", took)
	}
	if !strings.Contains(errOut.String(), "committing without checking") {
		t.Fatalf("stderr = %q", errOut.String())
	}
}
