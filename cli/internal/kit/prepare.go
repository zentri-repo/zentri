// SPDX-License-Identifier: Apache-2.0

package kit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"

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

// HeadlessArgs are the arguments that make the agent run its prompt to the
// end without a person, for a factory runner (ADR-0019). They go first,
// before ModelArgs; the prompt goes last. The agent asks for no approval:
// the OpenShell sandbox and its policy are the boundary.
//
//   - Claude Code: -p prints the answer and exits; bypassPermissions is
//     --dangerously-skip-permissions (code.claude.com/docs/en/headless).
//   - Codex: exec runs non-interactively, and
//     --dangerously-bypass-approvals-and-sandbox drops its own approvals
//     and sandbox (rust-v0.172.0, codex-rs/exec/src/cli.rs).
//   - OpenCode: run takes the message as its last arguments, and --auto
//     approves what no rule denies (v2.4.2, cli/help/run.txt).
//
// Any other agent, such as the stub, gets none.
func HeadlessArgs(agent string) []string {
	switch agent {
	case Claude:
		return []string{"-p", "--permission-mode", "bypassPermissions"}
	case Codex:
		return []string{"exec", "--dangerously-bypass-approvals-and-sandbox"}
	case OpenCode:
		return []string{"run", "--standalone", "--auto"}
	}
	return nil
}

// modelName is the model names the model router accepts (ADR-0011). It
// admits no leading dash, so a name never reads as a flag.
var modelName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@-]{0,127}$`)

// ValidModel reports whether name may go on an agent's command line.
func ValidModel(name string) bool { return modelName.MatchString(name) }

// ModelArgs are the arguments that set the agent's model, which go before
// PromptArgs. Claude Code and Codex take --model (Codex at rust-v0.172.0,
// codex-rs/utils/cli/src/shared_options.rs). OpenCode v2.4.2's root
// command takes no model flag, so its model goes in its config through
// OpenCodeModel, and ModelArgs is nil for it.
func ModelArgs(agent, model string) []string {
	if model == "" || (agent != Claude && agent != Codex) {
		return nil
	}
	return []string{"--model", model}
}

// OpenCodeModel returns the OPENCODE_CONFIG_CONTENT document config, which
// may be empty, with model as its default model. OpenCode reads "model" as
// provider/model (packages/schema/src/config.ts at v2.4.2), and that
// document outranks user and project config.
func OpenCodeModel(config, model string) (string, error) {
	doc := map[string]json.RawMessage{}
	if config != "" {
		if err := json.Unmarshal([]byte(config), &doc); err != nil {
			return "", fmt.Errorf("kit: OpenCode config: %w", err)
		}
	}
	m, err := json.Marshal(model)
	if err != nil {
		return "", fmt.Errorf("kit: %w", err)
	}
	doc["model"] = m
	b, err := json.Marshal(doc)
	if err != nil {
		return "", fmt.Errorf("kit: %w", err)
	}
	return string(b), nil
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
	// Model is the model the router picked, or empty for the agent's own
	// default. The caller has checked it with ValidModel.
	Model string
	// Getenv reads zt's environment, whose GIT_CONFIG_* entries git keeps.
	Getenv func(string) string
	// SkillsVersion is the skill version the coordinator recorded for the
	// session, or empty. Prepare refuses a kit whose skills differ from it.
	SkillsVersion string
}

// Prepare writes a session's worktree kit and returns the environment and
// the arguments that make the agent load it. Every agent gets .zentri with
// its .gitignore, session.json, and the git hooks. Claude Code gets its
// plugin, which carries the session's Skills, in .zentri/claude-code.
// OpenCode gets its plugin in .zentri/opencode/plugin and the Skills in
// .zentri/opencode/skills. Codex gets its profile in CodexHome,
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
		skills, err := sessionSkills(ctx, worktree, s.SkillsVersion)
		if err != nil {
			return nil, nil, err
		}
		root := filepath.Join(dir, "claude-code")
		render := func(exe string) ([]adapters.File, error) { return adapters.ClaudeCode(exe, skills) }
		if err := writeKit(root, render, s.Exe); err != nil {
			return nil, nil, err
		}
		args = append([]string{"--plugin-dir", root, "--settings", filepath.Join(root, "settings.json")}, ModelArgs(Claude, s.Model)...)
	case Codex:
		if args, err = prepareCodex(ctx, worktree, s); err != nil {
			return nil, nil, err
		}
		args = append(args, ModelArgs(Codex, s.Model)...)
		// The agent's tmux session may not inherit zt's CODEX_HOME.
		env["CODEX_HOME"] = s.CodexHome
	case OpenCode:
		set, err := sessionSkills(ctx, worktree, s.SkillsVersion)
		if err != nil {
			return nil, nil, err
		}
		root := filepath.Join(dir, "opencode", "plugin")
		if err := writeKit(root, adapters.OpenCodePlugin, s.Exe); err != nil {
			return nil, nil, err
		}
		skills := filepath.Join(dir, "opencode", "skills")
		if err := writeKit(skills, func(string) ([]adapters.File, error) { return set, nil }, s.Exe); err != nil {
			return nil, nil, err
		}
		cfg, err := adapters.OpenCodeConfig(s.Exe, root, skills, adapters.OpenCodeEnv{
			Server: s.Server, SessionID: s.SessionID, TokenFile: s.TokenFile, Worktree: worktree,
		})
		if err != nil {
			return nil, nil, fmt.Errorf("kit: %w", err)
		}
		if s.Model != "" {
			if cfg, err = OpenCodeModel(cfg, s.Model); err != nil {
				return nil, nil, err
			}
		}
		env["OPENCODE_CONFIG_CONTENT"] = cfg
		args = PromptArgs(OpenCode)
	}
	return env, args, nil
}

// sessionSkills returns the Skills of worktree, and refuses them when they
// are not the version the coordinator recorded for the session.
func sessionSkills(ctx context.Context, worktree, version string) ([]adapters.File, error) {
	skills, err := Skills(ctx, worktree)
	if err != nil {
		return nil, err
	}
	if got := adapters.SkillsVersion(skills); version != "" && got != version {
		return nil, fmt.Errorf("kit: the worktree's skills are version %s, but the session recorded %s", got, version)
	}
	return skills, nil
}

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
