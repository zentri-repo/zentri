// SPDX-License-Identifier: Apache-2.0

package app

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"zentri.dev/zentri/cli/internal/hook"
	"zentri.dev/zentri/cli/internal/local"
	"zentri.dev/zentri/cli/internal/sandbox"
)

// hookSession is a session environment with a worktree, as zt start sets it.
func (h *harness) hookSession() string {
	h.t.Helper()
	h.sessionEnv()
	wt := filepath.Join(h.t.TempDir(), "wt")
	if err := os.MkdirAll(wt, 0o700); err != nil {
		h.t.Fatal(err)
	}
	h.env["ZENTRI_WORKTREE"] = wt
	return wt
}

func editPayload(path string) string {
	b, _ := json.Marshal(map[string]any{"tool_name": "Edit", "tool_input": map[string]any{"file_path": path}})
	return string(b)
}

func TestHookDoesNothingOutsideASession(t *testing.T) {
	h := newHarness(t)
	h.stdin = editPayload("/etc/passwd")
	out, errOut, err := h.run("hook", "claude-code", "pre-edit")
	if err != nil || out != "" || errOut != "" {
		t.Fatalf("out = %q, stderr = %q, err = %v", out, errOut, err)
	}
	if n := h.api.count(); n != 0 {
		t.Fatalf("called the coordinator %d times", n)
	}
}

func TestHookRefusesAnUnknownAgentOrEvent(t *testing.T) {
	h := newHarness(t)
	h.hookSession()
	for _, args := range [][]string{{"cursor", "pre-edit"}, {"claude-code", "stop"}, {"git", "post-shell"}} {
		if _, _, err := h.run(append([]string{"hook"}, args...)...); err == nil {
			t.Fatalf("zt hook %v succeeded", args)
		}
	}
}

func TestHookClaimsTheFileWithTheSessionToken(t *testing.T) {
	h := newHarness(t)
	wt := h.hookSession()
	h.api.handle("POST /v1/sessions/{id}/claims", func(w http.ResponseWriter, r *http.Request) {
		writeReply(w, 200, map[string]any{
			"granted": []any{map[string]any{"path": "src/a.go", "session_id": r.PathValue("id"), "expires_at": "2026-11-28T12:00:00Z"}},
			"denied":  []any{},
		})
	})
	h.stdin = editPayload(filepath.Join(wt, "src", "a.go"))
	out, _, err := h.run("hook", "claude-code", "pre-edit")
	if err != nil || out != "" {
		t.Fatalf("out = %q, err = %v", out, err)
	}
	calls := h.api.find("POST", "/v1/sessions/"+sessionID+"/claims")
	if len(calls) != 1 || calls[0].Auth != "Bearer "+fakeSessionToken {
		t.Fatalf("claims = %+v", calls)
	}
	if paths, _ := calls[0].Body["paths"].([]any); len(paths) != 1 || paths[0] != "src/a.go" {
		t.Fatalf("claim body = %v", calls[0].Body)
	}
}

func TestHookDeniesAHeldFile(t *testing.T) {
	h := newHarness(t)
	wt := h.hookSession()
	h.api.handle("POST /v1/sessions/{id}/claims", reply(200, map[string]any{
		"granted": []any{},
		"denied": []any{map[string]any{"path": "src/a.go", "holder": map[string]any{
			"session_id": "01900000-0000-7000-8000-00000000cafe", "user_id": userID, "user_handle": "bob",
			"intent_id": intentID, "intent_summary": "parser rework",
			"acquired_at": "2026-11-28T11:00:00Z", "expires_at": "2026-11-28T12:00:00Z",
		}}},
	}))
	h.stdin = editPayload(filepath.Join(wt, "src", "a.go"))
	out, _, err := h.run("hook", "claude-code", "pre-edit")
	if err != nil {
		t.Fatal(err)
	}
	var o struct {
		HookSpecificOutput struct{ HookEventName, PermissionDecision, PermissionDecisionReason string }
	}
	if err := json.Unmarshal([]byte(out), &o); err != nil {
		t.Fatalf("output %q: %v", out, err)
	}
	if s := o.HookSpecificOutput; s.HookEventName != "PreToolUse" || s.PermissionDecision != "deny" ||
		!strings.Contains(s.PermissionDecisionReason, "@bob (session 0000cafe") {
		t.Fatalf("output = %+v", s)
	}
}

