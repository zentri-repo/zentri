// SPDX-License-Identifier: Apache-2.0

package app

import (
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"zentri.dev/zentri/adapters"
	"zentri.dev/zentri/cli/internal/kit"
)

// routed is a route that applies model, as the coordinator returns it.
func routed(agent, model string) map[string]any {
	return map[string]any{
		"agent": agent, "auth": "api_key", "tier": "cheap", "model": model, "rule": "cheap_term", "classifier": "rules",
	}
}

// serveRoute answers every registration with new work and route, which
// may be nil for a reply with no route.
func (h *harness) serveRoute(route map[string]any) {
	res := registeredActive("new", checkFix("new", []string{}, nil))
	if route != nil {
		res["route"] = route
	}
	h.api.handle("POST /v1/projects/{id}/intents", reply(201, res))
}

// askedRoute is the route of the one registration zt made.
func (h *harness) askedRoute() any {
	h.t.Helper()
	reg := h.api.find("POST", "/v1/projects/"+projectID+"/intents")
	if len(reg) != 1 {
		h.t.Fatalf("registrations = %+v, want one", reg)
	}
	return reg[0].Body["route"]
}

func TestStartPassesTheRoutedModelToEachAgent(t *testing.T) {
	for _, tc := range []struct {
		agent, model string
	}{
		{kit.Claude, "claude-haiku-4-5"},
		{kit.Codex, "gpt-5.1-codex-mini"},
		{kit.OpenCode, "anthropic/claude-haiku-4-5"},
	} {
		t.Run(tc.agent, func(t *testing.T) {
			h := newHarness(t)
			h.login()
			h.serveRoute(routed(tc.agent, tc.model))
			h.launch.worktree = kitWorktree(t)
			h.env["CODEX_HOME"] = filepath.Join(t.TempDir(), "codex")

			out, _, err := h.run("start", "--credential", "api-key", "--agent", tc.agent, prompt)
			if err != nil {
				t.Fatal(err)
			}
			if want := map[string]any{"agent": tc.agent, "auth": "api_key"}; !reflect.DeepEqual(h.askedRoute(), want) {
				t.Fatalf("route asked = %v, want %v", h.askedRoute(), want)
			}
			args := h.launch.prepArgs
			cfg := h.launch.prepEnv["OPENCODE_CONFIG_CONTENT"]
			if tc.agent == kit.OpenCode {
				if slices.Contains(args, "--model") || !strings.Contains(cfg, `"model":"`+tc.model+`"`) {
					t.Fatalf("args = %q, OPENCODE_CONFIG_CONTENT = %s; want the model in the config only", args, cfg)
				}
			} else if !slices.Equal(args[len(args)-2:], []string{"--model", tc.model}) {
				t.Fatalf("args = %q, want them to end with --model %s", args, tc.model)
			}
			if want := "  model     " + tc.model + " (cheap tier, rule cheap_term)\n"; !strings.Contains(out, want) {
				t.Fatalf("stdout lacks %q:\n%s", want, out)
			}
		})
	}
}

func TestStartKeepsTheAgentsModelWhenTheRouteAppliesNone(t *testing.T) {
	bad := routed(kit.Claude, "--dangerously-skip-permissions")
	for _, tc := range []struct {
		name     string
		route    map[string]any
		wantLine string // "" means no model line
		wantErr  string
	}{
		{"subscription", map[string]any{"agent": "claude", "auth": "subscription", "tier": "cheap", "rule": "cheap_term", "classifier": "rules", "skipped": "subscription"},
			"agent default (not routed: the agent runs on a subscription; --credential api-key routes an API key session)", ""},
		{"router off", map[string]any{"agent": "claude", "auth": "subscription", "skipped": "disabled"},
			"agent default (not routed: the project's router is off)", ""},
		{"no route", nil, "", ""},
		{"not a model name", bad, "agent default (not routed: the routed name is not a model name)", "is not a model name"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.login()
			h.serveRoute(tc.route)
			h.launch.worktree = kitWorktree(t)

			out, errOut, err := h.run("start", prompt)
			if err != nil {
				t.Fatal(err)
			}
			if slices.Contains(h.launch.prepArgs, "--model") {
				t.Fatalf("Prepare args = %q, want no --model", h.launch.prepArgs)
			}
			if got := h.askedRoute(); !reflect.DeepEqual(got, map[string]any{"agent": "claude", "auth": "subscription"}) {
				t.Fatalf("route asked = %v, want claude on a subscription", got)
			}
			if tc.wantLine == "" {
				if strings.Contains(out, "  model ") {
					t.Fatalf("stdout has a model line:\n%s", out)
				}
			} else if !strings.Contains(out, "  model     "+tc.wantLine+"\n") {
				t.Fatalf("stdout lacks the model line %q:\n%s", tc.wantLine, out)
			}
			if tc.wantErr != "" && !strings.Contains(errOut, tc.wantErr) {
				t.Fatalf("stderr lacks %q:\n%s", tc.wantErr, errOut)
			}
		})
	}
}

