// SPDX-License-Identifier: Apache-2.0

package templates

import (
	"strings"
	"testing"
)

func TestEveryTemplateIsReadyToUse(t *testing.T) {
	all, err := All()
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 {
		t.Fatalf("got %d templates, want 3", len(all))
	}
	for _, tpl := range all {
		t.Run(tpl.Name, func(t *testing.T) {
			if tpl.Description == "" || tpl.Run == "" || len(tpl.Tasks) < 3 {
				t.Fatalf("template.json is incomplete: %+v", tpl)
			}
			files, err := tpl.Files("my-project")
			if err != nil {
				t.Fatal(err)
			}
			if len(files["README.md"]) == 0 {
				t.Error("no README.md")
			}
			if _, ok := files[manifest]; ok {
				t.Error("the project holds template.json")
			}
			tickets := map[string]int{}
			for _, task := range tpl.Tasks {
				if strings.ContainsAny(task.Prompt, "\"$`\\!") {
					t.Errorf("%q does not survive double quotes in a shell", task.Prompt)
				}
				if task.Shows == "" {
					t.Errorf("%q does not say what it shows", task.Prompt)
				}
				ticket, _, ok := strings.Cut(task.Prompt, ":")
				if !ok {
					t.Errorf("%q names no ticket", task.Prompt)
				}
				tickets[ticket]++
				if want := `zt start --project my-project "` + task.Prompt + `"`; !strings.Contains(string(files["TASKS.md"]), want) {
					t.Errorf("TASKS.md lacks %s", want)
				}
			}
			// zt prints the first task and its repeat as the thing to try.
			if first, _, _ := strings.Cut(tpl.Tasks[0].Prompt, ":"); tickets[first] != 2 {
				t.Errorf("%d tasks name the first ticket %s, want 2", tickets[first], first)
			}
		})
	}
}
