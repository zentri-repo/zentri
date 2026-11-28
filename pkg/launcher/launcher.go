// SPDX-License-Identifier: Apache-2.0

// Package launcher starts coding-agent sessions for the CLI. It lives in pkg,
// not the server, because the local-dev launcher must run on the engineer's
// machine, where the tmux session lives (ADR-0006). The sandboxed openshell
// launcher arrives in M4 behind the same interface (ADR-0004).
package launcher

import "context"

// Spec is what to launch.
type Spec struct {
	SessionID    string            // UUID string from the coordinator
	Slug         string            // ticket ref ("ENG-123") or short task text; the launcher sanitizes it
	RepoDir      string            // any directory inside the user's git repo
	AgentCommand []string          // argv of the agent, e.g. ["claude"]; required
	Prompt       string            // optional last argument of the agent, after the arguments Prepare adds
	Env          map[string]string // NON-secret env for the agent window (paths, IDs, server URL)
	Sidecar      []string          // optional argv run in a second tmux window named "zentri"
	// Prepare, when set, runs in the new worktree before the agent starts.
	// Its env joins Env, and its args go between AgentCommand and Prompt.
	// They are checked like the rest of the Spec, so they must not hold a
	// token or set a key that Env sets. When Prepare or that check fails,
	// Launch removes the worktree and the branch again.
	Prepare func(ctx context.Context, worktree string) (env map[string]string, args []string, err error)
}

// Handle is what the CLI stores to find the session again.
type Handle struct {
	Launcher string `json:"launcher"` // "local-dev"
	Name     string `json:"name"`     // tmux session name
	Worktree string `json:"worktree"`
	Branch   string `json:"branch"`
}

// Launcher starts and manages agent sessions.
type Launcher interface {
	Name() string
	// Warning is non-empty when the launcher does not sandbox the agent.
	Warning() string
	Launch(ctx context.Context, s Spec) (Handle, error)
	// Attach connects the caller's terminal to the session.
	Attach(ctx context.Context, h Handle) error
	Alive(ctx context.Context, h Handle) (bool, error)
	// Stop ends the session and keeps its worktree and branch. Stopping a
	// session that is already gone is not an error.
	Stop(ctx context.Context, h Handle) error
}
