// SPDX-License-Identifier: Apache-2.0

package adapters_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"zentri.dev/zentri/adapters"
)

var sessionVars = []string{"ZENTRI_SERVER", "ZENTRI_SESSION_ID", "ZENTRI_SESSION_TOKEN_FILE", "ZENTRI_WORKTREE"}

// fakeZentri is a stand-in zentri at a path that needs quoting in every
// format: a quote, double quotes, spaces, and a dollar sign. It appends its
// arguments to the file that ZENTRI_FAKE_LOG names.
func fakeZentri(t *testing.T) (exe, log string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), `it's a "bin" $HOME`)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	exe = filepath.Join(dir, "zentri")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$ZENTRI_FAKE_LOG\"\n"
	if err := os.WriteFile(exe, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return exe, filepath.Join(t.TempDir(), "calls.log")
}

// runCommand runs a hook command line the way the agents do, with sh, and
// returns what the stand-in zentri received.
func runCommand(t *testing.T, command, log string) string {
	t.Helper()
	if err := os.Remove(log); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", "-c", command)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "ZENTRI_FAKE_LOG=" + log}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("sh -c %q: %v\n%s", command, err, out)
	}
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatalf("the command did not run zentri: %v", err)
	}
	return strings.TrimSpace(string(b))
}

func noPlaceholder(t *testing.T, name string, b []byte) {
	t.Helper()
	if bytes.Contains(b, []byte("@ZENTRI")) {
		t.Errorf("%s still holds a placeholder:\n%s", name, b)
	}
}

func decode(t *testing.T, name string, b []byte, v any) {
	t.Helper()
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatalf("%s is not JSON: %v\n%s", name, err, b)
	}
}

func claudeKit(t *testing.T, exe string) map[string][]byte {
	t.Helper()
	skills, err := adapters.TemplateSkills()
	if err != nil {
		t.Fatal(err)
	}
	files, err := adapters.ClaudeCode(exe, skills)
	if err != nil {
		t.Fatal(err)
	}
	kit := map[string][]byte{}
	for _, f := range files {
		kit[f.Path] = f.Data
	}
	return kit
}

func TestClaudeCodeKitHoldsThePluginFiles(t *testing.T) {
	exe, _ := fakeZentri(t)
	kit := claudeKit(t, exe)
	var names []string
	for name, b := range kit {
		names = append(names, name)
		noPlaceholder(t, name, b)
		if strings.HasSuffix(name, ".json") {
			decode(t, name, b, new(any))
		}
	}
	slices.Sort(names)
	want := []string{
		".claude-plugin/plugin.json", ".mcp.json", "hooks/hooks.json", "settings.json",
		"skills/zentri-adr/SKILL.md", "skills/zentri-implement/SKILL.md", "skills/zentri-plan/SKILL.md",
		"skills/zentri-prd/SKILL.md", "skills/zentri-review/SKILL.md", "skills/zentri/SKILL.md",
	}
	if !slices.Equal(names, want) {
		t.Fatalf("kit files = %q, want %q", names, want)
	}

	var plugin struct{ Name string }
	decode(t, "plugin.json", kit[".claude-plugin/plugin.json"], &plugin)
	if plugin.Name != "zentri" {
		t.Errorf("plugin name = %q, want zentri, which the MCP tool names and the settings rule build on", plugin.Name)
	}

	var settings struct {
		Permissions struct{ Allow []string }
	}
	decode(t, "settings.json", kit["settings.json"], &settings)
	if !slices.Equal(settings.Permissions.Allow, []string{"mcp__plugin_zentri_zentri__*"}) {
		t.Errorf("settings allow %q", settings.Permissions.Allow)
	}

	skill := string(kit["skills/zentri/SKILL.md"])
	if !strings.HasPrefix(skill, "---\nname: zentri\ndescription: ") {
		t.Errorf("SKILL.md frontmatter:\n%.200s", skill)
	}
	for _, name := range []string{"`zentri-prd`", "`zentri-adr`", "`zentri-plan`", "`zentri-implement`", "`zentri-review`"} {
		if !strings.Contains(skill, name) {
			t.Errorf("the zentri skill does not point to the %s skill", name)
		}
	}
}

