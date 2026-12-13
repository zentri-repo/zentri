// SPDX-License-Identifier: Apache-2.0

package adapters

import (
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func managedFiles(t *testing.T, agent string) map[string][]byte {
	t.Helper()
	files, err := Managed(agent)
	if err != nil {
		t.Fatalf("Managed(%s): %v", agent, err)
	}
	out := map[string][]byte{}
	for _, f := range files {
		out[f.Path] = f.Data
	}
	return out
}

var tokenShape = regexp.MustCompile(`(zt_[usairb]_|ztinv_)[A-Za-z0-9_-]{8,}`)

func TestManagedKitsStayUnderEtcWithoutPlaceholdersOrSecrets(t *testing.T) {
	for _, agent := range ManagedAgents {
		for p, data := range managedFiles(t, agent) {
			if !strings.HasPrefix(p, "etc/") || strings.Contains(p, "..") || strings.HasPrefix(p, "/") {
				t.Errorf("%s: %q is not a path under etc/", agent, p)
			}
			s := string(data)
			if strings.Contains(s, "@ZENTRI") {
				t.Errorf("%s: %s keeps a placeholder", agent, p)
			}
			if tokenShape.MatchString(s) {
				t.Errorf("%s: %s holds something shaped like a token", agent, p)
			}
			if strings.Contains(s, "/sandbox") {
				t.Errorf("%s: %s names /sandbox", agent, p)
			}
		}
	}
	if _, err := Managed("nope"); err == nil {
		t.Error("Managed accepted an unknown agent")
	}
	if files := managedFiles(t, "stub"); len(files) != 0 {
		t.Errorf("the stub agent has a kit: %v", files)
	}
}

func TestClaudeCodeManagedSettingsLockTheHooks(t *testing.T) {
	files := managedFiles(t, "claude-code")
	if got := slices.Sorted(maps.Keys(files)); !slices.Equal(got, []string{
		"etc/claude-code/.claude/skills/zentri-adr/SKILL.md", "etc/claude-code/.claude/skills/zentri-implement/SKILL.md",
		"etc/claude-code/.claude/skills/zentri-plan/SKILL.md", "etc/claude-code/.claude/skills/zentri-prd/SKILL.md",
		"etc/claude-code/.claude/skills/zentri-review/SKILL.md",
		"etc/claude-code/managed-mcp.json", "etc/claude-code/managed-settings.json",
	}) {
		t.Fatalf("files = %v", got)
	}
	var settings struct {
		AllowManagedHooksOnly bool `json:"allowManagedHooksOnly"`
		Hooks                 map[string][]struct {
			Matcher string `json:"matcher"`
			Hooks   []struct {
				Type      string `json:"type"`
				Command   string `json:"command"`
				OnFailure string `json:"onFailure"`
			} `json:"hooks"`
		} `json:"hooks"`
		Permissions struct {
			Allow []string `json:"allow"`
		} `json:"permissions"`
		Env map[string]string `json:"env"`
	}
	if err := json.Unmarshal(files["etc/claude-code/managed-settings.json"], &settings); err != nil {
		t.Fatal(err)
	}
	if !settings.AllowManagedHooksOnly {
		t.Error("allowManagedHooksOnly is not true")
	}
	want := map[string]string{
		"PreToolUse":       "'/usr/local/bin/zentri' hook claude-code pre-edit",
		"PostToolUse":      "'/usr/local/bin/zentri' hook claude-code post-shell",
		"SessionStart":     "'/usr/local/bin/zentri' hook claude-code session-start",
		"UserPromptSubmit": "'/usr/local/bin/zentri' hook claude-code prompt",
	}
	for event, command := range want {
		groups := settings.Hooks[event]
		if len(groups) != 1 || len(groups[0].Hooks) != 1 || groups[0].Hooks[0].Command != command {
			t.Errorf("%s hooks = %+v, want one running %q", event, groups, command)
		}
	}
	if pre := settings.Hooks["PreToolUse"]; len(pre) == 1 && (pre[0].Matcher != "Edit|Write|NotebookEdit" || pre[0].Hooks[0].OnFailure != "block") {
		t.Errorf("the edit hook = %+v, want Edit|Write|NotebookEdit and onFailure block", pre[0])
	}
	if !slices.Equal(settings.Permissions.Allow, []string{"mcp__zentri__*"}) {
		t.Errorf("permissions.allow = %v", settings.Permissions.Allow)
	}
	if settings.Env["CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC"] != "1" {
		t.Errorf("env = %v", settings.Env)
	}

	var mcp struct {
		MCPServers map[string]struct {
			Command string            `json:"command"`
			Args    []string          `json:"args"`
			Env     map[string]string `json:"env"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(files["etc/claude-code/managed-mcp.json"], &mcp); err != nil {
		t.Fatal(err)
	}
	z, ok := mcp.MCPServers["zentri"]
	if len(mcp.MCPServers) != 1 || !ok || z.Command != SandboxZentri || !slices.Equal(z.Args, []string{"mcp"}) {
		t.Fatalf("mcpServers = %+v", mcp.MCPServers)
	}
	if z.Env["ZENTRI_SESSION_TOKEN_FILE"] != "${ZENTRI_SESSION_TOKEN_FILE}" || z.Env["ZENTRI_SERVER"] != "${ZENTRI_SERVER}" {
		t.Errorf("zentri env = %v", z.Env)
	}
}

// hookLines are the lines of a Codex TOML file from its first hook table
// on, without comments and blank lines.
func hookLines(s string) []string {
	i := strings.Index(s, "[[hooks.")
	if i < 0 {
		return nil
	}
	var out []string
	for _, line := range strings.Split(s[i:], "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "#") {
			out = append(out, line)
		}
	}
	return out
}

func TestCodexRequirementsEnforceTheProfileHooks(t *testing.T) {
	files := managedFiles(t, "codex")
	req := string(files["etc/codex/requirements.toml"])
	for _, want := range []string{
		"allow_managed_hooks_only = true\n",
		"[features]\nhooks = true\n",
		"\n[hooks]\n",
		"\nmanaged_dir = \"/usr/local/bin\"\n",
		`command = "'/usr/local/bin/zentri' hook codex pre-edit"`,
	} {
		if !strings.Contains(req, want) {
			t.Errorf("requirements.toml lacks %q", want)
		}
	}
	profile, err := CodexProfile(SandboxZentri)
	if err != nil {
		t.Fatal(err)
	}
	got, want := hookLines(req), hookLines(string(profile))
	if len(want) == 0 || !slices.Equal(got, want) {
		t.Errorf("requirements.toml hooks drifted from zentri.config.toml:\n got %q\nwant %q", got, want)
	}
	cfg := string(files["etc/codex/config.toml"])
	for _, want := range []string{
		"[mcp_servers.zentri]\ncommand = \"/usr/local/bin/zentri\"\n",
		`env_vars = ["ZENTRI_SERVER", "ZENTRI_SESSION_ID", "ZENTRI_SESSION_TOKEN_FILE", "ZENTRI_WORKTREE"]`,
		"check_for_update_on_startup = false\n",
	} {
		if !strings.Contains(cfg, want) {
			t.Errorf("config.toml lacks %q", want)
		}
	}
	if strings.Contains(cfg, "[[hooks.") {
		t.Error("config.toml holds hooks; they belong in requirements.toml")
	}
}

func TestOpenCodeManagedConfigNamesThePluginAndTheEnvironment(t *testing.T) {
	files := managedFiles(t, "opencode")
	var cfg struct {
		MCP struct {
			Servers map[string]struct {
				Command     []string          `json:"command"`
				Environment map[string]string `json:"environment"`
			} `json:"servers"`
		} `json:"mcp"`
		Plugins []string `json:"plugins"`
		Skills  []string `json:"skills"`
	}
	if err := json.Unmarshal(files["etc/opencode/opencode.json"], &cfg); err != nil {
		t.Fatal(err)
	}
	z := cfg.MCP.Servers["zentri"]
	if !slices.Equal(z.Command, []string{SandboxZentri, "mcp"}) {
		t.Errorf("command = %v", z.Command)
	}
	for _, k := range []string{"ZENTRI_SERVER", "ZENTRI_SESSION_ID", "ZENTRI_SESSION_TOKEN_FILE", "ZENTRI_WORKTREE"} {
		if z.Environment[k] != "{env:"+k+"}" {
			t.Errorf("environment[%s] = %q", k, z.Environment[k])
		}
	}
	if !slices.Equal(cfg.Plugins, []string{"/etc/opencode/zentri/plugin"}) {
		t.Errorf("plugins = %v", cfg.Plugins)
	}
	if !slices.Equal(cfg.Skills, []string{"/etc/opencode/zentri/skills"}) {
		t.Errorf("skills = %v", cfg.Skills)
	}
	plugin := string(files["etc/opencode/zentri/plugin/index.ts"])
	if !strings.Contains(plugin, `const ZENTRI: string = "/usr/local/bin/zentri"`) {
		t.Error("the plugin does not run /usr/local/bin/zentri")
	}
}
