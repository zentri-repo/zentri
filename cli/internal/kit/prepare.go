// SPDX-License-Identifier: Apache-2.0

package kit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"

	"zentri.dev/zentri/adapters"
	"zentri.dev/zentri/cli/internal/local"
)

// The agents that have a Zentri kit, named by their program.
const (
	Claude   = "claude"
	Codex    = "codex"
	OpenCode = "opencode"
)

// Dir is a worktree's Zentri directory. Its .gitignore hides it from git.
const Dir = ".zentri"

// CodexProfile is the file name of the Codex profile in $CODEX_HOME, which
// `codex --profile zentri` selects.
const CodexProfile = "zentri.config.toml"

// AgentKind names the agent that argv runs: the base name of its program.
// Only Claude, Codex and OpenCode get a kit.
func AgentKind(argv []string) string {
	if len(argv) == 0 {
		return ""
	}
	return filepath.Base(argv[0])
}

// PromptArgs are the arguments that go before the prompt in the agent's
// argv. OpenCode runs as `opencode --standalone --prompt <prompt>`; see
// ADR-0007. The others take the prompt as their last argument.
func PromptArgs(agent string) []string {
	if agent == OpenCode {
		return []string{"--standalone", "--prompt"}
	}
	return nil
}

// Session is what Prepare needs to know about the session it prepares.
type Session struct {
	SessionID, ProjectID, Server string
	// TokenFile names the 0600 file that holds the session token. Prepare
	// never reads it, and no kit file holds the token.
	TokenFile string
	Agent     string // AgentKind of the agent's argv
	// Exe is the absolute path of the zentri binary that hooks and the MCP
	// shim run.
	Exe string
	// CodexHome is where the Codex profile goes. Codex sessions need it.
	CodexHome string
	// Getenv reads zt's environment, whose GIT_CONFIG_* entries git keeps.
	Getenv func(string) string
}

// Prepare writes a session's worktree kit and returns the environment and
// the arguments that make the agent load it. Every agent gets .zentri with
// its .gitignore, session.json, and the git hooks. Claude Code gets its
// plugin, which carries the template skills, in .zentri/claude-code.
// OpenCode gets its plugin in .zentri/opencode/plugin and the template
// skills in .zentri/opencode/skills. Codex gets its profile in CodexHome,
// rewritten only when it changes, since every Codex session shares it; it
// has no skills directory scoped to the profile, so its kit has no skills.
// Running Prepare again rewrites nothing that is already right.
func Prepare(ctx context.Context, worktree string, s Session) (map[string]string, []string, error) {
	dir := filepath.Join(worktree, Dir)
	if err := writeFile(filepath.Join(dir, ".gitignore"), []byte("*\n"), 0o600); err != nil {
		return nil, nil, err
	}
	git, err := InstallGitHooks(ctx, worktree, s.Exe, s.Getenv)
	if err != nil {
		return nil, nil, err
	}
	base, err := gitOutput(ctx, worktree, "rev-parse", "HEAD")
	if err != nil {
		return nil, nil, err
	}
	info := local.SessionInfo{
		SessionID:  s.SessionID,
		ProjectID:  s.ProjectID,
		Server:     s.Server,
		Agent:      s.Agent,
		BaseCommit: base,
		HooksPath:  git.HooksPath,
	}
	if err := local.WriteSessionInfo(worktree, info); err != nil {
		return nil, nil, fmt.Errorf("kit: %w", err)
	}
	env := git.Env
	var args []string
	switch s.Agent {
	case Claude:
		root := filepath.Join(dir, "claude-code")
		if err := writeKit(root, adapters.ClaudeCode, s.Exe); err != nil {
			return nil, nil, err
		}
		args = []string{"--plugin-dir", root, "--settings", filepath.Join(root, "settings.json")}
	case Codex:
		if args, err = prepareCodex(ctx, worktree, s); err != nil {
			return nil, nil, err
		}
		// The agent's tmux session may not inherit zt's CODEX_HOME.
		env["CODEX_HOME"] = s.CodexHome
	case OpenCode:
		root := filepath.Join(dir, "opencode", "plugin")
		if err := writeKit(root, adapters.OpenCodePlugin, s.Exe); err != nil {
			return nil, nil, err
		}
		skills := filepath.Join(dir, "opencode", "skills")
		if err := writeKit(skills, templateSkills, s.Exe); err != nil {
			return nil, nil, err
		}
		cfg, err := adapters.OpenCodeConfig(s.Exe, root, skills, adapters.OpenCodeEnv{
			Server: s.Server, SessionID: s.SessionID, TokenFile: s.TokenFile, Worktree: worktree,
		})
		if err != nil {
			return nil, nil, fmt.Errorf("kit: %w", err)
		}
		env["OPENCODE_CONFIG_CONTENT"] = cfg
		args = PromptArgs(OpenCode)
	}
	return env, args, nil
}

// templateSkills renders the TemplateSkills for writeKit. They name no
// zentri path, so it ignores exe.
func templateSkills(string) ([]adapters.File, error) { return adapters.TemplateSkills() }

// writeKit writes the files that render returns for exe under root, 0600.
func writeKit(root string, render func(exe string) ([]adapters.File, error), exe string) error {
	files, err := render(exe)
	if err != nil {
		return fmt.Errorf("kit: %w", err)
	}
	for _, f := range files {
		if err := writeFile(filepath.Join(root, filepath.FromSlash(f.Path)), f.Data, 0o600); err != nil {
			return err
		}
	}
	return nil
}

// prepareCodex writes the shared Codex profile and returns the arguments
// that select it. The writable roots let Codex commit, because a linked
// worktree's git dir and the repository's common dir lie outside it.
func prepareCodex(ctx context.Context, worktree string, s Session) ([]string, error) {
	if !filepath.IsAbs(s.CodexHome) {
		return nil, errors.New("kit: Codex needs an absolute CODEX_HOME")
	}
	profile, err := adapters.CodexProfile(s.Exe)
	if err != nil {
		return nil, fmt.Errorf("kit: %w", err)
	}
	if err := writeFile(filepath.Join(s.CodexHome, CodexProfile), profile, 0o600); err != nil {
		return nil, err
	}
	gitDir, err := gitOutput(ctx, worktree, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return nil, err
	}
	common, err := gitOutput(ctx, worktree, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return nil, err
	}
	// A JSON array of strings is also a TOML array, which -c parses.
	roots, err := json.Marshal([]string{gitDir, common})
	if err != nil {
		return nil, fmt.Errorf("kit: %w", err)
	}
	return []string{"--profile", "zentri", "-c", "sandbox_workspace_write.writable_roots=" + string(roots)}, nil
}