func TestStartDeclaresTheCredentialFromTheEnvironment(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.serveRoute(nil)
	h.env["ZENTRI_CREDENTIAL"] = "api-key"
	if _, _, err := h.run("start", prompt); err != nil {
		t.Fatal(err)
	}
	if got := h.askedRoute(); !reflect.DeepEqual(got, map[string]any{"agent": "claude", "auth": "api_key"}) {
		t.Fatalf("route asked = %v, want claude on an API key", got)
	}
}

func TestStartAsksNoRouteForAnAgentThatPicksItsOwnModel(t *testing.T) {
	for _, agent := range []string{"fake-agent --fast", "claude --model claude-opus-4-1", "codex -m gpt-5", "claude --model=x"} {
		t.Run(agent, func(t *testing.T) {
			h := newHarness(t)
			h.login()
			h.serveRoute(nil)
			h.env["CODEX_HOME"] = filepath.Join(t.TempDir(), "codex")
			if _, _, err := h.run("start", "--credential", "api-key", "--agent", agent, prompt); err != nil {
				t.Fatal(err)
			}
			if got := h.askedRoute(); got != nil {
				t.Fatalf("route asked = %v, want none", got)
			}
		})
	}
}

func TestStartRefusesAnUnknownCredentialBeforeRegistering(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.serveRoute(nil)
	_, _, err := h.run("start", "--credential", "oauth", prompt)
	if err == nil || !strings.Contains(err.Error(), "api-key or subscription") {
		t.Fatalf("err = %v, want it to name api-key and subscription", err)
	}
	if n := h.api.count(); n != 0 {
		t.Fatalf("zt made %d requests before refusing", n)
	}
}

func TestStartInASandboxPutsTheRoutedModelOnTheCommandLine(t *testing.T) {
	for _, tc := range []struct {
		agent, model string
		wantArgs     []string
		wantConfig   string
	}{
		{kit.Claude, "claude-haiku-4-5", []string{"claude", "--model", "claude-haiku-4-5"}, ""},
		{kit.Codex, "gpt-5.1-codex-mini", []string{"codex", "--model", "gpt-5.1-codex-mini"}, ""},
		{kit.OpenCode, "anthropic/claude-haiku-4-5", []string{"opencode", "--standalone", "--prompt"}, `{"model":"anthropic/claude-haiku-4-5"}`},
	} {
		t.Run(tc.agent, func(t *testing.T) {
			h := newHarness(t)
			h.login()
			h.serveRoute(routed(tc.agent, tc.model))
			if _, _, err := h.run("start", "--launcher", "openshell", "--credential", "api-key", "--agent", tc.agent, prompt); err != nil {
				t.Fatal(err)
			}
			spec := h.shell.specs[0]
			if !slices.Equal(spec.AgentCommand, tc.wantArgs) || spec.Prompt != prompt {
				t.Fatalf("AgentCommand = %q, Prompt = %q; want %q", spec.AgentCommand, spec.Prompt, tc.wantArgs)
			}
			if got := spec.Env["OPENCODE_CONFIG_CONTENT"]; got != tc.wantConfig {
				t.Fatalf("OPENCODE_CONFIG_CONTENT = %q, want %q", got, tc.wantConfig)
			}
		})
	}
}

func TestStartQueuedAsksForARoute(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.api.handle("GET /v1/intents/"+intentID, reply(200, intentFix(intentID, "queued", "active_duplicate")))
	started := registeredActive("active_duplicate", nil)
	delete(started, "check")
	started["route"] = routed(kit.Claude, "claude-haiku-4-5")
	h.api.handle("POST /v1/intents/{id}/start", reply(201, started))
	h.launch.worktree = kitWorktree(t)

	out, _, err := h.run("start", "--queued", intentID, "--credential", "api-key")
	if err != nil {
		t.Fatal(err)
	}
	starts := h.api.find("POST", "/v1/intents/"+intentID+"/start")
	version, err := adapters.TemplateSkillsVersion()
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]any{"route": map[string]any{"agent": "claude", "auth": "api_key"}, "skills_version": version}; len(starts) != 1 || !reflect.DeepEqual(starts[0].Body, want) {
		t.Fatalf("starts = %+v, want one with body %v", starts, want)
	}
	if args := h.launch.prepArgs; !slices.Equal(args[len(args)-2:], []string{"--model", "claude-haiku-4-5"}) {
		t.Fatalf("Prepare args = %q", args)
	}
	if !strings.Contains(out, "  model     claude-haiku-4-5 (cheap tier, rule cheap_term)") {
		t.Fatalf("stdout lacks the model line:\n%s", out)
	}
}
