// SPDX-License-Identifier: Apache-2.0

package runner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"zentri.dev/zentri/cli/internal/client"
	"zentri.dev/zentri/pkg/launcher"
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

// An orphan history has a root commit, which diff-tree lists only with
// --root. The guard refuses a branch that does not grow from start.
func TestRetroGuardRefusesAnOrphanBranch(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(name, data string) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q", "-b", "main")
	write("README.md", "base\n")
	git("add", "-A")
	git("commit", "-q", "-m", "base")
	start := git("rev-parse", "HEAD")

	git("checkout", "-q", "--orphan", "zentri/retro")
	git("rm", "-q", "-r", "--cached", ".")
	write("Makefile", "x:\n")
	write("zentri/skills/zentri-plan/SKILL.md", goodSkill)
	git("add", "-A")
	git("commit", "-q", "-m", "orphan")

	r := &Runner{Git: "git"}
	err := r.checkRetro(context.Background(), launcher.Handle{Worktree: dir, Branch: "zentri/retro"}, start)
	if err == nil || !strings.Contains(err.Error(), "must descend from") {
		t.Fatalf("checkRetro = %v, want a refusal of the orphan branch", err)
	}
}
