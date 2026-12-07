// SPDX-License-Identifier: Apache-2.0

package app

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"zentri.dev/zentri/cli/internal/client"
)

const documentID = "01900000-0000-7000-8000-0000000000e1"

func documentFix(extra map[string]any) map[string]any {
	d := map[string]any{
		"id": documentID, "project_id": projectID, "title": "Deploy runbook", "bytes": 12,
		"author": map[string]any{"id": userID, "handle": "alice"}, "redacted": false, "embedded": true,
		"created_at": "2026-11-24T09:00:00Z",
	}
	for k, v := range extra {
		d[k] = v
	}
	return d
}

func TestContextAddSendsTheFile(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.api.handle("POST /v1/projects/{id}/context", reply(201, documentFix(map[string]any{"redacted": true, "embedded": false})))
	file := filepath.Join(t.TempDir(), "runbook.md")
	if err := os.WriteFile(file, []byte("# Deploy\nRun make.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, err := h.run("context", "add", file, "--title", "Deploy runbook")
	if err != nil {
		t.Fatal(err)
	}
	posts := h.api.find("POST", "/v1/projects/"+projectID+"/context")
	if len(posts) != 1 || posts[0].Body["title"] != "Deploy runbook" || posts[0].Body["body"] != "# Deploy\nRun make.\n" {
		t.Fatalf("posts = %+v", posts)
	}
	for _, want := range []string{"Added document 000000e1", "redacted part of it", "ranks by its words only"} {
		if !strings.Contains(out, want) {
			t.Errorf("output %q lacks %q", out, want)
		}
	}
}

func TestContextAddReadsStdin(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.stdin = "notes from stdin"
	h.api.handle("POST /v1/projects/{id}/context", reply(201, documentFix(nil)))
	if _, _, err := h.run("context", "add", "-", "--title", "Notes"); err != nil {
		t.Fatal(err)
	}
	if posts := h.api.find("POST", "/v1/projects/"+projectID+"/context"); len(posts) != 1 || posts[0].Body["body"] != "notes from stdin" {
		t.Fatalf("posts = %+v", posts)
	}
}

func TestContextAddRefusesBeforeSending(t *testing.T) {
	for name, tc := range map[string]struct {
		title, stdin, want string
	}{
		"too big":    {"T", strings.Repeat("a", client.MaxContextBody+1), "over 65536 bytes"},
		"binary":     {"T", "a\x00b", "not UTF-8 text"},
		"empty":      {"T", " \n", "is empty"},
		"two lines":  {"a\nb", "text", "one line"},
		"long title": {strings.Repeat("t", client.MaxContextTitle+1), "text", "one line"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.login()
			h.stdin = tc.stdin
			_, _, err := h.run("context", "add", "-", "--title", tc.title)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			if n := len(h.api.find("POST", "/v1/projects/"+projectID+"/context")); n != 0 {
				t.Fatalf("%d posts, want none", n)
			}
		})
	}
}

func TestContextAddNamesTheRoleOn403(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.stdin = "text"
	h.api.handle("POST /v1/projects/{id}/context", func(w http.ResponseWriter, _ *http.Request) {
		apiError(w, 403, "forbidden", "forbidden")
	})
	_, _, err := h.run("context", "add", "-", "--title", "T")
	if err == nil || !strings.Contains(err.Error(), "engineer or above") {
		t.Fatalf("err = %v", err)
	}
}

func TestContextShowPrintsTheBodySafely(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.api.handle("GET /v1/projects/{id}/context", reply(200, map[string]any{"documents": []any{documentFix(nil)}}))
	h.api.handle("GET /v1/projects/{id}/context/{doc}", reply(200, documentFix(map[string]any{"body": "line one\n\x1b[31mred\x1b[0m"})))
	out, _, err := h.run("context", "show", "00e1")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "\x1b") || !strings.Contains(out, "line one") || !strings.Contains(out, "by @alice") {
		t.Fatalf("output = %q", out)
	}
}

