// SPDX-License-Identifier: Apache-2.0

package kb

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCheckRedactsAndBounds(t *testing.T) {
	token := "ghp_" + strings.Repeat("a", 36)
	title, body, kinds, err := check(Input{Title: "Deploy", Body: "Use " + token + " to push."})
	if err != nil {
		t.Fatal(err)
	}
	if title != "Deploy" || strings.Contains(body, token) || len(kinds) == 0 {
		t.Fatalf("check = %q %q %v", title, body, kinds)
	}
	for name, in := range map[string]Input{
		"no title":       {Body: "b"},
		"two-line title": {Title: "a\nb", Body: "b"},
		"long title":     {Title: strings.Repeat("t", MaxTitleBytes+1), Body: "b"},
		"blank body":     {Title: "t", Body: " \n\t"},
		"long body":      {Title: "t", Body: strings.Repeat("b", MaxBodyBytes+1)},
		"NUL body":       {Title: "t", Body: "a\x00b"},
		"not UTF-8":      {Title: "t", Body: "a\xffb"},
	} {
		if _, _, _, err := check(in); err == nil {
			t.Errorf("%s: check accepted it", name)
		}
	}
}

func TestHeadCountsRunes(t *testing.T) {
	s := strings.Repeat("é", 10)
	if got := head(s, 4); got != "éééé" || !utf8.ValidString(got) {
		t.Fatalf("head = %q", got)
	}
	if got := head("ab", 5); got != "ab" {
		t.Fatalf("head short = %q", got)
	}
}

func TestKinds(t *testing.T) {
	for _, k := range Kinds {
		if !k.Valid() {
			t.Errorf("%s is not valid", k)
		}
	}
	if Kind("chat").Valid() {
		t.Error("chat is valid")
	}
}
