// SPDX-License-Identifier: Apache-2.0

package runner

import (
	"context"
	"fmt"
	"os/exec"
	"strings"

	"zentri.dev/zentri/cli/internal/kit"
	"zentri.dev/zentri/pkg/launcher"
)

// checkRetro refuses a retro run's branch unless every commit since start
// changes only paths under zentri/skills/, no commit is a merge, and the
// skill set at the branch's tip passes the kit's check (ADR-0023, E2). The
// agent's instruction says the same; this holds whatever the agent did.
func (r *Runner) checkRetro(ctx context.Context, h launcher.Handle, start string) error {
	tip := "refs/heads/" + h.Branch
	// The branch must grow from start. An orphan history would list its
	// root commit, whose files diff-tree prints only with --root.
	if err := exec.CommandContext(ctx, r.Git, "-C", h.Worktree, "merge-base", "--is-ancestor", start, tip).Run(); err != nil { //nolint:gosec // G204: git, and no shell.
		return fmt.Errorf("a retro's branch must descend from %s", short(start))
	}
	merges, err := r.git(ctx, h.Worktree, "rev-list", "--merges", start+".."+tip)
	if err != nil {
		return err
	}
	if merges != "" {
		return fmt.Errorf("a retro may not commit a merge")
	}
	// Every commit's paths, not the net diff: a path changed and changed
	// back would still be pushed in the history.
	commits, err := r.git(ctx, h.Worktree, "rev-list", start+".."+tip)
	if err != nil {
		return err
	}
	prefix := kit.SkillsDir + "/"
	for _, c := range strings.Fields(commits) {
		// Raw output: a trimmed name could turn " zentri/skills/x" into a
		// path under the prefix.
		cmd := exec.CommandContext(ctx, r.Git, "-C", h.Worktree, "diff-tree", "--root", "-r", "-z", "--no-renames", //nolint:gosec // G204: git, and no shell.
			"--no-commit-id", "--name-only", c)
		out, err := cmd.Output()
		if err != nil {
			return fmt.Errorf("git diff-tree %s: %w", c, err)
		}
		for _, p := range strings.Split(string(out), "\x00") {
			if p != "" && !strings.HasPrefix(p, prefix) {
				return fmt.Errorf("a retro may change only %s, and it changed %q", prefix, p)
			}
		}
	}
	if _, err := kit.SkillsAt(ctx, h.Worktree, tip); err != nil {
		return fmt.Errorf("the retro's skills fail the check: %w", err)
	}
	return nil
}
