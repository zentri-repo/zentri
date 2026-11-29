// SPDX-License-Identifier: Apache-2.0

package plans

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/overlap"
	"zentri.dev/zentri/server/internal/store"
)

// Summary check outcomes.
const (
	// SummaryCheckDone means the summary was embedded and compared with the
	// other sessions' plans.
	SummaryCheckDone = "done"
	// SummaryCheckSkipped means the embedder failed or timed out, so the
	// plan has no embedding and no summary overlaps.
	SummaryCheckSkipped = "skipped"
)

// SubmitResult is a stored plan and how it overlaps other sessions' work.
type SubmitResult struct {
	PlanID       uuid.UUID             `json:"plan_id"`
	CreatedAt    time.Time             `json:"created_at"`
	Redacted     bool                  `json:"redacted"`
	SummaryCheck string                `json:"summary_check"`
	Overlaps     []overlap.PlanOverlap `json:"overlaps"`
}

// Submit stores a session's new plan, which becomes its current plan, and
// matches it against the other active sessions' live claims, current plans,
// and symbols. Each other session it overlaps gets one overlap_plan notice;
// the submitter learns from the result. A plan never claims files.
func (s *Service) Submit(ctx context.Context, sessionID uuid.UUID, in PlanInput) (SubmitResult, error) {
	snd, err := s.sender(ctx, sessionID)
	if err != nil {
		return SubmitResult{}, err
	}
	p, err := checkPlan(in, snd.pathOptions())
	if err != nil {
		return SubmitResult{}, err
	}
	if ok, _ := s.plans.Allow(sessionID.String()); !ok {
		return SubmitResult{}, apperr.TooMany("plan_rate_limited", "at most 30 plans a minute per session")
	}
	th, err := s.intents.Thresholds(ctx, snd.projectID)
	if err != nil {
		return SubmitResult{}, err
	}
	// The embedder is a network call, so it runs before the transaction.
	res := SubmitResult{Redacted: len(p.redacted) > 0, SummaryCheck: SummaryCheckDone}
	var vec, model *string
	if v, m, err := s.intents.EmbedText(ctx, p.summary); err != nil {
		s.log.WarnContext(ctx, "plans: summary embedding failed; summary overlaps skipped",
			"session_id", sessionID, "err", err)
		res.SummaryCheck = SummaryCheckSkipped
	} else {
		vec, model = &v, &m
	}
	steps, err := json.Marshal(p.steps)
	if err != nil {
		return SubmitResult{}, fmt.Errorf("plans: steps: %w", err)
	}
	syms, err := json.Marshal(p.symbols)
	if err != nil {
		return SubmitResult{}, fmt.Errorf("plans: symbols: %w", err)
	}

	err = store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		now := s.clock.Now()
		id := store.NewID()
		if err := stillLive(ctx, tx, sessionID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO plans (id, session_id, project_id, summary, steps, files, symbols, embedding, embedding_model,
			                   redacted, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8::text::vector, $9, $10, $11)`,
			id, sessionID, snd.projectID, p.summary, steps, p.files, syms, vec, model, res.Redacted, now); err != nil {
			return fmt.Errorf("plans: insert plan: %w", err)
		}
		cl, err := claims(ctx, tx, snd.projectID, sessionID, p.files, now)
		if err != nil {
			return err
		}
		others, err := otherPlans(ctx, tx, snd.projectID, sessionID, vec, deref(model))
		if err != nil {
			return err
		}
		subject := p.subject()
		cands, err := candidates(ctx, tx, snd.projectID, sessionID, subject.Symbols)
		if err != nil {
			return err
		}
		overlaps := overlap.Plan(subject, cl, others, cands, th.Effective.PartialCosine)
		if err := notifyPlan(ctx, tx, now, snd, id, p.summary, overlaps); err != nil {
			return err
		}
		if err := snd.auditRedaction(ctx, tx, now, "plan.redacted", "plan", id, p.redacted); err != nil {
			return err
		}
		res.PlanID, res.CreatedAt, res.Overlaps = id, now, overlaps
		return nil
	})
	if err != nil {
		return SubmitResult{}, err
	}
	return res, nil
}

// stillLive fails when the session ended after its sender row was read.
func stillLive(ctx context.Context, tx pgx.Tx, sessionID uuid.UUID) error {
	var ended bool
	err := tx.QueryRow(ctx, `SELECT ended_at IS NOT NULL FROM sessions WHERE id = $1`, sessionID).Scan(&ended)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return apperr.NotFound("session")
	case err != nil:
		return fmt.Errorf("plans: session: %w", err)
	case ended:
		return apperr.Conflict("session_ended", "the session has ended")
	}
	return nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// Plan is a session's current plan.
type Plan struct {
	ID        uuid.UUID `json:"plan_id"`
	Summary   string    `json:"summary"`
	Steps     []string  `json:"steps"`
	Files     []string  `json:"files"`
	CreatedAt time.Time `json:"created_at"`
}

// Current returns a session's current plan, or nil when it has none.
func (s *Service) Current(ctx context.Context, sessionID uuid.UUID) (*Plan, error) {
	var p Plan
	var steps []byte
	err := s.db.QueryRow(ctx, `
		SELECT id, summary, steps, files, created_at FROM plans
		WHERE session_id = $1 ORDER BY created_at DESC, id DESC LIMIT 1`, sessionID).
		Scan(&p.ID, &p.Summary, &steps, &p.Files, &p.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("plans: current plan: %w", err)
	}
	if err := json.Unmarshal(steps, &p.Steps); err != nil {
		return nil, fmt.Errorf("plans: current plan steps: %w", err)
	}
	return &p, nil
}