func TestContextRmAsksAndNeedsYesWithoutATerminal(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.api.handle("GET /v1/projects/{id}/context/{doc}", reply(200, documentFix(map[string]any{"body": "text"})))
	h.api.handle("DELETE /v1/projects/{id}/context/{doc}", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
	path := "/v1/projects/" + projectID + "/context/" + documentID

	if _, _, err := h.run("context", "rm", documentID); err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("no terminal: err = %v", err)
	}
	h.tty, h.stdin = true, "n\n"
	if _, _, err := h.run("context", "rm", documentID); err != nil {
		t.Fatal(err)
	}
	if n := len(h.api.find("DELETE", path)); n != 0 {
		t.Fatalf("declined, but %d deletes", n)
	}
	h.tty = false
	out, _, err := h.run("context", "rm", documentID, "--yes")
	if err != nil || !strings.Contains(out, "Removed document 000000e1") {
		t.Fatalf("out = %q, err = %v", out, err)
	}
	if n := len(h.api.find("DELETE", path)); n != 1 {
		t.Fatalf("%d deletes, want 1", n)
	}
}

func TestContextSearchSendsKindsAndPrintsAuthors(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.api.handle("GET /v1/projects/{id}/context/search", reply(200, map[string]any{"results": []any{
		map[string]any{"kind": "document", "id": documentID, "title": "Deploy runbook", "snippet": "Run make.", "score": 0.8,
			"author": map[string]any{"id": userID, "handle": "alice"}, "created_at": "2026-11-24T09:00:00Z"},
		map[string]any{"kind": "decision", "id": triggerID, "title": "Use make", "snippet": "We use make.", "score": 0.5,
			"created_at": "2026-11-24T09:00:00Z"},
	}}))
	out, _, err := h.run("context", "search", "deploy", "--kind", "document,decision", "--limit", "5")
	if err != nil {
		t.Fatal(err)
	}
	calls := h.api.find("GET", "/v1/projects/"+projectID+"/context/search")
	if len(calls) != 1 || calls[0].Query != "kind=document%2Cdecision&limit=5&q=deploy" {
		t.Fatalf("calls = %+v", calls)
	}
	if !strings.Contains(out, "Deploy runbook by @alice") || strings.Contains(out, "Use make by") {
		t.Fatalf("output = %q", out)
	}
	if _, _, err := h.run("context", "search", "deploy", "--kind", "chat"); err == nil || !strings.Contains(err.Error(), "--kind") {
		t.Fatalf("bad kind: err = %v", err)
	}
}

func TestParseSizeTakesBytesAndBinarySuffixes(t *testing.T) {
	for in, want := range map[string]int64{"0": 0, "65536": 65536, "64KiB": 65536, "1 MiB": 1 << 20, "1048576": 1 << 20} {
		if got, err := parseSize(in); err != nil || got != want {
			t.Errorf("parseSize(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"", "-1", "2MiB", "1048577", "64KB", "64k", "1.5MiB", "lots"} {
		if _, err := parseSize(in); err == nil {
			t.Errorf("parseSize(%q) took it", in)
		}
	}
}

func TestContextBudgetShowsAndSets(t *testing.T) {
	h := newHarness(t)
	h.login()
	out, _, err := h.run("context", "budget")
	if err != nil {
		t.Fatal(err)
	}
	// The fake's projects carry no budget, so show prints what it reads.
	if !strings.Contains(out, "web's context budget is 0") {
		t.Fatalf("budget = %q", out)
	}
	h.api.handle("PATCH /v1/projects/{id}", func(w http.ResponseWriter, r *http.Request) {
		writeReply(w, 200, map[string]any{"id": r.PathValue("id"), "name": "web", "context_budget_bytes": 16384})
	})
	out, _, err = h.run("context", "budget", "set", "16KiB")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Each session in web may receive 16 KiB") {
		t.Fatalf("set = %q", out)
	}
	calls := h.api.find("PATCH", "/v1/projects/"+projectID)
	if len(calls) != 1 || calls[0].Body["context_budget_bytes"] != float64(16384) || len(calls[0].Body) != 1 {
		t.Fatalf("PATCH calls = %+v", calls)
	}
}

func TestContextBudgetSetRefusesBeforeSendingAndNamesTheRole(t *testing.T) {
	h := newHarness(t)
	h.login()
	if _, _, err := h.run("context", "budget", "set", "2MiB"); err == nil || !strings.Contains(err.Error(), "0 to 1048576") {
		t.Fatalf("err = %v", err)
	}
	if n := len(h.api.find("PATCH", "/v1/projects/"+projectID)); n != 0 {
		t.Fatalf("sent %d PATCH calls for a bad size", n)
	}
	h.api.handle("PATCH /v1/projects/{id}", func(w http.ResponseWriter, _ *http.Request) {
		apiError(w, 403, "forbidden", "forbidden")
	})
	if _, _, err := h.run("context", "budget", "set", "0"); err == nil || !strings.Contains(err.Error(), "lead or admin") {
		t.Fatalf("err = %v", err)
	}
}
