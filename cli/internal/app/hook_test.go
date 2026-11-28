// SPDX-License-Identifier: Apache-2.0

package app

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
