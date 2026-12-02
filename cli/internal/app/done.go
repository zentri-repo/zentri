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

	"zentri.dev/zentri/cli/internal/client"
	"zentri.dev/zentri/cli/internal/forge"
	"zentri.dev/zentri/cli/internal/local"
	"zentri.dev/zentri/pkg/launcher"
)

// maxListed is how many uncommitted files the refusal of zt done names.
const maxListed = 50

// refuseUncommitted fails with ExitUncommitted when the session's checkout
// holds work that no commit holds. It changes nothing. With discard, work
// in a sandbox whose agent has exited does not fail: it returns that work,
// for zt done to drop with the sandbox.
func refuseUncommitted(ctx context.Context, l launcher.Launcher, rec local.Record, discard bool) ([]launcher.Change, error) {
	id := short(rec.SessionID)
	changes, err := l.Uncommitted(ctx, rec.Launcher)
	if err != nil {
		return nil, fmt.Errorf("session %s: zt done changed nothing: %w", id, err)
	}
	if len(changes) == 0 {
		return nil, nil
	}
	h := rec.Launcher
	exited := sandboxed(l) && agentExited(ctx, l, h)
	if discard && exited {
		return changes, nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "session %s has work that no commit holds, so zt done changed nothing:\n", id)
	writeChanges(&b, changes)
	switch {
	case !sandboxed(l):
		fmt.Fprintf(&b, "Commit or remove these files in %s, then rerun zt done %s.", h.Worktree, id)
	case exited:
		fmt.Fprintf(&b, "The agent has exited, so nothing can commit these files in sandbox %s now. "+
			"openshell sandbox download %s %s/PATH DIR copies one out. "+
			"zt done --discard %s drops them, brings the commits on branch %s home, and ends the session.",
			h.Name, h.Name, h.Workdir, id, h.Branch)
	default:
		fmt.Fprintf(&b, "Commit or remove these files in %s in sandbox %s, then rerun zt done %s. "+
			"zt attach %s takes you to the agent.", h.Workdir, h.Name, id, id)
	}
	if discard {
		b.WriteString(" --discard drops work only in a sandbox whose agent has exited.")
	}
	return nil, &exitError{code: ExitUncommitted, err: errors.New(b.String())}
}

// writeChanges lists at most maxListed changes, one to a line.
func writeChanges(w io.Writer, changes []launcher.Change) {
	for i, c := range changes {
		if i == maxListed {
			fmt.Fprintf(w, "  and %d more\n", len(changes)-maxListed)
			return
		}
		if c.From != "" {
			fmt.Fprintf(w, "  %s %s -> %s\n", c.Code, quoteName(c.From), quoteName(c.Path))
		} else {
			fmt.Fprintf(w, "  %s %s\n", c.Code, quoteName(c.Path))
		}
	}
}

// agentExited reports whether the launcher knows that the agent is gone.
func agentExited(ctx context.Context, l launcher.Launcher, h launcher.Handle) bool {
	alive, err := l.Alive(ctx, h)
	return err == nil && !alive
}

// doneOptions are the flags of zt done.
type doneOptions struct {
	push    bool   // push the branch once the session is done
	remote  string // the git remote that push pushes to
	pr      bool   // also open a pull request; implies push
	discard bool   // drop the uncommitted work of a sandbox whose agent has exited
	yes     bool   // discard without asking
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
func (d Deps) publish(ctx context.Context, c *client.Client, rec local.Record, o doneOptions, remoteURL string) error {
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
	addr, err := f.Open(ctx, forge.PR{Head: h.Branch, Base: h.Base, Title: title, Body: d.prBody(ctx, c, rec)})
	if err != nil {
		return fmt.Errorf("session %s is done and branch %s is pushed, but opening a pull request on %s failed; rerun %s: %w",
			id, h.Branch, f.Repo(), o.rerun(id), err)
	}
	fmt.Fprintf(d.Stdout, "zt opened a pull request on %s: %s\n", f.Repo(), addr)
	return nil
}

// prBody is the session's report from the coordinator, which carries its
// plan, decisions, questions, overlaps, and risk (ADR-0020). When the
// coordinator cannot give one, the pull request still opens, with a body
// that names only the session, and zt says why on stderr.
func (d Deps) prBody(ctx context.Context, c *client.Client, rec local.Record) string {
	r, err := c.SessionReport(ctx, rec.SessionID)
	if err == nil && strings.TrimSpace(r.Markdown) != "" {
		return r.Markdown
	}
	if err != nil {
		fmt.Fprintf(d.Stderr, "zt could not read the report of session %s, so the pull request names only the session: %v\n", short(rec.SessionID), err)
	}
	body := "Zentri session " + rec.SessionID + " made this branch"
	if rec.IntentID != "" {
		body += ", for intent " + rec.IntentID
	}
	return body + "."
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
