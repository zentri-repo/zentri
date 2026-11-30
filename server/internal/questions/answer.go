// SPDX-License-Identifier: Apache-2.0

package questions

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

// Answer records a person's answer to an open question and tells the asking
// session. caller is already authorized for questions.answer against the
// question's floor. A closed question gets 409 question_closed.
func (s *Service) Answer(ctx context.Context, caller auth.Principal, id uuid.UUID, in AnswerInput) (Question, error) {
	if !caller.Human() || caller.UserID == uuid.Nil {
		return Question{}, apperr.Forbidden()
	}
	var batch *notify.Batch
	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		batch = &notify.Batch{}
		now := s.clock.Now()
		var (
			options   []string
			sessionID uuid.UUID
			projectID uuid.UUID
		)
		// The guarded UPDATE is the one-answer rule: a second answer, or an
		// answer after expiry, changes no row.
		err := tx.QueryRow(ctx, `
			UPDATE questions SET status = 'answered', closed_at = $2
			WHERE id = $1 AND status = 'open'
			RETURNING options, session_id, project_id`, id, now).Scan(&options, &sessionID, &projectID)
		if errors.Is(err, pgx.ErrNoRows) {
			if _, err := get(ctx, tx, id); err != nil {
				return err
			}
			return apperr.Conflict("question_closed", "the question is already answered or expired")
		}
		if err != nil {
			return fmt.Errorf("questions: close: %w", err)
		}
		text, option, redacted, err := checkAnswer(in, options)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO answers (id, question_id, source, answered_by, option_index, text, redacted, created_at)
			VALUES ($1, $2, 'human', $3, $4, $5, $6, $7)`,
			store.NewID(), id, caller.UserID, option, text, len(redacted) > 0, now); err != nil {
			return fmt.Errorf("questions: insert answer: %w", err)
		}
		batch.Session(sessionID, domain.NoticeQuestionAnswered, "", map[string]any{
			"question_id": id, "answer": text, "by": caller.Handle, "source": domain.AnswerHuman,
		})
		detail := map[string]any{"session_id": sessionID.String()}
		if option != nil {
			detail["option"] = *option
		}
		if len(redacted) > 0 {
			detail["redacted"] = redacted
		}
		if _, err := audit.Append(ctx, tx, audit.Entry{At: now, Actor: caller.Actor(), Action: "question.answer",
			ProjectID: &projectID, TargetKind: "question", TargetID: id.String(), Detail: detail}); err != nil {
			return fmt.Errorf("questions: audit: %w", err)
		}
		return batch.Commit(ctx, tx, now)
	})
	if err != nil {
		return Question{}, err
	}
	s.notifier.Send(ctx, batch)
	return s.Get(ctx, id)
}
