// SPDX-License-Identifier: Apache-2.0

package kit

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"zentri.dev/zentri/adapters"
)

func skillText(name, description string) string {
	return "---\nname: " + name + "\ndescription: " + description + "\n---\n\nRepo rules.\n"
}

func TestSkillsWithoutOverridesAreTheTemplateSkills(t *testing.T) {
	_, wt := newWorktree(t, nil)
	got, err := Skills(context.Background(), wt)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := adapters.TemplateSkillsVersion()
	if v := adapters.SkillsVersion(got); v != want {
		t.Errorf("version %s, want the template version %s", v, want)
	}
}

// TestACommittedOverrideReachesTheWrittenKit: a repository's
// zentri/skills replace a template skill and add their own, in both the
// Claude Code plugin and the OpenCode skills directory, and an uncommitted
// edit does not.
func TestACommittedOverrideReachesTheWrittenKit(t *testing.T) {
	plan := skillText("zentri-plan", "Our plan.")
	extra := skillText("team-style", "Our style.")
	_, wt := newWorktree(t, func(repo string) {
		writeT(t, filepath.Join(repo, "zentri", "skills", "zentri-plan", "SKILL.md"), plan, 0o644)
		writeT(t, filepath.Join(repo, "zentri", "skills", "team-style", "SKILL.md"), extra, 0o644)
	})
	// Not committed, so not in the kit.
	writeT(t, filepath.Join(wt, "zentri", "skills", "team-style", "SKILL.md"), skillText("team-style", "Changed."), 0o644)

	skills, err := Skills(context.Background(), wt)
	if err != nil {
		t.Fatal(err)
	}
	version := adapters.SkillsVersion(skills)
	if template, _ := adapters.TemplateSkillsVersion(); version == template {
		t.Fatal("overrides kept the template version")
	}

	for _, c := range []struct{ agent, dir string }{
		{Claude, filepath.Join(Dir, "claude-code", "skills")},
		{OpenCode, filepath.Join(Dir, "opencode", "skills")},
	} {
		s := sessionT(t, c.agent)
		s.SkillsVersion = version
		prepareT(t, wt, s)
		for name, want := range map[string]string{"zentri-plan": plan, "team-style": extra} {
			b, err := os.ReadFile(filepath.Join(wt, c.dir, name, "SKILL.md"))
			if err != nil || string(b) != want {
				t.Errorf("%s: %s/SKILL.md = %q, %v; want the committed override", c.agent, name, b, err)
			}
		}
		if _, err := os.Stat(filepath.Join(wt, c.dir, "zentri-review", "SKILL.md")); err != nil {
			t.Errorf("%s: the template skill zentri-review is missing: %v", c.agent, err)
		}
	}

	s := sessionT(t, Claude)
	s.SkillsVersion = strings.Repeat("0", 24)
	if _, _, err := Prepare(context.Background(), wt, s); err == nil || !strings.Contains(err.Error(), "recorded") {
		t.Errorf("Prepare with another recorded version: %v", err)
	}
}

func TestSkillsRefuseABadOverride(t *testing.T) {
	ok := skillText("mine", "fine")
	for _, c := range []struct {
		name  string
		setup func(t *testing.T, repo string)
		want  string
	}{
		{"symlink", func(t *testing.T, repo string) {
			if err := os.MkdirAll(filepath.Join(repo, "zentri", "skills", "mine"), 0o755); err != nil {
				t.Fatal(err)
			}
			writeT(t, filepath.Join(repo, "outside.md"), ok, 0o644)
			if err := os.Symlink("../../../outside.md", filepath.Join(repo, "zentri", "skills", "mine", "SKILL.md")); err != nil {
				t.Fatal(err)
			}
		}, "zentri/skills/mine/SKILL.md: not a regular file (mode 120000)"},
		{"skills is a file", func(t *testing.T, repo string) {
			writeT(t, filepath.Join(repo, "zentri", "skills"), ok, 0o644)
		}, "zentri/skills is a blob"},
		{"other file", func(t *testing.T, repo string) {
			writeT(t, filepath.Join(repo, "zentri", "skills", "mine", "SKILL.md"), ok, 0o644)
			writeT(t, filepath.Join(repo, "zentri", "skills", "mine", "run.sh"), "echo\n", 0o755)
		}, "zentri/skills/mine/run.sh: only <name>/SKILL.md"},
		{"top-level file", func(t *testing.T, repo string) {
			writeT(t, filepath.Join(repo, "zentri", "skills", "SKILL.md"), ok, 0o644)
		}, "zentri/skills/SKILL.md: only <name>/SKILL.md"},
		{"nested", func(t *testing.T, repo string) {
			writeT(t, filepath.Join(repo, "zentri", "skills", "a", "b", "SKILL.md"), ok, 0o644)
		}, "zentri/skills/a/b/SKILL.md: only <name>/SKILL.md"},
		{"oversized", func(t *testing.T, repo string) {
			writeT(t, filepath.Join(repo, "zentri", "skills", "mine", "SKILL.md"), ok+strings.Repeat("x", adapters.MaxSkillBytes), 0o644)
		}, "zentri/skills/mine/SKILL.md: 65"},
		{"too many", func(t *testing.T, repo string) {
			for i := range adapters.MaxSkills + 1 {
				name := "s" + strings.Repeat("x", i)
				writeT(t, filepath.Join(repo, "zentri", "skills", name, "SKILL.md"), skillText(name, "d"), 0o644)
			}
		}, "more than 32"},
		{"bad name", func(t *testing.T, repo string) {
			writeT(t, filepath.Join(repo, "zentri", "skills", "My_Skill", "SKILL.md"), skillText("My_Skill", "d"), 0o644)
		}, "My_Skill/SKILL.md"},
		{"bad frontmatter", func(t *testing.T, repo string) {
			writeT(t, filepath.Join(repo, "zentri", "skills", "mine", "SKILL.md"), "# mine\n", 0o644)
		}, "mine/SKILL.md: the first line must be ---"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, wt := newWorktree(t, func(repo string) { c.setup(t, repo) })
			_, err := Skills(context.Background(), wt)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want one containing %q", err, c.want)
			}
			// Prepare refuses too, rather than drop the file.
			if _, _, err := Prepare(context.Background(), wt, sessionT(t, Claude)); err == nil {
				t.Error("Prepare wrote a kit despite the bad override")
			}
		})
	}
}
