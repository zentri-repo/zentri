// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/auth"
	"zentri.dev/zentri/server/internal/oneline"
	"zentri.dev/zentri/server/internal/plans"
)

func submitPlan(ctx context.Context, c *call, in plans.PlanInput) (string, error) {
	s, err := c.session(ctx, auth.PlansSubmit)
	if err != nil {
		return "", err
	}
	out, err := c.d.Plans.Submit(ctx, s.ID, in)
	if err != nil {
		return "", err
	}
	return jsonText(out)
}

type diffInput struct {
	SessionID uuid.UUID `json:"session_id"`
	Path      string    `json:"path,omitempty"`
	Offset    int       `json:"offset,omitempty"`
}

// digestReserve is the room a diff result leaves for the notice digest: its
// lines at their longest, with the heading.
const digestReserve = 3 << 10

func getSessionDiff(ctx context.Context, c *call, in diffInput) (string, error) {
	s, err := c.d.Sessions.Get(ctx, in.SessionID)
	if err != nil {
		return "", err
	}
	if _, err := c.authorize(auth.SessionDiffRead, s.Resource()); err != nil {
		// As over REST, a session in another org does not exist.
		if s.Resource().OrgID != c.p.OrgID {
			return "", apperr.NotFound("session")
		}
		return "", err
	}
	d, err := c.d.Plans.Diff(ctx, s.ID, plans.DiffQuery{Path: in.Path, Offset: in.Offset})
	if err != nil {
		return "", err
	}
	return renderDiff(d, MaxResultBytes-digestReserve), nil
}

// renderDiff lays out a diff as text in at most limit bytes. JSON would
// escape the patch's "<", ">", and "&" and spend the room on it. The patch
// slice always shows whole. The files and symbols share the room left and
// say when they were cut.
func renderDiff(d plans.Diff, limit int) string {
	if d.SnapshotID == nil {
		return fmt.Sprintf("Session %s has sent no snapshot yet.", d.SessionID)
	}
	head := fmt.Sprintf("Diff of session %s against %s, sent %s.", d.SessionID, *d.BaseCommit,
		d.CreatedAt.UTC().Format(time.RFC3339))
	patchHead := fmt.Sprintf("Patch bytes %d to %d of %d.", d.Offset, d.Offset+len(d.Patch), d.PatchBytes)
	if d.NextOffset != nil {
		patchHead += fmt.Sprintf(" Next offset %d.", *d.NextOffset)
	} else {
		patchHead += " This is the last slice."
	}
	if d.PatchTruncated {
		patchHead += " The sender cut the patch to fit."
	}
	room := limit - len(head) - len(patchHead) - len(d.Patch) - 4

	files := make([]string, len(d.Numstat))
	for i, e := range d.Numstat {
		if e.Binary {
			files[i] = "bin " + oneline.Clean(e.Path)
		} else {
			files[i] = fmt.Sprintf("+%d -%d %s", e.Added, e.Deleted, oneline.Clean(e.Path))
		}
	}
	syms := make([]string, len(d.Symbols))
	for i, sy := range d.Symbols {
		line := fmt.Sprintf("%s %s %s", sy.Kind, sy.Name, sy.Path)
		if sy.Signature != "" {
			line += ": " + sy.Signature
		}
		syms[i] = oneline.Truncate(oneline.Clean(line), diffLine)
	}
	fileBlock := listBlock("Files", files, room/2)
	symBlock := listBlock("Symbols", syms, room-len(fileBlock))
	return strings.Join([]string{head, fileBlock, symBlock, patchHead, d.Patch}, "\n")
}

// diffLine bounds one file or symbol line, in runes.
const diffLine = 300

// listBlock is a heading and as many lines as fit in room bytes. The
// heading says how many show and whether more were cut.
func listBlock(name string, lines []string, room int) string {
	heading := func(n int) string {
		return fmt.Sprintf("%s %d of %d (more: %t):", name, n, len(lines), n < len(lines))
	}
	used := len(heading(len(lines)))
	n := 0
	for _, l := range lines {
		if used+1+len(l) > room {
			break
		}
		used += 1 + len(l)
		n++
	}
	return strings.Join(append([]string{heading(n)}, lines[:n]...), "\n")
}

// planLine bounds the plan summary zentri_context shows, in runes.
const planLine = 200

// planBudget bounds the plan lines in zentri_context, in bytes.
const planBudget = 600

// planLines shows a session's current plan in zentri_context: its summary
// and step count, and the files that fit.
func planLines(p *plans.Plan) []string {
	if p == nil {
		return nil
	}
	summary := fmt.Sprintf("Plan: %s (%d steps).", oneline.Truncate(oneline.Clean(p.Summary), planLine), len(p.Steps))
	files := make([]string, len(p.Files))
	for i, f := range p.Files {
		files[i] = oneline.Clean(f)
	}
	return []string{summary, pathsLine(fmt.Sprintf("Plan files: %d", len(files)), files, planBudget-len(summary)-1)}
}