func TestHookDeniesAnEditWhenTheSessionTokenIsMissing(t *testing.T) {
	h := newHarness(t)
	wt := h.hookSession()
	delete(h.env, "ZENTRI_SESSION_TOKEN_FILE")
	h.stdin = editPayload(filepath.Join(wt, "a.go"))
	out, _, err := h.run("hook", "claude-code", "pre-edit")
	if err != nil || !strings.Contains(out, `"permissionDecision":"deny"`) || !strings.Contains(out, "no session token") {
		t.Fatalf("out = %q, err = %v", out, err)
	}
	// The context hooks fail open and say why on stderr only.
	out, errOut, err := h.run("hook", "codex", "session-start")
	if err != nil || out != "" || !strings.Contains(errOut, "no session token") {
		t.Fatalf("out = %q, stderr = %q, err = %v", out, errOut, err)
	}
}

func TestHookSessionStartAsksForTheDigest(t *testing.T) {
	h := newHarness(t)
	h.hookSession()
	h.api.handle("POST /v1/sessions/{id}/heartbeat", reply(200, map[string]any{
		"id": sessionID, "status": "running", "digest": "1 new notice: bob released src/a.go",
	}))
	h.stdin = `{"hook_event_name":"SessionStart","source":"startup"}`
	out, _, err := h.run("hook", "claude-code", "session-start")
	if err != nil {
		t.Fatal(err)
	}
	want := `{"hookSpecificOutput":{"hookEventName":"SessionStart","additionalContext":"1 new notice: bob released src/a.go"}}` + "\n"
	if out != want {
		t.Fatalf("out = %q, want %q", out, want)
	}
	hb := h.api.find("POST", "/v1/sessions/"+sessionID+"/heartbeat")
	if len(hb) != 1 || hb[0].Body["digest"] != true || hb[0].Auth != "Bearer "+fakeSessionToken {
		t.Fatalf("heartbeats = %+v", hb)
	}
}

// TestHookInASandboxTakesFailOpenOnlyFromTheVariable runs the hook with the
// coordinator down and a state file that says edits fail open, as an agent
// in a sandbox could write one.
func TestHookInASandboxTakesFailOpenOnlyFromTheVariable(t *testing.T) {
	trusted := func(t *testing.T) sandbox.Marker {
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
	forged := func(t *testing.T) sandbox.Marker {
		m := trusted(t)
		if err := os.Chmod(m.Path, 0o666); err != nil {
			t.Fatal(err)
		}
		return m
	}
	cases := map[string]struct {
		marker   func(*testing.T) sandbox.Marker
		variable string
		allow    bool
	}{
		"no marker: the state file rules":   {marker: func(*testing.T) sandbox.Marker { return sandbox.Marker{} }, allow: true},
		"marker, no variable":               {marker: trusted},
		"marker, variable true":             {marker: trusted, variable: "true", allow: true},
		"marker, variable not exactly true": {marker: trusted, variable: "1"},
		"untrusted marker, variable true":   {marker: forged, variable: "true"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			wt := h.hookSession()
			h.sandbox = c.marker(t)
			h.hookTimings = hook.Timings{Budget: 200 * time.Millisecond, Attempt: 50 * time.Millisecond, Hard: time.Second, Quick: 200 * time.Millisecond, Commit: 200 * time.Millisecond, Backoff: 10 * time.Millisecond}
			if c.variable != "" {
				h.env["ZENTRI_EDITS_FAIL_OPEN"] = c.variable
			}
			state, _ := json.Marshal(local.SessionState{SessionID: sessionID, EditsFailOpen: true})
			if err := os.WriteFile(local.StatePath(h.env["ZENTRI_SESSION_TOKEN_FILE"]), state, 0o600); err != nil {
				t.Fatal(err)
			}
			h.api.handle("POST /v1/sessions/{id}/claims", func(w http.ResponseWriter, _ *http.Request) {
				apiError(w, http.StatusServiceUnavailable, "unavailable", "down")
			})
			h.stdin = editPayload(filepath.Join(wt, "a.go"))
			out, _, err := h.run("hook", "claude-code", "pre-edit")
			if err != nil {
				t.Fatal(err)
			}
			if denied := strings.Contains(out, `"permissionDecision":"deny"`); denied == c.allow {
				t.Fatalf("out = %q, want allow %v", out, c.allow)
			}
		})
	}
}
