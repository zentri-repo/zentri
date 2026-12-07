// SPDX-License-Identifier: Apache-2.0

package adapters_test

import (
	"bytes"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"zentri.dev/zentri/adapters"
)

// templateSkills maps each template skill's path, <name>/SKILL.md, to its
// bytes.
func templateSkills(t *testing.T) map[string][]byte {
	t.Helper()
	files, err := adapters.TemplateSkills()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for _, f := range files {
		out[f.Path] = f.Data
	}
	return out
}

// skillFrontmatter reads the name and description of a SKILL.md. Claude
// Code, Codex and OpenCode read frontmatter only when "---" is the first
// line. Each value must be a plain YAML scalar on one line.
func skillFrontmatter(t *testing.T, file string, b []byte) (name, description, body string) {
	t.Helper()
	rest, ok := strings.CutPrefix(string(b), "---\n")
	if !ok {
		t.Fatalf("%s does not start with ---", file)
	}
	head, body, ok := strings.Cut(rest, "\n---\n")
	if !ok {
		t.Fatalf("%s has no closing ---", file)
	}
	for _, line := range strings.Split(head, "\n") {
		key, value, _ := strings.Cut(line, ": ")
		switch key {
		case "name":
			name = value
		case "description":
			description = value
		default:
			t.Errorf("%s: unexpected frontmatter line %q", file, line)
		}
		if strings.Contains(value, ": ") || strings.Contains(value, " #") {
			t.Errorf("%s: %s is not a plain YAML scalar: %q", file, key, value)
		}
	}
	return name, description, body
}

func TestTemplateSkillsTeachThePRDAndADRTools(t *testing.T) {
	skills := templateSkills(t)
	if got, want := slices.Sorted(maps.Keys(skills)), []string{
		"zentri-adr/SKILL.md", "zentri-implement/SKILL.md", "zentri-plan/SKILL.md",
		"zentri-prd/SKILL.md", "zentri-review/SKILL.md",
	}; !slices.Equal(got, want) {
		t.Fatalf("template skills = %q, want %q", got, want)
	}

	// The ADR skill teaches the repo's ADR shape, so it names every section
	// of docs/adr/template.md.
	template, err := os.ReadFile(filepath.Join("..", "docs", "adr", "template.md"))
	if err != nil {
		t.Fatal(err)
	}
	var adrSections []string
	for _, line := range strings.Split(string(template), "\n") {
		if strings.HasPrefix(line, "## ") {
			adrSections = append(adrSections, line)
		}
	}
	if len(adrSections) == 0 {
		t.Fatal("docs/adr/template.md has no sections")
	}

	want := map[string][]string{
		"zentri-prd": {
			"## Problem", "## Users", "## Goals", "## Non-goals", "## Requirements",
			"## Acceptance criteria", "## Open questions",
			"`zentri_ask`", "`kind: \"product\"`", "`zentri_update_prd`", "`base_revision`", "409",
			"`answered`", "`pending`", "`expired`", "`fresh: true`",
			"`question_answered`", "`question_expired`",
		},
		"zentri-adr": append(slices.Clone(adrSections),
			"`zentri_search_decisions`", "`zentri_propose_decision`", "`supersedes`",
			"`risk: \"high\"`", "`accepted`", "`proposed`", "`rejected`", "`decision_decided`",
			"a lead", "merge check",
			"security", "authentication", "permissions", "secrets", "credentials", "encryption",
			"schema migration", "deleting data", "payments", "public API",
		),
		// The workflow skills (ADR-0023) name only tools and fields that
		// server/internal/mcp/tools.go defines.
		"zentri-plan": {
			"`zentri_context`", "`zentri_search_decisions`", "`accepted`", "`zentri_search_context`", "`document`", "`author`", "`zentri-prd`", "`zentri_update_prd`",
			"`zentri_ask`", "`kind: \"product\"`", "`kind: \"technical\"`",
			"`zentri_submit_plan` before your first edit", "`summary`", "`steps`", "`files`", "`symbols`", "`kind`", "`name`",
			"`zentri_claim_file`", "`paths`", "`overlap_plan`", "`overlap_symbol`", "`symbol_near_duplicate`",
			"`zentri_get_session_diff`", "`zentri_post_note`",
		},
		"zentri-implement": {
			"`zentri-plan`", "`zentri_submit_plan`", "`zentri_claim_file`", "`paths`", "`zentri_release_file`",
			"`claim_released`", "`zentri_get_session_diff`", "`zentri_post_note`", "Commit each step",
			"`zentri_ask`", "`blocking: true`", "`zentri-adr`", "`zentri_propose_decision`", "`zentri_check_inbox`",
		},
		"zentri-review": {
			"subagents", "self-review pass", "`zentri_context`", "claimed", "merge check", "`zentri_submit_plan`",
			"`symbols`", "`zentri_search_decisions`", "`accepted`", "`zentri_propose_decision`", "`zentri_ask`",
			"`zt done --pr`",
		},
	}
	for file, b := range skills {
		dir := path.Dir(file)
		if err := adapters.CheckSkill(file, b); err != nil {
			t.Error(err)
		}
		name, description, body := skillFrontmatter(t, file, b)
		if name != dir {
			t.Errorf("%s: name %q, want the directory name %q", file, name, dir)
		}
		// Claude Code lists at most 1,536 characters of a description, and
		// Codex refuses an empty one.
		if description == "" || len(description) > 1536 {
			t.Errorf("%s: description %q must be 1 to 1536 bytes", file, description)
		}
		// Compare across line breaks, so rewrapping the prose fails nothing.
		prose := strings.Join(strings.Fields(body), " ")
		for _, w := range want[dir] {
			if !strings.Contains(prose, w) {
				t.Errorf("%s does not say %q", file, w)
			}
		}
	}
}

