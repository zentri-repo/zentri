// SPDX-License-Identifier: Apache-2.0

package decisions

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/audit"
	"zentri.dev/zentri/server/internal/auth"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/notify"
	"zentri.dev/zentri/server/internal/store"
)

// lockNamespace is the first key of the per-session propose lock ("zdec").
// The second is hashtext of the session ID.
const lockNamespace int32 = 0x7a646563

// proposer is the session that proposes and the person who owns it.
type proposer struct {
	orgID, projectID uuid.UUID
	owner            UserRef
	intentID         *uuid.UUID
}

func (s *Service) proposer(ctx context.Context, sessionID uuid.UUID) (proposer, error) {
	var (
		p     proposer
		ended *time.Time
	)
	err := s.db.QueryRow(ctx, `
		SELECT p.org_id, s.project_id, s.user_id, u.handle, s.intent_id, s.ended_at
		FROM sessions s
		JOIN projects p ON p.id = s.project_id
		JOIN users u ON u.id = s.user_id
		WHERE s.id = $1`, sessionID).Scan(&p.orgID, &p.projectID, &p.owner.ID, &p.owner.Handle, &p.intentID, &ended)
	if errors.Is(err, pgx.ErrNoRows) {
		return proposer{}, apperr.NotFound("session")
	}
	if err != nil {
		return proposer{}, fmt.Errorf("decisions: session: %w", err)
	}
	if ended != nil {
		return proposer{}, apperr.Conflict("session_ended", "the session has ended")
	}
	return p, nil
}

// Propose stores a decision from sessionID. A low-risk decision is accepted
// at once and supersedes its target. A high-risk one stays proposed and asks
// the org's leads, or its admins, for one review, never the proposer. caller
// is the session's principal, already authorized for decisions.propose.
func (s *Service) Propose(ctx context.Context, caller auth.Principal, sessionID uuid.UUID, in Input) (Decision, error) {
	c, err := check(in)
	if err != nil {
		return Decision{}, err
	}
	p, err := s.proposer(ctx, sessionID)
	if err != nil {
		return Decision{}, err
	}

	// The embedding runs before the transaction. A failure only costs
	// semantic search, which falls back to trigrams.
	var vec, model *string
	if v, m, err := s.intents.EmbedText(ctx, c.title+"\n"+c.decision); err != nil {
		s.log.WarnContext(ctx, "decisions: embedding failed; trigram search only", "session_id", sessionID, "err", err)
	} else {
		vec, model = &v, &m
	}

	id := store.NewID()
	var batch *notify.Batch
	err = store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		batch = &notify.Batch{}
		now := s.clock.Now()
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1::int4, hashtext($2::text))`, lockNamespace, sessionID.String()); err != nil {
			return fmt.Errorf("decisions: lock: %w", err)
		}
		var ended bool
		var pending int
		if err := tx.QueryRow(ctx, `
			SELECT s.ended_at IS NOT NULL,
			       (SELECT count(*) FROM decisions WHERE session_id = s.id AND status = 'proposed')
			FROM sessions s WHERE s.id = $1`, sessionID).Scan(&ended, &pending); err != nil {
			return fmt.Errorf("decisions: session: %w", err)
		}
		if ended {
			return apperr.Conflict("session_ended", "the session has ended")
		}

		risk, reasons, supersedesHigh := c.risk, c.reasons, false
		if c.supersedes != nil {
			var (
				project uuid.UUID
				status  domain.DecisionStatus
				r       domain.Risk
			)
			err := tx.QueryRow(ctx, `SELECT project_id, status, risk FROM decisions WHERE id = $1`, *c.supersedes).
				Scan(&project, &status, &r)
			// A decision in another project does not exist for this session.
			if errors.Is(err, pgx.ErrNoRows) || (err == nil && project != p.projectID) {
				return apperr.NotFound("superseded decision")
			}
			if err != nil {
				return fmt.Errorf("decisions: superseded: %w", err)
			}
			// A rejected decision is superseded to clear the merge gate. It
			// keeps its status, so the rejection stays on record.
			if status == domain.DecisionSuperseded {
				return apperr.Unprocessable("supersedes names a superseded decision; supersede the one that replaced it")
			}
			if r == domain.RiskHigh && risk != domain.RiskHigh {
				risk, supersedesHigh = domain.RiskHigh, true
			}
		}
		if risk == domain.RiskHigh && pending >= MaxPendingPerSession {
			return apperr.Conflict("too_many_pending_decisions",
				fmt.Sprintf("the session already has %d decisions waiting for review; wait for a review first", MaxPendingPerSession))
		}

		status, decided := domain.DecisionAccepted, &now
		if risk == domain.RiskHigh {
			status, decided = domain.DecisionProposed, nil
		}
		var why, alternatives *string
		if r := reason(reasons, supersedesHigh); r != "" {
			why = &r
		}
		if c.alternatives != "" {
			alternatives = &c.alternatives
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO decisions (id, org_id, project_id, session_id, intent_id, proposed_by, title, context, decision,
			                       consequences, alternatives, risk, risk_stated, risk_reason, status, supersedes, redacted,
			                       embedding, embedding_model, created_at, decided_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17,
			        $18::text::vector, $19, $20, $21)`,
			id, p.orgID, p.projectID, sessionID, p.intentID, p.owner.ID, c.title, c.context, c.decision,
			c.consequences, alternatives, risk, c.stated, why, status, c.supersedes, len(c.redacted) > 0,
			vec, model, now, decided); err != nil {
			return fmt.Errorf("decisions: insert: %w", err)
		}
		if status == domain.DecisionAccepted && c.supersedes != nil {
			if err := supersede(ctx, tx, *c.supersedes, now); err != nil {
				return err
			}
		}
		if status == domain.DecisionProposed {
			leads, err := notify.Leads(ctx, tx, p.orgID, p.owner.ID)
			if err != nil {
				return err
			}
			for _, u := range leads {
				batch.User(u, domain.NoticeDecisionPending, map[string]any{
					"decision_id": id, "title": c.title, "by": p.owner.Handle, "session_id": sessionID,
					"project_id": p.projectID,
				})
			}
		}
		detail := map[string]any{"session_id": sessionID.String(), "risk": string(risk), "risk_stated": string(c.stated),
			"status": string(status)}
		if c.supersedes != nil {
			detail["supersedes"] = c.supersedes.String()
		}
		if len(c.redacted) > 0 {
			detail["redacted"] = c.redacted
		}
		if _, err := audit.Append(ctx, tx, audit.Entry{At: now, Actor: caller.Actor(), Action: "decision.propose",
			ProjectID: &p.projectID, TargetKind: "decision", TargetID: id.String(), Detail: detail}); err != nil {
			return fmt.Errorf("decisions: audit: %w", err)
		}
		return batch.Commit(ctx, tx, now)
	})
	if err != nil {
		return Decision{}, err
	}
	s.notifier.Send(ctx, batch)
	return s.Get(ctx, id)
}

// supersede marks an accepted or proposed decision superseded. Its guard
// names the states it leaves, so a decision superseded twice moves once.
func supersede(ctx context.Context, tx pgx.Tx, id uuid.UUID, now time.Time) error {
	if _, err := tx.Exec(ctx, `
		UPDATE decisions SET status = 'superseded', decided_at = coalesce(decided_at, $2)
		WHERE id = $1 AND status IN ('accepted', 'proposed')`, id, now); err != nil {
		return fmt.Errorf("decisions: supersede: %w", err)
	}
	return nil
}
