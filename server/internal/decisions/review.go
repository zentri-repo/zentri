// SPDX-License-Identifier: Apache-2.0

package decisions

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/audit"
	"zentri.dev/zentri/server/internal/auth"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/notify"
	"zentri.dev/zentri/server/internal/store"
)

// Review records a person's verdict on a proposed decision. An approval
// accepts it and supersedes its target. A rejection closes it. The proposing
// session and its owner both hear the verdict. caller is a person, already
// authorized for decisions.review against the decision's proposer. Review
// refuses the proposer again, and so does the decision_reviews table.
func (s *Service) Review(ctx context.Context, caller auth.Principal, id uuid.UUID, in ReviewInput) (Decision, error) {
	if !caller.Human() {
		return Decision{}, apperr.Forbidden()
	}
	verdict, comment, redacted, err := checkReview(in)
	if err != nil {
		return Decision{}, err
	}
	status := domain.DecisionAccepted
	if verdict == domain.VerdictRejected {
		status = domain.DecisionRejected
	}
	var batch *notify.Batch
	err = store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		batch = &notify.Batch{}
		now := s.clock.Now()
		var (
			sessionID, projectID, proposedBy uuid.UUID
			title                            string
			supersedes                       *uuid.UUID
		)
		err := tx.QueryRow(ctx, `
			UPDATE decisions SET status = $2, decided_at = $3
			WHERE id = $1 AND status = 'proposed' AND proposed_by <> $4
			RETURNING session_id, project_id, proposed_by, title, supersedes`, id, status, now, caller.UserID).
			Scan(&sessionID, &projectID, &proposedBy, &title, &supersedes)
		if errors.Is(err, pgx.ErrNoRows) {
			d, gerr := get(ctx, tx, id)
			switch {
			case gerr != nil:
				return gerr
			case d.ProposedBy.ID == caller.UserID:
				return apperr.Forbidden()
			default:
				return apperr.Conflict("decision_not_proposed", fmt.Sprintf("the decision is %s, not proposed", d.Status))
			}
		}
		if err != nil {
			return fmt.Errorf("decisions: review: %w", err)
		}
		var c *string
		if comment != "" {
			c = &comment
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO decision_reviews (id, decision_id, proposed_by, reviewer_id, verdict, comment, redacted, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
			store.NewID(), id, proposedBy, caller.UserID, verdict, c, len(redacted) > 0, now); err != nil {
			return fmt.Errorf("decisions: review insert: %w", err)
		}
		if status == domain.DecisionAccepted && supersedes != nil {
			if err := supersede(ctx, tx, *supersedes, now); err != nil {
				return err
			}
		}
		payload := map[string]any{"decision_id": id, "title": title, "verdict": verdict, "by": caller.Handle}
		batch.Session(sessionID, domain.NoticeDecisionDecided, "", payload)
		batch.User(proposedBy, domain.NoticeDecisionDecided, payload)
		detail := map[string]any{"session_id": sessionID.String(), "verdict": string(verdict),
			"proposed_by": proposedBy.String()}
		if len(redacted) > 0 {
			detail["redacted"] = redacted
		}
		if _, err := audit.Append(ctx, tx, audit.Entry{At: now, Actor: caller.Actor(), Action: "decision.review",
			ProjectID: &projectID, TargetKind: "decision", TargetID: id.String(), Detail: detail}); err != nil {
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

// Proposer returns who owns the session that proposed a decision, for the
// review authorization. It is 404 when the decision does not exist.
func (s *Service) Proposer(ctx context.Context, id uuid.UUID) (uuid.UUID, error) {
	var by uuid.UUID
	err := s.db.QueryRow(ctx, `SELECT proposed_by FROM decisions WHERE id = $1`, id).Scan(&by)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, apperr.NotFound("decision")
	}
	if err != nil {
		return uuid.Nil, fmt.Errorf("decisions: proposer: %w", err)
	}
	return by, nil
}
