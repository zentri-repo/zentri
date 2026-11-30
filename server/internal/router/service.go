// SPDX-License-Identifier: Apache-2.0

package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/audit"
	"zentri.dev/zentri/server/internal/auth"
	"zentri.dev/zentri/server/internal/clock"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/store"
)

// Service reads and writes project routers and decides routes.
type Service struct {
	db      store.DB
	clock   clock.Clock
	llm     Tiebreaker
	timeout time.Duration
}

// NewService returns a router service. llm may be nil, and then no project
// gets a tiebreak.
func NewService(db store.DB, c clock.Clock, llm Tiebreaker) *Service {
	return &Service{db: db, clock: c, llm: llm, timeout: LLMTimeout}
}

// View is a project's router as a reader sees it.
type View struct {
	Config
	// Defaults are the terms every project has before its own.
	Defaults Rules `json:"defaults"`
	// LLMAvailable is whether the coordinator has a model for the tiebreak.
	LLMAvailable bool       `json:"llm_available"`
	UpdatedAt    *time.Time `json:"updated_at"`
}

func (s *Service) config(ctx context.Context, q store.Querier, projectID uuid.UUID) (View, error) {
	v := View{Defaults: DefaultRules(), LLMAvailable: s.llm != nil}
	var (
		enabled bool
		raw     []byte
		at      time.Time
	)
	err := q.QueryRow(ctx, `SELECT enabled, config, updated_at FROM project_routers WHERE project_id = $1`, projectID).
		Scan(&enabled, &raw, &at)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		v.Config = Config{Models: map[domain.AgentKind]Models{}, FrontierTerms: []string{}, CheapTerms: []string{}}
		return v, nil
	case err != nil:
		return View{}, fmt.Errorf("router: config: %w", err)
	}
	if err := json.Unmarshal(raw, &v.Config); err != nil {
		return View{}, fmt.Errorf("router: stored config: %w", err)
	}
	// The column is the switch, so a query can find enabled projects.
	v.Enabled = enabled
	v.UpdatedAt = &at
	return v, nil
}

// Config returns a project's router. A project that never set one is off.
func (s *Service) Config(ctx context.Context, projectID uuid.UUID) (View, error) {
	return s.config(ctx, s.db, projectID)
}

// SetConfig replaces a project's router.
func (s *Service) SetConfig(ctx context.Context, caller auth.Principal, projectID uuid.UUID, c Config) (View, error) {
	c, err := c.Validate()
	if err != nil {
		return View{}, apperr.Invalid(err.Error())
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return View{}, fmt.Errorf("router: encode config: %w", err)
	}
	var out View
	err = store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		now := s.clock.Now()
		if _, err := tx.Exec(ctx, `
			INSERT INTO project_routers (project_id, enabled, config, updated_at, updated_by)
			VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (project_id) DO UPDATE SET enabled = $2, config = $3, updated_at = $4, updated_by = $5`,
			projectID, c.Enabled, raw, now, caller.UserID); err != nil {
			return fmt.Errorf("router: set config: %w", err)
		}
		var err error
		if out, err = s.config(ctx, tx, projectID); err != nil {
			return err
		}
		agents := make([]string, 0, len(c.Models))
		for a := range c.Models {
			agents = append(agents, string(a))
		}
		slices.Sort(agents)
		var l audit.Log
		l.Add(audit.Entry{At: now, Actor: caller.Actor(), Action: "router.update", ProjectID: &projectID,
			TargetKind: "project", TargetID: projectID.String(), Detail: map[string]any{
				"enabled": c.Enabled, "llm": c.LLM, "agents": agents,
				"frontier_terms": c.FrontierTerms, "cheap_terms": c.CheapTerms,
			}})
		return l.Flush(ctx, tx)
	})
	return out, err
}

// Decide routes a session from its prompt. It reads the project's router
// and may call the model, so it runs before the transaction that records
// the route (ADR-0006). An empty prompt means the coordinator has none.
func (s *Service) Decide(ctx context.Context, projectID uuid.UUID, req Request, prompt string) (Route, error) {
	v, err := s.Config(ctx, projectID)
	if err != nil {
		return Route{}, err
	}
	return decide(ctx, v.Config, req, prompt, s.llm, s.timeout), nil
}
