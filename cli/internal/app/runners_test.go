// SPDX-License-Identifier: Apache-2.0

package app

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const (
	testRunnerID    = "01900000-0000-7000-8000-0000000000d1"
	fakeRunnerToken = "zt_r_FAKE-test-runner-token-not-real"
)

func runnerFix() map[string]any {
	return map[string]any{
		"id": testRunnerID, "name": "build-1", "agents": []string{"claude"}, "providers": []string{"team"},
		"project_ids": []string{projectID}, "created_at": "2026-11-24T10:00:00Z", "last_seen_at": nil,
	}
}

func (h *harness) serveRunnerList() {
	h.api.handle("GET /v1/runners", reply(200, map[string]any{"runners": []any{runnerFix()}}))
}

// The token goes to a new 0600 file and never to the terminal.
func TestRunnerRegisterWritesTokenFile(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.api.handle("POST /v1/runners", reply(201, map[string]any{
		"runner": runnerFix(), "token": fakeRunnerToken,
		"token_info": map[string]any{"id": "t1", "kind": "runner"},
	}))
	path := filepath.Join(t.TempDir(), "runner.token")
	out, _, err := h.run("runner", "register", "build-1", "--agent", "claude", "--project", "web",
		"--provider", "team", "--token-file", path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Registered runner build-1.") || !strings.Contains(out, path) {
		t.Fatalf("output:\n%s", out)
	}
	posts := h.api.find("POST", "/v1/runners")
	want := map[string]any{"name": "build-1", "agents": []any{"claude"}, "project_ids": []any{projectID}, "providers": []any{"team"}}
	if len(posts) != 1 || !reflect.DeepEqual(posts[0].Body, want) {
		t.Fatalf("posts = %+v", posts)
	}
	raw, err := os.ReadFile(path) //nolint:gosec // The test's own temp file.
	if err != nil || string(raw) != fakeRunnerToken+"\n" {
		t.Fatalf("token file = %q, %v", raw, err)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Fatalf("token file mode = %v", fi.Mode())
	}

	// An existing file is never overwritten, and nothing is registered.
	if _, _, err := h.run("runner", "register", "build-2", "--agent", "claude", "--project", "web", "--token-file", path); err == nil {
		t.Fatal("register overwrote an existing token file")
	}
	if len(h.api.find("POST", "/v1/runners")) != 1 {
		t.Fatal("register called the API with an unusable token file")
	}
}

// A refused registration leaves no empty token file behind.
func TestRunnerRegisterForbiddenRemovesFile(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.api.handle("POST /v1/runners", func(w http.ResponseWriter, _ *http.Request) { apiError(w, 403, "forbidden", "forbidden") })
	path := filepath.Join(t.TempDir(), "runner.token")
	_, _, err := h.run("runner", "register", "build-1", "--agent", "claude", "--project", "web", "--token-file", path)
	if err == nil || !strings.Contains(err.Error(), "only an admin") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("token file left behind: %v", err)
	}
}

