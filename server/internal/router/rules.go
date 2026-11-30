// SPDX-License-Identifier: Apache-2.0

package router

import (
	"slices"
	"strings"
	"unicode"

	"zentri.dev/zentri/pkg/paths"
	"zentri.dev/zentri/server/internal/domain"
)

// Prompt sizes the rules use (ADR-0011, Decision 3).
const (
	longWords  = 60
	longPaths  = 3
	shortWords = 12
)

// Rules are the terms Classify matches. Each term is one lowercase run of
// letters and digits, and it matches a whole word in any case.
type Rules struct {
	FrontierTerms []string `json:"frontier_terms"`
	CheapTerms    []string `json:"cheap_terms"`
}

var defaultRules = Rules{
	FrontierTerms: strings.Fields(`architecture architectural concurrency concurrent migration migrations
		security race races refactor refactoring performance design redesign`),
	CheapTerms: strings.Fields(`typo typos rename renames bump bumps docs comment comments lint
		format formatting changelog`),
}

// DefaultRules returns the terms every project starts with.
func DefaultRules() Rules {
	return Rules{FrontierTerms: slices.Clone(defaultRules.FrontierTerms), CheapTerms: slices.Clone(defaultRules.CheapTerms)}
}

// Decision is how Classify, or the model after it, sorted a prompt.
type Decision struct {
	Tier       domain.RouteTier
	Rule       domain.RouteRule
	Classifier domain.RouteClassifier
}

// facts are what the rules read from a prompt.
type facts struct {
	words int
	paths int
	terms map[string]bool
}

func (f facts) any(terms []string) bool {
	return slices.ContainsFunc(terms, func(t string) bool { return f.terms[t] })
}

// table is ADR-0011's rule order. The first rule that matches wins, and the
// last always matches.
var table = []struct {
	rule  domain.RouteRule
	tier  domain.RouteTier
	match func(facts, Rules) bool
}{
	{domain.RuleFrontierTerm, domain.TierFrontier, func(f facts, r Rules) bool { return f.any(r.FrontierTerms) }},
	{domain.RuleLongPrompt, domain.TierFrontier, func(f facts, _ Rules) bool { return f.words > longWords || f.paths > longPaths }},
	{domain.RuleCheapTerm, domain.TierCheap, func(f facts, r Rules) bool { return f.any(r.CheapTerms) }},
	{domain.RuleShortPrompt, domain.TierCheap, func(f facts, _ Rules) bool { return f.words <= shortWords }},
	{domain.RuleDefault, domain.TierFrontier, func(facts, Rules) bool { return true }},
}

// Classify sorts a prompt by the rules alone. It is pure.
func Classify(prompt string, rules Rules) Decision {
	f := read(prompt)
	for _, r := range table {
		if r.match(f, rules) {
			return Decision{Tier: r.tier, Rule: r.rule, Classifier: domain.ClassifierRules}
		}
	}
	panic("router: the last rule always matches")
}

func read(prompt string) facts {
	f := facts{terms: map[string]bool{}}
	found := map[string]bool{}
	for _, tok := range strings.Fields(prompt) {
		f.words++
		if p, ok := paths.Token(tok); ok && !found[p] {
			found[p] = true
			f.paths++
		}
	}
	for _, w := range strings.FieldsFunc(strings.ToLower(prompt), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	}) {
		f.terms[w] = true
	}
	return f
}
