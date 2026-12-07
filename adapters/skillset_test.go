// SPDX-License-Identifier: Apache-2.0

package adapters_test

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"zentri.dev/zentri/adapters"
)

func skill(name, description, body string) adapters.File {
	return adapters.File{
		Path: name + "/SKILL.md",
		Data: []byte("---\nname: " + name + "\ndescription: " + description + "\n---\n\n" + body),
	}
}

func TestSkillsVersion(t *testing.T) {
	a, b := skill("a", "one", "A"), skill("b", "two", "B")
	v := adapters.SkillsVersion([]adapters.File{a, b})
	if !regexp.MustCompile(`^[0-9a-f]{24}$`).MatchString(v) {
		t.Fatalf("version %q is not 24 lowercase hex digits", v)
	}
	if again := adapters.SkillsVersion([]adapters.File{a, b}); again != v {
		t.Errorf("not stable: %q then %q", v, again)
	}
	if swapped := adapters.SkillsVersion([]adapters.File{b, a}); swapped != v {
		t.Errorf("order changes it: %q and %q", v, swapped)
	}
	// Every single byte flip, in a path or in data, changes the version.
	for i := range a.Data {
		c := adapters.File{Path: a.Path, Data: slices.Clone(a.Data)}
		c.Data[i] ^= 1
		if adapters.SkillsVersion([]adapters.File{c, b}) == v {
			t.Fatalf("flipping data byte %d keeps the version", i)
		}
	}
	for i := range a.Path {
		p := []byte(a.Path)
		p[i] ^= 1
		if adapters.SkillsVersion([]adapters.File{{Path: string(p), Data: a.Data}, b}) == v {
			t.Fatalf("flipping path byte %d keeps the version", i)
		}
	}
	// The length prefix keeps a byte moving between path and data, or
	// between files, from colliding.
	shifted := []adapters.File{{Path: "a", Data: []byte("bc")}}
	if adapters.SkillsVersion(shifted) == adapters.SkillsVersion([]adapters.File{{Path: "ab", Data: []byte("c")}}) {
		t.Error("moving a byte from data to path keeps the version")
	}
	if adapters.SkillsVersion([]adapters.File{a}) == v || adapters.SkillsVersion(nil) == v {
		t.Error("dropping a file keeps the version")
	}
	// Pin the encoding: sha256("x\x001\x00y")[:12].
	if got := adapters.SkillsVersion([]adapters.File{{Path: "x", Data: []byte("y")}}); got != "08682fdd6cff59adc1417e42" {
		t.Errorf("SkillsVersion(x=y) = %q", got)
	}
}

func TestWithOverridesReplacesAndAdds(t *testing.T) {
	base, err := adapters.TemplateSkills()
	if err != nil {
		t.Fatal(err)
	}
	same, err := adapters.WithOverrides(nil)
	if err != nil {
		t.Fatal(err)
	}
	if adapters.SkillsVersion(same) != adapters.SkillsVersion(base) {
		t.Error("no overrides changed the version")
	}
	if v, _ := adapters.TemplateSkillsVersion(); v != adapters.SkillsVersion(base) {
		t.Error("TemplateSkillsVersion differs from SkillsVersion(TemplateSkills)")
	}

	plan := skill("zentri-plan", "Our own plan steps.", "Plan our way.\n")
	extra := skill("team-style", "Our style guide.", "Use tabs.\n")
	got, err := adapters.WithOverrides([]adapters.File{extra, plan})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(base)+1 {
		t.Fatalf("%d skills, want %d", len(got), len(base)+1)
	}
	if !slices.IsSortedFunc(got, func(a, b adapters.File) int { return strings.Compare(a.Path, b.Path) }) {
		t.Error("the set is not sorted by path")
	}
	byPath := map[string]string{}
	for _, f := range got {
		byPath[f.Path] = string(f.Data)
	}
	if byPath["zentri-plan/SKILL.md"] != string(plan.Data) {
		t.Error("the override did not replace zentri-plan")
	}
	if byPath["team-style/SKILL.md"] != string(extra.Data) {
		t.Error("the new skill was not added")
	}
	if adapters.SkillsVersion(got) == adapters.SkillsVersion(base) {
		t.Error("overrides kept the version")
	}
}

func TestWithOverridesRefusesABadSkill(t *testing.T) {
	ok := skill("mine", "fine", "body")
	long := strings.Repeat("x", adapters.MaxSkillDescription+1)
	many := make([]adapters.File, adapters.MaxSkills+1)
	for i := range many {
		many[i] = skill(fmt.Sprintf("s%d", i), "d", "")
	}
	for _, c := range []struct {
		name  string
		files []adapters.File
		want  string
	}{
		{"too many", many, "more than 32"},
		{"duplicate", []adapters.File{ok, ok}, "mine/SKILL.md: given twice"},
		{"upper-case name", []adapters.File{skill("Mine", "d", "")}, "Mine/SKILL.md"},
		{"name too long", []adapters.File{skill(strings.Repeat("a", 65), "d", "")}, "<name>/SKILL.md"},
		{"dotted name", []adapters.File{{Path: "../SKILL.md", Data: ok.Data}}, "../SKILL.md"},
		{"nested", []adapters.File{{Path: "a/b/SKILL.md", Data: ok.Data}}, "a/b/SKILL.md"},
		{"other file", []adapters.File{{Path: "mine/run.sh", Data: ok.Data}}, "mine/run.sh"},
		{"oversized", []adapters.File{{Path: "mine/SKILL.md", Data: append(slices.Clone(ok.Data), make([]byte, adapters.MaxSkillBytes)...)}}, "more than 65536"},
		{"not UTF-8", []adapters.File{{Path: "mine/SKILL.md", Data: append(slices.Clone(ok.Data), 0xff)}}, "not UTF-8"},
		{"no frontmatter", []adapters.File{{Path: "mine/SKILL.md", Data: []byte("# mine\n")}}, "first line must be ---"},
		{"unclosed", []adapters.File{{Path: "mine/SKILL.md", Data: []byte("---\nname: mine\ndescription: d\n")}}, "no closing ---"},
		{"extra key", []adapters.File{{Path: "mine/SKILL.md", Data: []byte("---\nname: mine\ndescription: d\nallowed-tools: Bash\n---\n")}}, "unexpected frontmatter line"},
		{"repeated key", []adapters.File{{Path: "mine/SKILL.md", Data: []byte("---\nname: mine\nname: mine\ndescription: d\n---\n")}}, "unexpected frontmatter line"},
		{"not a plain scalar", []adapters.File{skill("mine", "a: b", "")}, "not a plain YAML scalar"},
		{"comment", []adapters.File{skill("mine", "a #b", "")}, "not a plain YAML scalar"},
		{"name differs", []adapters.File{{Path: "mine/SKILL.md", Data: skill("yours", "d", "").Data}}, `name "yours" must equal the directory "mine"`},
		{"empty description", []adapters.File{skill("mine", "", "")}, "description must be 1 to 1536"},
		{"long description", []adapters.File{skill("mine", long, "")}, "description must be 1 to 1536"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := adapters.WithOverrides(c.files)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err = %v, want one containing %q", err, c.want)
			}
		})
	}
}