func TestClaudeCodeKitRunsTheShimWithTheSessionVariables(t *testing.T) {
	exe, _ := fakeZentri(t)
	var mcp struct {
		MCPServers map[string]struct {
			Type    string
			Command string
			Args    []string
			Env     map[string]string
		} `json:"mcpServers"`
	}
	decode(t, ".mcp.json", claudeKit(t, exe)[".mcp.json"], &mcp)
	s, ok := mcp.MCPServers["zentri"]
	if !ok || len(mcp.MCPServers) != 1 {
		t.Fatalf("servers = %+v, want only zentri", mcp.MCPServers)
	}
	if s.Type != "stdio" || s.Command != exe || !slices.Equal(s.Args, []string{"mcp"}) {
		t.Errorf("server = %+v, want stdio %q mcp", s, exe)
	}
	want := map[string]string{}
	for _, v := range sessionVars {
		want[v] = "${" + v + "}"
	}
	if len(s.Env) != len(want) {
		t.Errorf("env = %q, want %q", s.Env, want)
	}
	for k, v := range want {
		if s.Env[k] != v {
			t.Errorf("env[%s] = %q, want %q", k, s.Env[k], v)
		}
	}
}

func TestClaudeCodeHooksRunZentriAndBlockWhenTheEditHookFails(t *testing.T) {
	exe, log := fakeZentri(t)
	type handler struct {
		Type      string
		Command   string
		Timeout   int
		OnFailure string `json:"onFailure"`
	}
	var hooks struct {
		Hooks map[string][]struct {
			Matcher string
			Hooks   []handler
		}
	}
	decode(t, "hooks.json", claudeKit(t, exe)["hooks/hooks.json"], &hooks)
	want := map[string]struct{ matcher, event string }{
		"PreToolUse":       {"Edit|Write|NotebookEdit", "pre-edit"},
		"PostToolUse":      {"Bash", "post-shell"},
		"SessionStart":     {"", "session-start"},
		"UserPromptSubmit": {"", "prompt"},
		"Stop":             {"", "stop"},
	}
	if len(hooks.Hooks) != len(want) {
		t.Errorf("hook events = %d, want %d", len(hooks.Hooks), len(want))
	}
	for name, w := range want {
		groups := hooks.Hooks[name]
		if len(groups) != 1 || len(groups[0].Hooks) != 1 {
			t.Errorf("%s: %+v, want one group with one handler", name, groups)
			continue
		}
		g, h := groups[0], groups[0].Hooks[0]
		if g.Matcher != w.matcher || h.Type != "command" || h.Timeout != 30 {
			t.Errorf("%s: matcher %q type %q timeout %d", name, g.Matcher, h.Type, h.Timeout)
		}
		if got := runCommand(t, h.Command, log); got != "hook claude-code "+w.event {
			t.Errorf("%s ran zentri with %q", name, got)
		}
		if blocks := h.OnFailure == "block"; blocks != (name == "PreToolUse") {
			t.Errorf("%s: onFailure = %q", name, h.OnFailure)
		}
	}
}

// TestClaudeCodeKitPassesPluginValidate asks Claude Code itself. It runs in
// an empty home, so it never sees the owner's login or settings.
func TestClaudeCodeKitPassesPluginValidate(t *testing.T) {
	claude, err := exec.LookPath("claude")
	if err != nil {
		t.Skip("claude is not installed")
	}
	exe, _ := fakeZentri(t)
	dir := filepath.Join(t.TempDir(), "claude-code")
	for name, b := range claudeKit(t, exe) {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	home := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, claude, "plugin", "validate", "--strict", dir)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + home,
		"CLAUDE_CONFIG_DIR=" + filepath.Join(home, ".claude"),
		"TMPDIR=" + t.TempDir(),
		"DISABLE_AUTOUPDATER=1",
		"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1",
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("claude plugin validate --strict: %v\n%s", err, out)
	}
	t.Logf("%s", out)
}

