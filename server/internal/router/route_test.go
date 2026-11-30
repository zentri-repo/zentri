// SPDX-License-Identifier: Apache-2.0

package router

import (
	"context"
	"errors"
	"testing"
	"time"

	"zentri.dev/zentri/server/internal/domain"
)

// fakeTiebreaker answers from a function and counts its calls.
type fakeTiebreaker struct {
	calls  int
	answer func(ctx context.Context) (string, error)
}

func (f *fakeTiebreaker) Tier(ctx context.Context, _ string) (string, error) {
	f.calls++
	return f.answer(ctx)
}

func answers(s string, err error) *fakeTiebreaker {
	return &fakeTiebreaker{answer: func(context.Context) (string, error) { return s, err }}
}

const (
	cheapPrompt    = "Fix the typo in README.md"
	frontierPrompt = "Redesign the session token refresh to remove the race between concurrent refreshes"
	// tiePrompt reaches rule 5.
	tiePrompt = "Add a retry with backoff to the webhook sender so that a slow receiver does not drop events"
)

var claude = Models{Cheap: "claude-haiku-4-5", Frontier: "claude-opus-4-1"}

func enabled(llm bool) Config {
	return Config{Enabled: true, LLM: llm, Models: map[domain.AgentKind]Models{domain.AgentClaude: claude}}
}

var apiKey = Request{Agent: domain.AgentClaude, Auth: domain.AuthAPIKey}

func TestDecide(t *testing.T) {
	cases := []struct {
		name   string
		cfg    Config
		req    Request
		prompt string
		want   Route
	}{
		{"disabled", Config{Models: enabled(false).Models}, apiKey, cheapPrompt,
			Route{Agent: domain.AgentClaude, Auth: domain.AuthAPIKey, Skipped: domain.SkipDisabled}},
		{"no prompt", enabled(false), apiKey, "",
			Route{Agent: domain.AgentClaude, Auth: domain.AuthAPIKey, Skipped: domain.SkipNoPrompt}},
		{"cheap", enabled(false), apiKey, cheapPrompt, Route{Agent: domain.AgentClaude, Auth: domain.AuthAPIKey,
			Tier: domain.TierCheap, Model: claude.Cheap, Rule: domain.RuleCheapTerm, Classifier: domain.ClassifierRules}},
		{"frontier", enabled(false), apiKey, frontierPrompt, Route{Agent: domain.AgentClaude, Auth: domain.AuthAPIKey,
			Tier: domain.TierFrontier, Model: claude.Frontier, Rule: domain.RuleFrontierTerm, Classifier: domain.ClassifierRules}},
		{"subscription", enabled(false), Request{Agent: domain.AgentClaude, Auth: domain.AuthSubscription}, cheapPrompt,
			Route{Agent: domain.AgentClaude, Auth: domain.AuthSubscription, Tier: domain.TierCheap,
				Rule: domain.RuleCheapTerm, Classifier: domain.ClassifierRules, Skipped: domain.SkipSubscription}},
		{"no model for the agent", enabled(false), Request{Agent: domain.AgentCodex, Auth: domain.AuthAPIKey}, cheapPrompt,
			Route{Agent: domain.AgentCodex, Auth: domain.AuthAPIKey, Tier: domain.TierCheap,
				Rule: domain.RuleCheapTerm, Classifier: domain.ClassifierRules, Skipped: domain.SkipNoModel}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tb := answers("cheap", nil)
			if got := decide(context.Background(), c.cfg, c.req, c.prompt, tb, time.Second); got != c.want {
				t.Errorf("got %+v, want %+v", got, c.want)
			}
			if tb.calls != 0 {
				t.Errorf("the model was asked %d times without llm on", tb.calls)
			}
		})
	}
}

func TestDecideTiebreak(t *testing.T) {
	blocks := &fakeTiebreaker{answer: func(ctx context.Context) (string, error) {
		<-ctx.Done()
		return "cheap", nil
	}}
	cases := []struct {
		name       string
		tb         *fakeTiebreaker
		tier       domain.RouteTier
		classifier domain.RouteClassifier
	}{
		{"cheap", answers("cheap", nil), domain.TierCheap, domain.ClassifierLLM},
		{"frontier", answers("frontier", nil), domain.TierFrontier, domain.ClassifierLLM},
		{"garbage", answers("Cheap!", nil), domain.TierFrontier, domain.ClassifierRules},
		{"error", answers("cheap", errors.New("boom")), domain.TierFrontier, domain.ClassifierRules},
		{"timeout", blocks, domain.TierFrontier, domain.ClassifierRules},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			start := time.Now()
			got := decide(context.Background(), enabled(true), apiKey, tiePrompt, c.tb, 50*time.Millisecond)
			if time.Since(start) > 2*time.Second {
				t.Fatal("the tiebreak outlived its timeout")
			}
			if c.tb.calls != 1 {
				t.Fatalf("model asked %d times, want 1", c.tb.calls)
			}
			want := Route{Agent: domain.AgentClaude, Auth: domain.AuthAPIKey, Tier: c.tier, Model: claude.For(c.tier),
				Rule: domain.RuleDefault, Classifier: c.classifier}
			if got != want {
				t.Errorf("got %+v, want %+v", got, want)
			}
		})
	}
}

func TestTiebreakOnlyWhenItCanMatter(t *testing.T) {
	cases := map[string]struct {
		cfg    Config
		req    Request
		prompt string
	}{
		"a rule other than 5 fired": {enabled(true), apiKey, cheapPrompt},
		"llm off":                   {enabled(false), apiKey, tiePrompt},
		"subscription":              {enabled(true), Request{Agent: domain.AgentClaude, Auth: domain.AuthSubscription}, tiePrompt},
		"no model for the agent":    {enabled(true), Request{Agent: domain.AgentCodex, Auth: domain.AuthAPIKey}, tiePrompt},
	}
	for name, c := range cases {
		tb := answers("cheap", nil)
		decide(context.Background(), c.cfg, c.req, c.prompt, tb, time.Second)
		if tb.calls != 0 {
			t.Errorf("%s: the model was asked", name)
		}
	}
}

func TestRequestValidate(t *testing.T) {
	r, err := Request{Agent: domain.AgentCodex}.Validate()
	if err != nil || r.Auth != domain.AuthSubscription {
		t.Errorf("missing auth = %+v, %v; want subscription", r, err)
	}
	for _, bad := range []Request{{Agent: "cursor"}, {Agent: domain.AgentClaude, Auth: "oauth"}} {
		if _, err := bad.Validate(); err == nil {
			t.Errorf("Validate accepted %+v", bad)
		}
	}
}
