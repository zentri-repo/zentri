// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"

	"zentri.dev/zentri/cli/internal/forge"
	"zentri.dev/zentri/cli/internal/local"
	"zentri.dev/zentri/pkg/launcher"
)

// maxListed is how many uncommitted files the refusal of zt done names.
const maxListed = 50

// refuseUncommitted fails with ExitUncommitted when the session's checkout
// holds work that no commit holds. It changes nothing.
func refuseUncommitted(ctx context.Context, l launcher.Launcher, rec local.Record) error {
	id := short(rec.SessionID)
	changes, err := l.Uncommitted(ctx, rec.Launcher)
	if err != nil {
		return fmt.Errorf("session %s: zt done changed nothing: %w", id, err)
	}
	if len(changes) == 0 {
		return nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "session %s has work that no commit holds, so zt done changed nothing:\n", id)
	for i, c := range changes {
		if i == maxListed {
			fmt.Fprintf(&b, "  and %d more\n", len(changes)-maxListed)
			break
		}
		if c.From != "" {
			fmt.Fprintf(&b, "  %s %s -> %s\n", c.Code, quoteName(c.From), quoteName(c.Path))
		} else {
			fmt.Fprintf(&b, "  %s %s\n", c.Code, quoteName(c.Path))
		}
	}
	h := rec.Launcher
	switch {
	case !sandboxed(l):
		fmt.Fprintf(&b, "Commit or remove these files in %s, then rerun zt done %s.", h.Worktree, id)
	case agentExited(ctx, l, h):
		fmt.Fprintf(&b, "The agent has exited, so nothing can commit these files in sandbox %s now. "+
			"openshell sandbox download %s %s/PATH DIR copies one out. "+
			"To drop them, and the commits on branch %s with them, run openshell sandbox delete %s, then rerun zt done %s.",
			h.Name, h.Name, h.Workdir, h.Branch, h.Name, id)
	default:
		fmt.Fprintf(&b, "Commit or remove these files in %s in sandbox %s, then rerun zt done %s. "+
			"zt attach %s takes you to the agent.", h.Workdir, h.Name, id, id)
	}
	return &exitError{code: ExitUncommitted, err: errors.New(b.String())}
}

// agentExited reports whether the launcher knows that the agent is gone.
func agentExited(ctx context.Context, l launcher.Launcher, h launcher.Handle) bool {
	alive, err := l.Alive(ctx, h)
	return err == nil && !alive
}

// doneOptions are the flags of zt done that publish the branch.
type doneOptions struct {
	push   bool   // push the branch once the session is done
	remote string // the git remote that push pushes to
	pr     bool   // also open a pull request; implies push
}

// rerun is the zt done command that retries a failed push or pull request.
func (o doneOptions) rerun(id string) string {
	cmd := "zt done --push"
	if o.pr {
		cmd = "zt done --pr"
	}
	if o.remote != "origin" {
		cmd += " --remote " + o.remote
	}
	return cmd + " " + id
}

// pushURL returns the URL that git pushes the worktree's remote to. It
// changes nothing, so zt done can learn before it ends the session that
// the remote exists. The URL can hold a password, so it is never printed.
func pushURL(ctx context.Context, worktree, remote string) (string, error) {
	out, err := runCommand(ctx, "git", "-C", worktree, "remote", "get-url", "--push", remote)
	if err != nil {
		return "", fmt.Errorf("find git remote %s: %w", remote, err)
	}
	return strings.TrimSpace(out), nil
}

// publish pushes the session's branch to the remote and, for --pr, opens
// a pull request. The session is done by now, so each error says how to
// retry.
func (d Deps) publish(ctx context.Context, rec local.Record, o doneOptions, remoteURL string) error {
	id, h := short(rec.SessionID), rec.Launcher
	if err := pushBranch(ctx, d.Stderr, h.Worktree, o.remote, h.Branch); err != nil {
		return fmt.Errorf("session %s is done, but pushing branch %s to %s failed; rerun %s: %w",
			id, h.Branch, o.remote, o.rerun(id), err)
	}
	fmt.Fprintf(d.Stdout, "zt pushed branch %s to %s.\n", h.Branch, o.remote)
	if !o.pr {
		return nil
	}
	f, err := d.Forge(remoteURL)
	if err != nil {
		return fmt.Errorf("session %s is done and branch %s is pushed, but zt cannot open a pull request: %w", id, h.Branch, err)
	}
	title := truncate(rec.Summary, 120)
	if title == "" {
		title = h.Branch
	}
	body := "Zentri session " + rec.SessionID + " made this branch"
	if rec.IntentID != "" {
		body += ", for intent " + rec.IntentID
	}
	addr, err := f.Open(ctx, forge.PR{Head: h.Branch, Base: h.Base, Title: title, Body: body + "."})
	if err != nil {
		return fmt.Errorf("session %s is done and branch %s is pushed, but opening a pull request on %s failed; rerun %s: %w",
			id, h.Branch, f.Repo(), o.rerun(id), err)
	}
	fmt.Fprintf(d.Stdout, "zt opened a pull request on %s: %s\n", f.Repo(), addr)
	return nil
}

// pushBranch pushes branch from the worktree to the same branch on remote
// with the user's own git and credentials, and makes it the branch's
// upstream. It never forces: the refspec has no "+", and there is no
// --force, so the remote takes only a fast-forward. git's progress goes to
// progress.
func pushBranch(ctx context.Context, progress io.Writer, worktree, remote, branch string) error {
	ref := "refs/heads/" + branch
	cmd := exec.CommandContext(ctx, "git", "-C", worktree, "push", "--set-upstream", remote, ref+":"+ref) //nolint:gosec // G204: the user's git, and no shell.
	cmd.Stdout, cmd.Stderr = progress, progress
	return cmd.Run()
}

// quoteName prints a file name as it is, or quoted in Go syntax when it
// holds a quote, a backslash, or a character that is not printable. The
// names come from the agent's checkout, so they must not reach the
// terminal raw.
func quoteName(s string) string {
	if q := strconv.Quote(s); q[1:len(q)-1] != s {
		return q
	}
	return s
}
