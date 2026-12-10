// SPDX-License-Identifier: Apache-2.0

package runner

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"

	"zentri.dev/zentri/pkg/launcher"
)

// OpenShellSandbox runs sessions with the openshell launcher.
type OpenShellSandbox struct {
	O *launcher.OpenShell
}

var _ Sandbox = OpenShellSandbox{}

// Launch attaches the run's provider and nothing else, and lets the agent
// fetch from origin but never push: Push does that.
func (s OpenShellSandbox) Launch(ctx context.Context, spec launcher.Spec, provider string) (launcher.Handle, error) {
	o := *s.O
	o.Providers = []string{provider}
	o.FetchOnly = true
	return o.Launch(ctx, spec)
}

// Alive reports whether the agent still runs.
func (s OpenShellSandbox) Alive(ctx context.Context, h launcher.Handle) (bool, error) {
	return s.O.Alive(ctx, h)
}

// Stop brings the branch home and deletes the sandbox.
func (s OpenShellSandbox) Stop(ctx context.Context, h launcher.Handle) error { return s.O.Stop(ctx, h) }

// Push pushes the session's branch from a push sandbox.
func (s OpenShellSandbox) Push(ctx context.Context, h launcher.Handle, p launcher.PushSpec) error {
	return s.O.Push(ctx, h, p)
}

// Discard removes the session's worktree and branch.
func (s OpenShellSandbox) Discard(ctx context.Context, h launcher.Handle) error {
	return s.O.Discard(ctx, h)
}

// AgentLog returns the agent's terminal, which the sandbox kept when the
// agent exited.
func (s OpenShellSandbox) AgentLog(ctx context.Context, h launcher.Handle) ([]byte, error) {
	return s.O.AgentLog(ctx, h)
}

// gitOut runs git -C dir and returns its trimmed output.
func gitOut(ctx context.Context, git, dir string, args ...string) (string, error) {
	var out, errOut bytes.Buffer
	cmd := exec.CommandContext(ctx, git, append([]string{"-C", dir}, args...)...) //nolint:gosec // G204: git, and no shell.
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(errOut.String()))
	}
	return strings.TrimSpace(out.String()), nil
}
