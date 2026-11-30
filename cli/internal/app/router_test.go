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

const routerSettings = `{
  "enabled": true,
  "models": {"claude": {"cheap": "claude-haiku-4-5", "frontier": "claude-opus-4-1"}},
  "frontier_terms": ["billing"],
  "cheap_terms": [],
  "llm": true
}`

// routerView is the server's view of routerSettings.
func routerView(t *testing.T) map[string]any {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal([]byte(routerSettings), &v); err != nil {
		t.Fatal(err)
	}
	v["defaults"] = map[string]any{"frontier_terms": []string{"architecture", "security"}, "cheap_terms": []string{"typo", "docs"}}
	v["llm_available"] = false
	v["updated_at"] = "2026-11-24T10:00:00Z"
	return v
}

func TestRouterShowSaysTheSettings(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.api.handle("GET /v1/projects/{id}/router", reply(200, routerView(t)))

	out, _, err := h.run("router", "show")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Model router of web: on, for sessions started with --credential api-key\n",
		"  claude    cheap claude-haiku-4-5, frontier claude-opus-4-1\n",
		"  LLM tiebreak  on, but the coordinator has no LLM, so the rules decide alone\n",
		"  frontier terms  architecture, security; the project adds billing\n",
		"  cheap terms     typo, docs\n",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("show lacks %q:\n%s", want, out)
		}
	}

	out, _, err = h.run("router", "show", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if want := asDecoded(t, routerView(t)); !reflect.DeepEqual(got, want) {
		t.Fatalf("--json = %v, want the server's view %v", got, want)
	}
}

func TestRouterSetSendsTheFile(t *testing.T) {
	for _, from := range []string{"file", "stdin"} {
		t.Run(from, func(t *testing.T) {
			h := newHarness(t)
			h.login()
			h.api.handle("PUT /v1/projects/{id}/router", reply(200, routerView(t)))
			file := "-"
			if from == "file" {
				file = filepath.Join(t.TempDir(), "router.json")
				if err := os.WriteFile(file, []byte(routerSettings), 0o600); err != nil {
					t.Fatal(err)
				}
			} else {
				h.stdin = routerSettings
			}

			out, _, err := h.run("router", "set", "--file", file)
			if err != nil {
				t.Fatal(err)
			}
			puts := h.api.find("PUT", "/v1/projects/"+projectID+"/router")
			var want map[string]any
			_ = json.Unmarshal([]byte(routerSettings), &want)
			if len(puts) != 1 || !reflect.DeepEqual(puts[0].Body, want) {
				t.Fatalf("puts = %+v, want one with %v", puts, want)
			}
			if !strings.Contains(out, "Model router of web: on") {
				t.Fatalf("set does not show the settings:\n%s", out)
			}
		})
	}
}

func TestRouterSetRefusesAFileItCannotReadStrictly(t *testing.T) {
	for name, body := range map[string]string{
		"misspelled field": `{"enable": true}`,
		"two values":       `{"enabled": true} {}`,
		"not JSON":         `enabled: true`,
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.login()
			h.stdin = body
			if _, _, err := h.run("router", "set", "--file", "-"); err == nil {
				t.Fatal("set took the file")
			}
			if n := h.api.count(); n != 0 {
				t.Fatalf("zt made %d requests with a bad file", n)
			}
		})
	}
}

func TestRouterSetSaysOnlyALeadMaySetIt(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.stdin = routerSettings
	h.api.handle("PUT /v1/projects/{id}/router", func(w http.ResponseWriter, _ *http.Request) {
		apiError(w, 403, "forbidden", "a lead role is required")
	})
	_, _, err := h.run("router", "set", "--file", "-")
	if err == nil || !strings.Contains(err.Error(), "only a lead of web may set its router") {
		t.Fatalf("err = %v, want it to say only a lead may", err)
	}
}
