// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"

	"github.com/spf13/cobra"

	"zentri.dev/zentri/cli/internal/client"
	"zentri.dev/zentri/cli/internal/hook"
)

func newHookCmd(d Deps) *cobra.Command {
	return &cobra.Command{
		Use:   "hook AGENT EVENT",
		Short: "Handle an agent or git hook (agent kits run this)",
		Long: "hook is what the Zentri agent kits and git hooks call. AGENT is claude-code,\n" +
			"codex or opencode, with EVENT pre-edit, post-shell, session-start or prompt\n" +
			"(and stop for claude-code); or AGENT git with EVENT pre-commit. The payload comes on stdin and the\n" +
			"decision goes to stdout in the agent's format. Outside a Zentri session\n" +
			"(ZENTRI_SESSION_ID unset) it does nothing.",
		Hidden: true,
		Args:   cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.hook(cmd.Context(), hook.Agent(args[0]), hook.Event(args[1]))
		},
	}
}

func (d Deps) hook(ctx context.Context, a hook.Agent, e hook.Event) error {
	if !hook.Valid(a, e) {
		return fmt.Errorf("no hook for %q %q; agents are claude-code, codex and opencode (pre-edit, post-shell, session-start, prompt; claude-code also stop) and git (pre-commit)", a, e)
	}
	if d.Getenv("ZENTRI_SESSION_ID") == "" {
		return nil
	}
	env := hook.Env{
		TokenFile: d.Getenv("ZENTRI_SESSION_TOKEN_FILE"),
		Getwd:     d.Getwd,
		Git:       runGit,
		Stdin:     d.Stdin,
		Stdout:    d.Stdout,
		Stderr:    d.Stderr,
		Timings:   d.HookTimings,
	}
	if env.Timings == (hook.Timings{}) {
		env.Timings = hook.DefaultTimings
	}
	// A marker that cannot be trusted still means sandbox mode, and its
	// edits never fail open.
	sandboxed, err := d.Sandbox.Detect()
	env.Sandboxed = sandboxed || err != nil
	env.SandboxFailOpen = err == nil && d.Getenv("ZENTRI_EDITS_FAIL_OPEN") == "true"
	s, err := d.sessionFromEnv()
	env.SessionID, env.Worktree = s.ID, s.Worktree
	if err == nil {
		var c *client.Client
		if c, err = s.api(); err == nil {
			env.Coordinator = c
		}
	}
	env.CoordinatorErr = err
	return hook.Run(ctx, a, e, env)
}

// runGit runs git in dir with the hook's environment, which inside a git
// hook carries GIT_INDEX_FILE and must reach git unchanged.
func runGit(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", args...) //nolint:gosec // G204: fixed git subcommands from this package.
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return out, fmt.Errorf("%w: %s", err, msg)
		}
		return out, err
	}
	return out, nil
}
