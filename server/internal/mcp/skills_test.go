// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"regexp"
	"testing"

	"zentri.dev/zentri/adapters"
)

// Every tool a template skill names is one the coordinator serves
// (ADR-0023), so a renamed tool cannot leave a skill pointing at nothing.
func TestTemplateSkillsNameOnlyServedTools(t *testing.T) {
	served := map[string]bool{}
	for _, tl := range tools {
		served[tl.def.Name] = true
	}
	skills, err := adapters.TemplateSkills()
	if err != nil {
		t.Fatal(err)
	}
	named := regexp.MustCompile(`\bzentri_[a-z_]+\b`)
	for _, f := range skills {
		n := 0
		for _, name := range named.FindAllString(string(f.Data), -1) {
			n++
			if !served[name] {
				t.Errorf("%s names %s, which tools.go does not define", f.Path, name)
			}
		}
		if n == 0 {
			t.Errorf("%s names no tool", f.Path)
		}
	}
}
