// SPDX-License-Identifier: Apache-2.0

package app_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"zentri.dev/zentri/integrations/github-check/app"
)

// TestEndToEnd runs a signed webhook through the real clients, against fakes
// of GitHub and of the coordinator, from config files on disk.
func TestEndToEnd(t *testing.T) {
	gh, ghSrv := newFakeGitHub(t)
	for i := range 130 {
		gh.files = append(gh.files, fileEntry{Filename: "src/f" + string(rune('a'+i%26)) + strings.Repeat("x", i/26) + ".go"})
	}
	gh.files[0].PreviousFilename = "old/name.go"

	var mu sync.Mutex
	var got map[string]any
	coSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/projects/"+testProject+"/merge-check" ||
			r.Header.Get("Authorization") != "Bearer "+configToken {
			http.Error(w, `{"error":{"code":"forbidden","message":"no"}}`, http.StatusForbidden)
			return
		}
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		_ = json.Unmarshal(b, &got)
		mu.Unlock()
		_, _ = io.WriteString(w, `{"conclusion":"failure","summary":"1 file is held by another session.","session_id":"s-ben",
			"findings":[{"rule":"held","path":"src/fa.go","session_id":"s-ana","intent_id":"i-ana"}]}`)
	}))
	defer coSrv.Close()

	files := newConfigFiles(t)
	env := files.env()
	env[app.EnvServer] = coSrv.URL
	env[app.EnvGitHubAPIURL] = ghSrv.URL
	cfg, err := load(env)
	if err != nil {
		t.Fatal(err)
	}
	co := app.NewCoordinatorClient(cfg.ServerURL, cfg.IntegrationToken)
	co.RetryDelays = []time.Duration{time.Millisecond, time.Millisecond}
	h := app.NewHandler(app.HandlerConfig{
		WebhookSecret: cfg.WebhookSecret,
		Repos:         cfg.Repos,
		GitHub:        app.NewGitHubClient(cfg.GitHubAPIURL, cfg.AppID, cfg.PrivateKey),
		Coordinator:   co,
	})
	srv := httptest.NewServer(h)
	defer srv.Close()

	post := func(body []byte) int {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, srv.URL, strings.NewReader(string(body)))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-GitHub-Event", "pull_request")
		req.Header.Set(app.SignatureHeader, sign(configSecret, body))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		h.Wait()
		return resp.StatusCode
	}

	if code := post(prEvent(t, "opened")); code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", code)
	}
	mu.Lock()
	sent := got
	mu.Unlock()
	if sent["head_ref"] != testHeadRef || sent["head_sha"] != testHeadSHA || sent["base_ref"] != "main" || sent["pull_request"] != float64(7) {
		t.Fatalf("coordinator got %v", sent)
	}
	if paths := sent["files"].([]any); len(paths) != 131 || paths[1] != "old/name.go" {
		t.Fatalf("coordinator got %d files", len(paths))
	}
	runs := gh.runs()
	if len(runs) != 1 {
		t.Fatalf("check runs = %d, want 1", len(runs))
	}
	out := runs[0]["output"].(map[string]any)
	if runs[0]["conclusion"] != "failure" || runs[0]["head_sha"] != testHeadSHA ||
		!strings.Contains(out["text"].(string), "held: src/fa.go (session s-ana, intent i-ana)") {
		t.Fatalf("check run = %v", runs[0])
	}
	if n := len(gh.tokens()); n != 1 {
		t.Fatalf("token calls = %d, want 1 shared by listing and posting", n)
	}

	// With the coordinator gone, the check fails closed.
	coSrv.Close()
	if code := post(prEvent(t, "synchronize")); code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", code)
	}
	runs = gh.runs()
	if len(runs) != 2 {
		t.Fatalf("check runs = %d, want 2", len(runs))
	}
	out = runs[1]["output"].(map[string]any)
	if runs[1]["conclusion"] != "failure" || out["title"] != "Zentri merge check could not run" {
		t.Fatalf("check run = %v, want a failure", runs[1])
	}
}
