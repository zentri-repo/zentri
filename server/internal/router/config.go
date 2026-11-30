// SPDX-License-Identifier: Apache-2.0

package router

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"zentri.dev/zentri/server/internal/domain"
)

// Bounds on a project's extra terms.
const (
	MaxTerms   = 64
	maxTermLen = 40
)

var (
	modelName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@-]{0,127}$`)
	termRE    = regexp.MustCompile(`^[\p{L}\p{N}]+$`)
)

// ValidModel reports whether name is a model name the router hands to an
// agent's command line (ADR-0011, Decision 1).
func ValidModel(name string) bool { return modelName.MatchString(name) }

// Models are one agent kind's two models.
type Models struct {
	Cheap    string `json:"cheap"`
	Frontier string `json:"frontier"`
}

// For returns the model for a tier.
func (m Models) For(t domain.RouteTier) string {
	if t == domain.TierCheap {
		return m.Cheap
	}
	return m.Frontier
}

// Config is a project's router. The zero value is off.
type Config struct {
	Enabled bool                        `json:"enabled"`
	Models  map[domain.AgentKind]Models `json:"models"`
	// FrontierTerms and CheapTerms are added to DefaultRules.
	FrontierTerms []string `json:"frontier_terms"`
	CheapTerms    []string `json:"cheap_terms"`
	// LLM lets the coordinator's model break rule 5's ties.
	LLM bool `json:"llm"`
}

// Validate checks a config from a lead and returns it with its terms
// lowercased, sorted, and deduplicated, and nil collections made empty.
func (c Config) Validate() (Config, error) {
	models := make(map[domain.AgentKind]Models, len(c.Models))
	for agent, m := range c.Models {
		if !agent.Valid() {
			return Config{}, fmt.Errorf("unknown agent %q: use claude, codex, or opencode", agent)
		}
		if !ValidModel(m.Cheap) || !ValidModel(m.Frontier) {
			return Config{}, fmt.Errorf("agent %s needs a cheap and a frontier model, each matching %s", agent, modelName)
		}
		models[agent] = m
	}
	c.Models = models
	var err error
	if c.FrontierTerms, err = terms("frontier_terms", c.FrontierTerms); err != nil {
		return Config{}, err
	}
	if c.CheapTerms, err = terms("cheap_terms", c.CheapTerms); err != nil {
		return Config{}, err
	}
	return c, nil
}

func terms(field string, in []string) ([]string, error) {
	if len(in) > MaxTerms {
		return nil, fmt.Errorf("%s: at most %d terms", field, MaxTerms)
	}
	out := make([]string, 0, len(in))
	for _, t := range in {
		t = strings.ToLower(t)
		if len(t) > maxTermLen || !termRE.MatchString(t) {
			return nil, fmt.Errorf("%s: %q must be one word of letters and digits, at most %d bytes", field, t, maxTermLen)
		}
		out = append(out, t)
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// Rules returns the defaults with the project's terms added.
func (c Config) Rules() Rules {
	r := DefaultRules()
	r.FrontierTerms = append(r.FrontierTerms, c.FrontierTerms...)
	r.CheapTerms = append(r.CheapTerms, c.CheapTerms...)
	return r
}
