// SPDX-License-Identifier: Apache-2.0

package app

import (
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func TestRetroEnableDisable(t *testing.T) {
	h := newHarness(t)
	h.login()
	on := true
	h.api.handle("PATCH /v1/projects/{id}/dispatch", func(w http.ResponseWriter, _ *http.Request) {
		writeReply(w, 200, map[string]any{"git_provider": nil, "service_provider": nil, "auto_dispatch": nil,
			"retro": on, "updated_at": nil, "updated_by": nil})
	})
	out, _, err := h.run("retro", "enable")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Retros are on for web.") {
		t.Fatalf("enable said %q", out)
	}
	on = false
	if out, _, err = h.run("retro", "disable"); err != nil || !strings.Contains(out, "Retros are off") {
		t.Fatalf("disable: %q %v", out, err)
	}
	patches := h.api.find("PATCH", "/v1/projects/"+projectID+"/dispatch")
	if len(patches) != 2 || !reflect.DeepEqual(patches[0].Body, map[string]any{"retro": true}) ||
		!reflect.DeepEqual(patches[1].Body, map[string]any{"retro": false}) {
		t.Fatalf("patches = %+v", patches)
	}
}

func TestRetroSessionPrintsDigest(t *testing.T) {
	h := newHarness(t)
	h.login()
	sid := "01900000-0000-7000-8000-0000000000c1"
	h.api.handle("GET /v1/sessions/{id}/retro", reply(200, map[string]any{
		"session_id": sid, "project_id": projectID, "outcome": "needs_human", "skills_version": nil,
		"signals":   map[string]any{"questions": 2, "repeat_questions": 1, "claim_conflicts": 1, "unclaimed_edits": 0, "failed_checks": 0},
		"snapshots": 1, "files_touched": []any{"a.go"}, "files_dropped": 0, "dropped": 1,
		"items": []any{
			map[string]any{"kind": "question", "at": "2026-12-07T10:00:00Z", "text": "which db?\x1b[2J", "answer": "postgres"},
			map[string]any{"kind": "claim_conflict", "at": "2026-12-07T10:01:00Z", "paths": []any{"a.go", "b.go"}, "holder": "ana"},
		},
	}))
	out, _, err := h.run("retro", "session", sid)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Session 000000c1, needs_human", "Signals: 2 questions (1 repeated), 1 claim conflicts",
		"question  text: which db?", "answer: postgres", "claim_conflict  holder: ana  paths: a.go, b.go", "1 older items left out"} {
		if !strings.Contains(out, want) {
			t.Fatalf("digest lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "\x1b") {
		t.Fatal("printed a terminal escape")
	}
	if _, _, err := h.run("retro", "session", "nope"); err == nil {
		t.Fatal("took a bad session ID")
	}
	if n := len(h.api.find("GET", "/v1/sessions/"+sid+"/retro")); n != 1 {
		t.Fatalf("%d reads", n)
	}
}