func TestCodexProfileRunsZentriFromTopLevelKeys(t *testing.T) {
	exe, log := fakeZentri(t)
	b, err := adapters.CodexProfile(exe)
	if err != nil {
		t.Fatal(err)
	}
	noPlaceholder(t, "zentri.config.toml", b)

	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is not installed, so the TOML is not parsed")
	}
	cmd := exec.Command(python, "-I", "-c", "import sys, json, tomllib; json.dump(tomllib.load(sys.stdin.buffer), sys.stdout)")
	cmd.Stdin = bytes.NewReader(b)
	out, err := cmd.Output()
	if err != nil {
		t.Skipf("python3 cannot parse TOML (%v), so the TOML is not parsed", err)
	}
	type handler struct {
		Type    string
		Command string
		Timeout int
	}
	var cfg struct {
		ApprovalPolicy        string `json:"approval_policy"`
		SandboxMode           string `json:"sandbox_mode"`
		SandboxWorkspaceWrite struct {
			NetworkAccess bool `json:"network_access"`
		} `json:"sandbox_workspace_write"`
		MCPServers map[string]struct {
			Command                  string
			Args                     []string
			EnvVars                  []string `json:"env_vars"`
			DefaultToolsApprovalMode string   `json:"default_tools_approval_mode"`
		} `json:"mcp_servers"`
		Hooks map[string][]struct {
			Matcher string
			Hooks   []handler
		}
		Profiles any
	}
	decode(t, "the parsed profile", out, &cfg)
	if cfg.Profiles != nil {
		t.Error("the profile file is the profile; it must not nest [profiles]")
	}
	if cfg.ApprovalPolicy != "on-request" || cfg.SandboxMode != "workspace-write" || !cfg.SandboxWorkspaceWrite.NetworkAccess {
		t.Errorf("policy = %q, sandbox = %q, network = %v", cfg.ApprovalPolicy, cfg.SandboxMode, cfg.SandboxWorkspaceWrite.NetworkAccess)
	}
	s := cfg.MCPServers["zentri"]
	if s.Command != exe || !slices.Equal(s.Args, []string{"mcp"}) || s.DefaultToolsApprovalMode != "approve" {
		t.Errorf("server = %+v", s)
	}
	if !slices.Equal(s.EnvVars, sessionVars) {
		t.Errorf("env_vars = %q, want %q", s.EnvVars, sessionVars)
	}
	want := map[string]struct{ matcher, event string }{
		"PreToolUse":       {"^(apply_patch|Bash)$", "pre-edit"},
		"PostToolUse":      {"^Bash$", "post-shell"},
		"SessionStart":     {"", "session-start"},
		"UserPromptSubmit": {"", "prompt"},
	}
	if len(cfg.Hooks) != len(want) {
		t.Errorf("hook events = %d, want %d", len(cfg.Hooks), len(want))
	}
	for name, w := range want {
		groups := cfg.Hooks[name]
		if len(groups) != 1 || len(groups[0].Hooks) != 1 {
			t.Errorf("%s: %+v, want one group with one handler", name, groups)
			continue
		}
		g, h := groups[0], groups[0].Hooks[0]
		if g.Matcher != w.matcher || h.Type != "command" || h.Timeout != 30 {
			t.Errorf("%s: matcher %q type %q timeout %d", name, g.Matcher, h.Type, h.Timeout)
		}
		if got := runCommand(t, h.Command, log); got != "hook codex "+w.event {
			t.Errorf("%s ran zentri with %q", name, got)
		}
	}
}

