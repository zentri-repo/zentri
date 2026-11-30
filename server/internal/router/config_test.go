// SPDX-License-Identifier: Apache-2.0

package router

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"zentri.dev/zentri/server/internal/domain"
)

func TestConfigValidate(t *testing.T) {
	ok := Models{Cheap: "claude-haiku-4-5", Frontier: "claude-opus-4-1"}
	got, err := Config{
		Enabled:       true,
		Models:        map[domain.AgentKind]Models{domain.AgentClaude: ok, domain.AgentOpenCode: {Cheap: "openai/gpt-5-mini", Frontier: "anthropic/claude-opus-4-1@2025"}},
		FrontierTerms: []string{"Billing", "billing", "Ünicode"},
	}.Validate()
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"billing", "ünicode"}; !reflect.DeepEqual(got.FrontierTerms, want) {
		t.Errorf("FrontierTerms = %q, want %q", got.FrontierTerms, want)
	}
	if got.CheapTerms == nil {
		t.Error("CheapTerms is nil, want empty")
	}

	bad := map[string]Config{
		"unknown agent":     {Models: map[domain.AgentKind]Models{"cursor": ok}},
		"missing frontier":  {Models: map[domain.AgentKind]Models{domain.AgentCodex: {Cheap: "gpt-5-mini"}}},
		"model with space":  {Models: map[domain.AgentKind]Models{domain.AgentCodex: {Cheap: "gpt 5", Frontier: "gpt-5"}}},
		"model like a flag": {Models: map[domain.AgentKind]Models{domain.AgentCodex: {Cheap: "-c", Frontier: "gpt-5"}}},
		"shell in model":    {Models: map[domain.AgentKind]Models{domain.AgentCodex: {Cheap: "$(id)", Frontier: "gpt-5"}}},
		"model too long":    {Models: map[domain.AgentKind]Models{domain.AgentCodex: {Cheap: strings.Repeat("m", 129), Frontier: "gpt-5"}}},
		"two-word term":     {CheapTerms: []string{"two words"}},
		"hyphenated term":   {CheapTerms: []string{"a-b"}},
		"empty term":        {CheapTerms: []string{""}},
		"term too long":     {FrontierTerms: []string{strings.Repeat("t", 41)}},
		"too many terms":    {FrontierTerms: strings.Fields(strings.Repeat("t ", MaxTerms+1))},
	}
	for name, c := range bad {
		if _, err := c.Validate(); err == nil {
			t.Errorf("%s: Validate accepted %+v", name, c)
		}
	}
}

func TestConfigValidateMarshalsEmptyLists(t *testing.T) {
	c, err := Config{}.Validate()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(c)
	if want := `{"enabled":false,"models":{},"frontier_terms":[],"cheap_terms":[],"llm":false}`; string(b) != want {
		t.Errorf("got %s, want %s", b, want)
	}
}
