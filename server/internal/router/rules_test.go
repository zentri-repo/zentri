// SPDX-License-Identifier: Apache-2.0

package router

import (
	"strings"
	"testing"

	"zentri.dev/zentri/server/internal/domain"
)

func words(n int) string { return strings.TrimSpace(strings.Repeat("word ", n)) }

func TestClassify(t *testing.T) {
	project := Config{FrontierTerms: []string{"billing"}, CheapTerms: []string{"tweak"}}.Rules()
	cases := []struct {
		name   string
		prompt string
		rules  Rules
		tier   domain.RouteTier
		rule   domain.RouteRule
	}{
		{"typo fix", "Fix the typo in README.md", DefaultRules(), domain.TierCheap, domain.RuleCheapTerm},
		{"race redesign", "Redesign the session token refresh to remove the race between concurrent refreshes",
			DefaultRules(), domain.TierFrontier, domain.RuleFrontierTerm},
		{"frontier term in any case", "Improve PERFORMANCE of the parser", DefaultRules(), domain.TierFrontier, domain.RuleFrontierTerm},
		{"frontier term beats cheap term", "Rename the migration table", DefaultRules(), domain.TierFrontier, domain.RuleFrontierTerm},
		{"term inside a longer word does not match", "Speed up the racecar demo", DefaultRules(), domain.TierCheap, domain.RuleShortPrompt},
		{"term split by punctuation matches", "Fix the (typo) in the header", DefaultRules(), domain.TierCheap, domain.RuleCheapTerm},
		{"more than 60 words", words(61), DefaultRules(), domain.TierFrontier, domain.RuleLongPrompt},
		{"long prompt beats cheap term", "typo " + words(60), DefaultRules(), domain.TierFrontier, domain.RuleLongPrompt},
		{"more than 3 paths", "Update a.go b.go c.go d.go", DefaultRules(), domain.TierFrontier, domain.RuleLongPrompt},
		{"3 paths", "Update a.go b.go c.go", DefaultRules(), domain.TierCheap, domain.RuleShortPrompt},
		{"a repeated path counts once", "Update a.go b.go c.go a.go", DefaultRules(), domain.TierCheap, domain.RuleShortPrompt},
		{"60 words", words(60), DefaultRules(), domain.TierFrontier, domain.RuleDefault},
		{"12 words", words(12), DefaultRules(), domain.TierCheap, domain.RuleShortPrompt},
		{"13 words", words(13), DefaultRules(), domain.TierFrontier, domain.RuleDefault},
		{"project cheap term", "Tweak the onboarding copy so it reads better for new users of the app",
			project, domain.TierCheap, domain.RuleCheapTerm},
		{"without the project cheap term", "Tweak the onboarding copy so it reads better for new users of the app",
			DefaultRules(), domain.TierFrontier, domain.RuleDefault},
		{"project frontier term", "Add a billing hook", project, domain.TierFrontier, domain.RuleFrontierTerm},
		{"without the project frontier term", "Add a billing hook", DefaultRules(), domain.TierCheap, domain.RuleShortPrompt},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Classify(c.prompt, c.rules)
			want := Decision{Tier: c.tier, Rule: c.rule, Classifier: domain.ClassifierRules}
			if got != want {
				t.Errorf("Classify(%q) = %+v, want %+v", c.prompt, got, want)
			}
		})
	}
}

func TestDefaultRulesAreCopies(t *testing.T) {
	r := DefaultRules()
	r.CheapTerms[0] = "changed"
	if DefaultRules().CheapTerms[0] == "changed" {
		t.Fatal("DefaultRules shares its slices")
	}
}