// TestEveryKitCarriesTheTemplateSkillsByteForByte: each kit with a native
// skills path copies the one source, so a kit that drops a skill, or holds
// a copy that drifted from adapters/skills, fails here.
func TestEveryKitCarriesTheTemplateSkillsByteForByte(t *testing.T) {
	skills := templateSkills(t)
	exe, _ := fakeZentri(t)
	managed := func(agent string) map[string][]byte {
		files, err := adapters.Managed(agent)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string][]byte{}
		for _, f := range files {
			out[f.Path] = f.Data
		}
		return out
	}
	for _, k := range []struct {
		kit   string
		files map[string][]byte
		dir   string
	}{
		{"the Claude Code plugin", claudeKit(t, exe), "skills"},
		{"the Claude Code sandbox kit", managed("claude-code"), "etc/claude-code/.claude/skills"},
		{"the Codex sandbox kit", managed("codex"), "etc/codex/skills"},
		{"the OpenCode sandbox kit", managed("opencode"), "etc/opencode/zentri/skills"},
	} {
		for file, want := range skills {
			got, ok := k.files[path.Join(k.dir, file)]
			if !ok {
				t.Errorf("%s lacks %s under %s", k.kit, file, k.dir)
			} else if !bytes.Equal(got, want) {
				t.Errorf("%s: %s drifted from adapters/skills/%s", k.kit, path.Join(k.dir, file), file)
			}
		}
	}
}

// TestTheTemplateSkillsHaveOneCopy: the kits embed adapters/skills, and the
// docs for the agents without a native skills path point there, so no
// other file in adapters may hold a copy that could drift.
func TestTheTemplateSkillsHaveOneCopy(t *testing.T) {
	skills := templateSkills(t)
	var names []string
	for file := range skills {
		names = append(names, path.Dir(file))
	}
	err := filepath.WalkDir(".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(p, ".go") || strings.HasPrefix(filepath.ToSlash(p), "skills/") {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for _, name := range names {
			if bytes.Contains(b, []byte("name: "+name+"\n")) {
				t.Errorf("%s holds a copy of the %s skill; link to adapters/skills instead", p, name)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, doc := range []string{"codex/README.md", "generic-mcp/README.md"} {
		b, err := os.ReadFile(filepath.FromSlash(doc))
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range names {
			if !bytes.Contains(b, []byte("adapters/skills/"+name)) {
				t.Errorf("%s does not point to adapters/skills/%s", doc, name)
			}
		}
	}
}
