// SPDX-License-Identifier: Apache-2.0

package adapters

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path"

	"zentri.dev/zentri/pkg/launcher"
)

// SandboxZentri is where the sandbox images install zentri.
const SandboxZentri = launcher.SandboxZentri

// ManagedAgents are the agents that Managed renders a kit for. The stub
// agent is the scripted agent that the e2e test runs; it has no kit.
var ManagedAgents = []string{"claude-code", "codex", "opencode", "stub"}

// Managed is an agent's kit as the managed config of a sandbox image
// (ADR-0008 section 3.4). Each File.Path is relative to the root of the
// image, under etc/. The image writes them as root and the OpenShell
// policy makes /etc read-only, so the agent cannot change them. Nothing
// goes into /sandbox. Session values reach the MCP server through the
// environment, never through these files.
//
// Sources, checked 2026-11-29:
//   - Claude Code: https://code.claude.com/docs/en/managed-settings,
//     https://code.claude.com/docs/en/managed-mcp, and
//     https://code.claude.com/docs/en/hooks.
//   - Codex: https://learn.chatgpt.com/docs/hooks and
//     https://learn.chatgpt.com/docs/config-file/config-reference.
//   - OpenCode v2.4.2: packages/core/src/config/discovery.ts and config.ts,
//     where /etc/opencode is the system directory and loads last.
func Managed(agent string) ([]File, error) {
	switch agent {
	case "claude-code":
		return claudeCodeManaged()
	case "codex":
		return codexManaged()
	case "opencode":
		return openCodeManaged()
	case "stub":
		return nil, nil
	}
	return nil, fmt.Errorf("adapters: no sandbox kit for agent %q; agents are %v", agent, ManagedAgents)
}

// claudeCodeManaged is /etc/claude-code/managed-settings.json, with the
// plugin's hooks and allowManagedHooksOnly, and managed-mcp.json, which
// leaves the zentri server as the only MCP server.
func claudeCodeManaged() ([]File, error) {
	hooks, err := kitFile("claude-code/plugin/hooks/hooks.json")
	if err != nil {
		return nil, err
	}
	var h struct {
		Hooks json.RawMessage `json:"hooks"`
	}
	if err := json.Unmarshal(hooks, &h); err != nil || len(h.Hooks) == 0 {
		return nil, fmt.Errorf("adapters: read the Claude Code hooks: %v", err)
	}
	type permissions struct {
		Allow []string `json:"allow"`
	}
	settings, err := marshalIndent(struct {
		AllowManagedHooksOnly bool              `json:"allowManagedHooksOnly"`
		Hooks                 json.RawMessage   `json:"hooks"`
		Permissions           permissions       `json:"permissions"`
		Env                   map[string]string `json:"env"`
	}{
		// Hooks from user, project, and plugin settings do not run, and
		// none of them can turn these off.
		AllowManagedHooksOnly: true,
		Hooks:                 h.Hooks,
		// A server from managed-mcp.json names its tools mcp__<server>__<tool>.
		Permissions: permissions{Allow: []string{"mcp__zentri__*"}},
		// The policy denies the hosts these would reach.
		Env: map[string]string{
			"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1",
			"DISABLE_AUTOUPDATER":                      "1",
		},
	})
	if err != nil {
		return nil, err
	}
	// The plugin's .mcp.json is already in the managed-mcp.json format, and
	// Claude Code expands its ${VAR} references from the environment.
	mcp, err := kitFile("claude-code/plugin/.mcp.json")
	if err != nil {
		return nil, err
	}
	return []File{
		{Path: "etc/claude-code/managed-settings.json", Data: settings},
		{Path: "etc/claude-code/managed-mcp.json", Data: mcp},
	}, nil
}

// codexManaged is /etc/codex/requirements.toml, which Codex enforces and
// which holds the hooks, and /etc/codex/config.toml, the system defaults
// with the MCP server.
func codexManaged() ([]File, error) {
	req, err := kitFile("codex/managed/requirements.toml")
	if err != nil {
		return nil, err
	}
	cfg, err := kitFile("codex/managed/config.toml")
	if err != nil {
		return nil, err
	}
	return []File{
		{Path: "etc/codex/requirements.toml", Data: req},
		{Path: "etc/codex/config.toml", Data: cfg},
	}, nil
}

// openCodePluginDir is where the sandbox kit puts the OpenCode plugin. It
// is outside /etc/opencode/plugins, so OpenCode loads it once, through the
// plugins key.
const openCodePluginDir = "/etc/opencode/zentri/plugin"

// openCodeManaged is /etc/opencode/opencode.json, which OpenCode loads
// last so that it overrides user and project config, and the plugin it
// names. {env:VAR} is OpenCode's own substitution.
func openCodeManaged() ([]File, error) {
	environment := map[string]string{}
	for _, k := range []string{"ZENTRI_SERVER", "ZENTRI_SESSION_ID", "ZENTRI_SESSION_TOKEN_FILE", "ZENTRI_WORKTREE"} {
		environment[k] = "{env:" + k + "}"
	}
	cfg, err := openCodeConfig(SandboxZentri, openCodePluginDir, environment)
	if err != nil {
		return nil, err
	}
	var indented bytes.Buffer
	if err := json.Indent(&indented, cfg, "", "  "); err != nil {
		return nil, err
	}
	indented.WriteByte('\n')
	plugin, err := OpenCodePlugin(SandboxZentri)
	if err != nil {
		return nil, err
	}
	files := []File{{Path: "etc/opencode/opencode.json", Data: indented.Bytes()}}
	for _, f := range plugin {
		files = append(files, File{Path: path.Join(openCodePluginDir[1:], f.Path), Data: f.Data})
	}
	return files, nil
}

// kitFile reads one embedded kit file and fills in SandboxZentri.
func kitFile(name string) ([]byte, error) {
	b, err := kits.ReadFile(name)
	if err != nil {
		return nil, err
	}
	return fill(b, SandboxZentri)
}

// marshalIndent is indented JSON that leaves <, > and & alone, with a
// final newline.
func marshalIndent(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
