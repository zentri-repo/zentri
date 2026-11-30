// SPDX-License-Identifier: Apache-2.0

package router

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/server/internal/domain"
)

// LLMTimeout bounds the tiebreak (ADR-0011, Decision 4).
const LLMTimeout = 3 * time.Second

// Request is what a client declares about the session it will start.
// Zentri never reads a credential to check Auth.
type Request struct {
	Agent domain.AgentKind `json:"agent"`
	// Auth is empty for subscription.
	Auth domain.AgentAuth `json:"auth"`
}

// Validate fills in the default and checks the kinds.
func (r Request) Validate() (Request, error) {
	if r.Auth == "" {
		r.Auth = domain.AuthSubscription
	}
	switch {
	case !r.Agent.Valid():
		return Request{}, fmt.Errorf("route.agent must be claude, codex, or opencode")
	case !r.Auth.Valid():
		return Request{}, fmt.Errorf("route.auth must be api_key or subscription")
	}
	return r, nil
}

// Route is the router's answer for one session. Model is set exactly when
// Skipped is empty, and Tier, Rule, and Classifier are empty only when
// Skipped is disabled or no_prompt.
type Route struct {
	Agent      domain.AgentKind       `json:"agent"`
	Auth       domain.AgentAuth       `json:"auth"`
	Tier       domain.RouteTier       `json:"tier,omitempty"`
	Model      string                 `json:"model,omitempty"`
	Rule       domain.RouteRule       `json:"rule,omitempty"`
	Classifier domain.RouteClassifier `json:"classifier,omitempty"`
	Skipped    domain.RouteSkip       `json:"skipped,omitempty"`
}

// Tiebreaker answers "cheap" or "frontier" for a prompt. The coordinator's
// LLM client is one.
type Tiebreaker interface {
	Tier(ctx context.Context, prompt string) (string, error)
}

// decide is the whole decision for a loaded config. An empty prompt means
// the coordinator has none to read. The model is asked only on rule 5, only
// when the project allows it, and only when the route will apply a model,
// so a prompt leaves for the model only when the answer can matter.
func decide(ctx context.Context, cfg Config, req Request, prompt string, tb Tiebreaker, timeout time.Duration) Route {
	r := Route{Agent: req.Agent, Auth: req.Auth}
	if !cfg.Enabled {
		r.Skipped = domain.SkipDisabled
		return r
	}
	if prompt == "" {
		r.Skipped = domain.SkipNoPrompt
		return r
	}
	models, haveModels := cfg.Models[req.Agent]
	apply := req.Auth == domain.AuthAPIKey && haveModels
	d := Classify(prompt, cfg.Rules())
	if apply && d.Rule == domain.RuleDefault && cfg.LLM && tb != nil {
		d = tiebreak(ctx, tb, prompt, d, timeout)
	}
	r.Tier, r.Rule, r.Classifier = d.Tier, d.Rule, d.Classifier
	switch {
	case req.Auth != domain.AuthAPIKey:
		r.Skipped = domain.SkipSubscription
	case !haveModels:
		r.Skipped = domain.SkipNoModel
	default:
		r.Model = models.For(d.Tier)
	}
	return r
}

// tiebreak keeps d unless the model answers cleanly in time.
func tiebreak(ctx context.Context, tb Tiebreaker, prompt string, d Decision, timeout time.Duration) Decision {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	answer, err := tb.Tier(ctx, prompt)
	if err != nil || ctx.Err() != nil {
		return d
	}
	switch t := domain.RouteTier(answer); t {
	case domain.TierCheap, domain.TierFrontier:
		d.Tier, d.Classifier = t, domain.ClassifierLLM
	}
	return d
}

// Record stores a route in the caller's transaction, the one that created
// the session. A disabled route records nothing.
func Record(ctx context.Context, tx pgx.Tx, sessionID, projectID uuid.UUID, at time.Time, r Route) error {
	if r.Skipped == domain.SkipDisabled {
		return nil
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO session_routes (session_id, project_id, agent, auth, tier, model, rule, classifier, skipped, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		sessionID, projectID, r.Agent, r.Auth, null(r.Tier), null(r.Model), null(r.Rule), null(r.Classifier),
		null(r.Skipped), at); err != nil {
		return fmt.Errorf("router: record route: %w", err)
	}
	return nil
}

// null maps an empty enum or name to SQL NULL.
func null[T ~string](v T) *string {
	if v == "" {
		return nil
	}
	s := string(v)
	return &s
}
