// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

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