func TestOpenCodeConfigNamesTheShimThePluginTheSkillsAndTheToolRule(t *testing.T) {
	exe, _ := fakeZentri(t)
	env := adapters.OpenCodeEnv{
		Server:    "https://zentri.example",
		SessionID: "0b0e6a52-1f7e-4c55-9d43-3f3b2a1c0d9e",
		TokenFile: "/home/me/.local/state/zentri/tokens/s.token",
		Worktree:  "/home/me/wt/task",
	}
	const plugin, skills = "/home/me/wt/task/.zentri/opencode/plugin", "/home/me/wt/task/.zentri/opencode/skills"
	raw, err := adapters.OpenCodeConfig(exe, plugin, skills, env)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		MCP struct {
			Servers map[string]struct {
				Type        string
				Command     []string
				Environment map[string]string
				Codemode    *bool
			}
		}
		Plugins     []string
		Skills      []string
		Permissions []map[string]string
	}
	decode(t, "OPENCODE_CONFIG_CONTENT", []byte(raw), &cfg)
	s := cfg.MCP.Servers["zentri"]
	if s.Type != "local" || !slices.Equal(s.Command, []string{exe, "mcp"}) || s.Codemode == nil || *s.Codemode {
		t.Errorf("server = %+v", s)
	}
	wantEnv := map[string]string{
		"ZENTRI_SERVER":             env.Server,
		"ZENTRI_SESSION_ID":         env.SessionID,
		"ZENTRI_SESSION_TOKEN_FILE": env.TokenFile,
		"ZENTRI_WORKTREE":           env.Worktree,
	}
	if len(s.Environment) != len(wantEnv) {
		t.Errorf("environment = %q", s.Environment)
	}
	for k, v := range wantEnv {
		if s.Environment[k] != v {
			t.Errorf("environment[%s] = %q, want %q", k, s.Environment[k], v)
		}
	}
	if !slices.Equal(cfg.Plugins, []string{plugin}) {
		t.Errorf("plugins = %q", cfg.Plugins)
	}
	if !slices.Equal(cfg.Skills, []string{skills}) {
		t.Errorf("skills = %q, want %q", cfg.Skills, skills)
	}
	if len(cfg.Permissions) != 1 || cfg.Permissions[0]["action"] != "zentri_*" ||
		cfg.Permissions[0]["resource"] != "*" || cfg.Permissions[0]["effect"] != "allow" {
		t.Errorf("permissions = %q", cfg.Permissions)
	}

	if _, err := adapters.OpenCodeConfig(exe, "relative/plugin", skills, env); err == nil {
		t.Error("a relative plugin directory was accepted")
	}
	if _, err := adapters.OpenCodeConfig(exe, plugin, "relative/skills", env); err == nil {
		t.Error("a relative skills directory was accepted")
	}
}

func TestOpenCodePluginNamesZentri(t *testing.T) {
	exe, _ := fakeZentri(t)
	files, err := adapters.OpenCodePlugin(exe)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].Path != "index.ts" {
		t.Fatalf("plugin files = %+v, want index.ts", files)
	}
	noPlaceholder(t, "index.ts", files[0].Data)
	quoted, _ := json.Marshal(exe)
	if !bytes.Contains(files[0].Data, []byte("const ZENTRI: string = "+string(quoted)+"\n")) {
		t.Errorf("index.ts does not name %s", quoted)
	}
}

func TestKitsRefuseAZentriPathTheyCannotCarry(t *testing.T) {
	for _, exe := range []string{"zentri", "bin/zentri", "/opt/../zentri", "/opt/zentri/", "/opt/\xffzentri", "/opt/zen\ntri", "/opt/zen\x00tri"} {
		if _, err := adapters.ClaudeCode(exe, nil); err == nil {
			t.Errorf("ClaudeCode(%q) succeeded", exe)
		}
		if _, err := adapters.CodexProfile(exe); err == nil {
			t.Errorf("CodexProfile(%q) succeeded", exe)
		}
		if _, err := adapters.OpenCodePlugin(exe); err == nil {
			t.Errorf("OpenCodePlugin(%q) succeeded", exe)
		}
		if _, err := adapters.OpenCodeConfig(exe, "/wt/.zentri/opencode/plugin", "/wt/.zentri/opencode/skills", adapters.OpenCodeEnv{}); err == nil {
			t.Errorf("OpenCodeConfig(%q) succeeded", exe)
		}
	}
}

func TestCheckClaudeCodeVersion(t *testing.T) {
	for out, ok := range map[string]bool{
		"2.1.332 (Claude Code)\n": true,
		"2.1.295 (Claude Code)":   true,
		"2.2.0 (Claude Code)":     true,
		"3.0.0":                   true,
		"2.1.300-beta.1":          true,
		"2.1.294 (Claude Code)":   false,
		"2.0.999 (Claude Code)":   false,
		"1.9.400":                 false,
		"":                        false,
		"Claude Code":             false,
		"2.1 (Claude Code)":       false,
	} {
		err := adapters.CheckClaudeCodeVersion(out)
		if (err == nil) != ok {
			t.Errorf("CheckClaudeCodeVersion(%q) = %v, want ok %v", out, err, ok)
		}
	}
	err := adapters.CheckClaudeCodeVersion("2.1.200 (Claude Code)")
	if err == nil || !strings.Contains(err.Error(), "2.1.200") || !strings.Contains(err.Error(), adapters.ClaudeCodeMinVersion) {
		t.Errorf("the refusal must name both versions: %v", err)
	}
}