func TestRunnerLsRetireAndMap(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.serveRunnerList()
	h.api.handle("DELETE /v1/runners/{id}", reply(200, runnerFix()))
	h.api.handle("PUT /v1/runners/{id}/mappings/{agent}", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Provider *string `json:"provider"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		reply(200, map[string]any{"runner_id": testRunnerID, "agent": r.PathValue("agent"), "provider_name": in.Provider})(w, r)
	})

	out, _, err := h.run("runner", "ls")
	if err != nil || !strings.Contains(out, "build-1") || !strings.Contains(out, "never seen") || !strings.Contains(out, "team") {
		t.Fatalf("ls: %v\n%s", err, out)
	}
	out, _, err = h.run("runner", "map", "build-1", "claude", "rita-key")
	if err != nil || !strings.Contains(out, "use provider rita-key") {
		t.Fatalf("map: %v\n%s", err, out)
	}
	puts := h.api.find("PUT", "/v1/runners/"+testRunnerID+"/mappings/claude")
	if len(puts) != 1 || !reflect.DeepEqual(puts[0].Body, map[string]any{"provider": "rita-key"}) {
		t.Fatalf("map body = %+v", puts)
	}
	for _, args := range [][]string{{"build-1", "claude"}, {"build-1", "claude", "x", "--clear"}} {
		if _, _, err := h.run(append([]string{"runner", "map"}, args...)...); err == nil {
			t.Fatalf("map %v: no error", args)
		}
	}
	if _, _, err := h.run("runner", "map", "build-1", "claude", "--clear"); err != nil {
		t.Fatal(err)
	}
	puts = h.api.find("PUT", "/v1/runners/"+testRunnerID+"/mappings/claude")
	if len(puts) != 2 || !reflect.DeepEqual(puts[1].Body, map[string]any{"provider": nil}) {
		t.Fatalf("clear body = %+v", puts)
	}
	out, _, err = h.run("runner", "retire", "build-1")
	if err != nil || !strings.Contains(out, "Retired runner build-1") || len(h.api.find("DELETE", "/v1/runners/"+testRunnerID)) != 1 {
		t.Fatalf("retire: %v\n%s", err, out)
	}
	if _, _, err := h.run("runner", "retire", "nope"); err == nil || !strings.Contains(err.Error(), `no runner "nope"`) {
		t.Fatalf("unknown runner: %v", err)
	}
}

func TestDispatchResolvesASuffix(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.api.handle("GET /v1/projects/{id}/intents", reply(200, map[string]any{"intents": []any{
		map[string]any{"id": intentID, "project_id": projectID, "status": "queued"},
		map[string]any{"id": matchedID, "project_id": projectID, "status": "queued"},
		map[string]any{"id": "01900000-0000-7000-8000-00000001cc01", "project_id": projectID, "status": "queued"},
	}}))
	h.api.handle("POST /v1/intents/{id}/dispatch", reply(200, map[string]any{
		"intent_id": intentID, "dispatch": "approved", "agent": "codex", "provider_name": "team",
		"provider_kind": "service", "runner_id": nil, "expires_at": "2026-11-25T10:00:00Z",
	}))
	out, _, err := h.run("dispatch", "0000cc01", "--agent", "codex")
	if err != nil {
		t.Fatal(err)
	}
	posts := h.api.find("POST", "/v1/intents/"+intentID+"/dispatch")
	if len(posts) != 1 || !reflect.DeepEqual(posts[0].Body, map[string]any{"agent": "codex"}) {
		t.Fatalf("posts = %+v", posts)
	}
	for _, want := range []string{"codex on the project's service provider team", "by 2026-11-25 10:00:00 UTC"} {
		if !strings.Contains(out, want) {
			t.Fatalf("output lacks %q:\n%s", want, out)
		}
	}
	for arg, msg := range map[string]string{"cc0": "at least 4", "cc01": "2 queued intents", "ffff": "no queued intent"} {
		if _, _, err := h.run("dispatch", arg); err == nil || !strings.Contains(err.Error(), msg) {
			t.Fatalf("dispatch %s: %v, want %q", arg, err, msg)
		}
	}
}

func TestDispatchForbidden(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.api.handle("POST /v1/intents/{id}/dispatch", func(w http.ResponseWriter, _ *http.Request) { apiError(w, 403, "forbidden", "forbidden") })
	if _, _, err := h.run("dispatch", intentID); err == nil || !strings.Contains(err.Error(), "as a lead") {
		t.Fatalf("err = %v", err)
	}
	if posts := h.api.find("POST", "/v1/intents/"+intentID+"/dispatch"); len(posts) != 1 || len(posts[0].Body) != 0 {
		t.Fatalf("default agent sent: %+v", posts)
	}
}

func TestRunnerSettingsSet(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.serveTriggerList()
	settings := map[string]any{
		"git_provider":     "gh-app",
		"service_provider": map[string]any{"providers": map[string]any{"claude": "team"}, "daily_cap": 5, "expires_at": "2026-12-01T10:00:00Z"},
		"auto_dispatch":    nil, "updated_at": "2026-11-24T10:00:00Z", "updated_by": "alice",
	}
	h.api.handle("GET /v1/projects/{id}/dispatch", reply(200, settings))
	h.api.handle("PATCH /v1/projects/{id}/dispatch", reply(200, settings))

	out, _, err := h.run("runner", "settings")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"git provider  gh-app", "claude=team, at most 5 runs a day, until 2026-12-01 10:00:00 UTC", "auto-dispatch off"} {
		if !strings.Contains(out, want) {
			t.Fatalf("show lacks %q:\n%s", want, out)
		}
	}

	week := "2026-12-01T10:00:00Z"
	for _, tc := range []struct {
		args []string
		want map[string]any
	}{
		{[]string{"--git-provider", "gh-app"}, map[string]any{"git_provider": "gh-app"}},
		{[]string{"--no-git-provider", "--no-service", "--no-auto"},
			map[string]any{"git_provider": nil, "service_provider": nil, "auto_dispatch": nil}},
		{[]string{"--service", "claude=team", "--daily-cap", "5"},
			map[string]any{"service_provider": map[string]any{"providers": map[string]any{"claude": "team"}, "daily_cap": float64(5), "expires_at": week}}},
		{[]string{"--auto-trigger", "nightly", "--days", "1"},
			map[string]any{"auto_dispatch": map[string]any{"triggers": []any{triggerID}, "agent": "claude", "expires_at": "2026-11-25T10:00:00Z"}}},
	} {
		before := len(h.api.find("PATCH", "/v1/projects/"+projectID+"/dispatch"))
		if _, _, err := h.run(append([]string{"runner", "settings", "set"}, tc.args...)...); err != nil {
			t.Fatalf("%v: %v", tc.args, err)
		}
		patches := h.api.find("PATCH", "/v1/projects/"+projectID+"/dispatch")
		if len(patches) != before+1 || !reflect.DeepEqual(patches[before].Body, tc.want) {
			t.Fatalf("%v: body %v, want %v", tc.args, patches[len(patches)-1].Body, tc.want)
		}
	}

	calls := h.api.count()
	for _, args := range [][]string{
		{},
		{"--service", "claude=team"},
		{"--service", "claude", "--daily-cap", "1"},
		{"--daily-cap", "3"},
		{"--no-service", "--daily-cap", "3"},
		{"--git-provider", "x", "--no-git-provider"},
		{"--auto-trigger", "nightly", "--no-auto"},
		{"--git-provider", "x", "--days", "91"},
	} {
		if _, _, err := h.run(append([]string{"runner", "settings", "set"}, args...)...); err == nil {
			t.Fatalf("%v: no error", args)
		}
	}
	// Each refusal costs at most the project lookup, never a PATCH.
	if n := len(h.api.find("PATCH", "/v1/projects/"+projectID+"/dispatch")); n != 4 {
		t.Fatalf("%d patches after refusals (calls before %d)", n, calls)
	}
}
