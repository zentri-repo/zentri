// SPDX-License-Identifier: Apache-2.0

// Package launcher starts coding-agent sessions for the CLI. It lives in pkg,
// not the server, because a launcher runs on the engineer's machine, where
// the session lives (ADR-0006). local-dev runs the agent in tmux on the host.
// openshell runs it in an OpenShell sandbox through the openshell CLI
// (ADR-0008 section 3).
package launcher

import "context"

// Spec is what to launch.
type Spec struct {
	SessionID    string            // UUID string from the coordinator
	Slug         string            // ticket ref ("ENG-123") or short task text; the launcher sanitizes it
	RepoDir      string            // any directory inside the user's git repo
	AgentCommand []string          // argv of the agent, e.g. ["claude"]; required
	Prompt       string            // optional last argument of the agent, after the arguments Prepare adds
	Env          map[string]string // NON-secret env for the agent (paths, IDs, server URL)
	Sidecar      []string          // optional argv run in a second tmux window named "zentri"; local-dev only
	// Prepare, when set, runs in the new worktree before the agent starts.
	// Its env joins Env, and its args go between AgentCommand and Prompt.
	// They are checked like the rest of the Spec, so they must not hold a
	// token or set a key that Env sets. When Prepare or that check fails,
	// Launch removes the worktree and the branch again. local-dev only.
	Prepare func(ctx context.Context, worktree string) (env map[string]string, args []string, err error)
	// TokenFile is the host path of the session token file. openshell
	// copies the file into the sandbox. local-dev ignores it.
	TokenFile string
	// EditsFailOpen is the project's edits_fail_open. openshell passes it
	// to the sandbox. local-dev ignores it: its hooks read the state file.
	EditsFailOpen bool
}

// Handle is what the CLI stores to find the session again.
type Handle struct {
	Launcher string `json:"launcher"` // "local-dev" or "openshell"
	Name     string `json:"name"`     // the tmux session, and for openshell the sandbox
	Worktree string `json:"worktree"` // on the host
	Branch   string `json:"branch"`
	// Base is the branch that Branch started from, when HEAD was on one.
	Base string `json:"base,omitempty"`
	// Workdir is the agent's clone inside the sandbox, for openshell.
	Workdir string `json:"workdir,omitempty"`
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
	// Uncommitted lists the work in the session's checkout that no commit
	// holds: modified, staged and untracked files, but no file that
	// .gitignore ignores. It changes nothing. A session whose checkout is
	// gone has none.
	Uncommitted(ctx context.Context, h Handle) ([]Change, error)
	// Stop ends the session and keeps its worktree and branch. Stopping a
	// session that is already gone is not an error.
	Stop(ctx context.Context, h Handle) error
}

// Uploader is a Launcher whose agent does not see the host's worktree.
// Upload copies the regular file at src into the session's .zentri/uploads
// under name and returns the path that the agent sees.
type Uploader interface {
	Upload(ctx context.Context, h Handle, src, name string) (string, error)
}
