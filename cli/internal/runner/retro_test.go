// SPDX-License-Identifier: Apache-2.0

package runner

import (
	"slices"
	"strings"
	"testing"

	"zentri.dev/zentri/cli/internal/client"
)

const goodSkill = "---\nname: zentri-plan\ndescription: Plan before the first edit, and say which question it answers.\n---\n\nSubmit the plan first.\n"

// A retro run pushes only a change confined to zentri/skills/ whose skills
// pass the kit's check (ADR-0023, E2).
func TestRunRetroGuard(t *testing.T) {
	for name, tc := range map[string]struct {
		edits   []map[string]string
		outcome string
		why     string
	}{
		"good change": {
			edits:   []map[string]string{{"zentri/skills/zentri-plan/SKILL.md": goodSkill}},
			outcome: client.OutcomeDone,
		},
		"outside path": {
			edits:   []map[string]string{{"zentri/skills/zentri-plan/SKILL.md": goodSkill, ".github/workflows/ci.yml": "on: push\n"}},
			outcome: client.OutcomeFailed, why: `changed ".github/workflows/ci.yml"`,
		},
		"outside path changed back": {
			edits: []map[string]string{{"zentri/skills/zentri-plan/SKILL.md": goodSkill, "Makefile": "x:\n"},
				{"Makefile": ""}},
			outcome: client.OutcomeFailed, why: `changed "Makefile"`,
		},
		"leading space": {
			edits:   []map[string]string{{" zentri/skills/zentri-plan/SKILL.md": goodSkill}},
			outcome: client.OutcomeFailed, why: `changed " zentri/skills/zentri-plan/SKILL.md"`,
		},
		"bad SKILL.md": {
			edits:   []map[string]string{{"zentri/skills/zentri-plan/SKILL.md": "---\nname: other\ndescription: d\n---\n"}},
			outcome: client.OutcomeFailed, why: "the retro's skills fail the check",
		},
		"extra file under skills": {
			edits:   []map[string]string{{"zentri/skills/zentri-plan/run.sh": "#!/bin/sh\n"}},
			outcome: client.OutcomeFailed, why: "only <name>/SKILL.md",
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, lease(func(l *client.Lease) { l.Retro = true }))
			e.sb.commits, e.sb.edits = 0, tc.edits
			e.run(t)
			f := e.finished(t)
			if f.outcome != tc.outcome {
				t.Fatalf("finish = %+v, want %s", f, tc.outcome)
			}
			pushed := slices.Contains(e.sb.calls, "push:claude-code:github")
			if pushed != (tc.outcome == client.OutcomeDone) || (f.branch != nil) != pushed {
				t.Fatalf("pushed %v, branch %v, calls %v", pushed, f.branch, e.sb.calls)
			}
			if tc.why != "" && !strings.Contains(e.log.String(), tc.why) {
				t.Fatalf("log lacks %q:\n%s", tc.why, e.log)
			}
		})
	}
}

// The guard holds only for retros; any other run pushes what it changed.
func TestRunNonRetroPushesAnyPath(t *testing.T) {
	e := newEnv(t, lease())
	e.sb.commits, e.sb.edits = 0, []map[string]string{{".github/workflows/ci.yml": "on: push\n"}}
	e.run(t)
	if f := e.finished(t); f.outcome != client.OutcomeDone || f.branch == nil {
		t.Fatalf("finish = %+v", f)
	}
}
