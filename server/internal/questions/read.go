// SPDX-License-Identifier: Apache-2.0

package questions

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/store"
)

const selectQuestion = `
	SELECT q.id, q.org_id, q.project_id, q.session_id, q.intent_id, q.kind, q.status, q.blocking, q.text,
	       COALESCE(q.context, ''), q.options, q.phrased_text, q.phrased_for, q.phrased_by, q.redacted,
	       q.asked_by, ua.handle, q.recipient_id, ur.handle, q.answer_floor,
	       q.created_at, q.remind_at, q.escalate_at, q.expire_at, q.closed_at,
	       a.id, a.source, a.answered_by, ub.handle, a.option_index, a.text, a.redacted, a.reused_from, ra.question_id,
	       a.similarity, a.created_at
	FROM questions q
	JOIN users ua ON ua.id = q.asked_by
	JOIN users ur ON ur.id = q.recipient_id
	LEFT JOIN answers a ON a.question_id = q.id
	LEFT JOIN users ub ON ub.id = a.answered_by
	LEFT JOIN answers ra ON ra.id = a.reused_from`

func scanQuestion(row pgx.Row) (Question, error) {
	var (
		q        Question
		aID      *uuid.UUID
		source   *string
		byID     *uuid.UUID
		byHandle *string
		option   *int
		aText    *string
		aRedact  *bool
		fromA    *uuid.UUID
		fromQ    *uuid.UUID
		sim      *float64
		aAt      *time.Time
	)
	err := row.Scan(&q.ID, &q.OrgID, &q.ProjectID, &q.SessionID, &q.IntentID, &q.Kind, &q.Status, &q.Blocking, &q.Text,
		&q.Context, &q.Options, &q.PhrasedText, &q.PhrasedFor, &q.PhrasedBy, &q.Redacted,
		&q.AskedBy.ID, &q.AskedBy.Handle, &q.Recipient.ID, &q.Recipient.Handle, &q.AnswerFloor,
		&q.CreatedAt, &q.RemindAt, &q.EscalateAt, &q.ExpireAt, &q.ClosedAt,
		&aID, &source, &byID, &byHandle, &option, &aText, &aRedact, &fromA, &fromQ, &sim, &aAt)
	if err != nil {
		return Question{}, err
	}
	if q.Options == nil {
		q.Options = []string{}
	}
	if aID != nil {
		a := &Answer{ID: *aID, Source: domain.AnswerSource(*source), Option: option, Text: *aText, Redacted: *aRedact,
			CreatedAt: *aAt}
		if byID != nil {
			a.AnsweredBy = &UserRef{ID: *byID, Handle: *byHandle}
		}
		if fromA != nil && fromQ != nil && sim != nil {
			a.ReusedFrom = &ReusedFrom{AnswerID: *fromA, QuestionID: *fromQ, Similarity: *sim}
		}
		q.Answer = a
	}
	return q, nil
}

// Get returns one question with its answer. The caller authorizes against
// the result's OrgID, ProjectID, SessionID, and AnswerFloor.
func (s *Service) Get(ctx context.Context, id uuid.UUID) (Question, error) {
	return get(ctx, s.db, id)
}

func get(ctx context.Context, q store.Querier, id uuid.UUID) (Question, error) {
	out, err := scanQuestion(q.QueryRow(ctx, selectQuestion+` WHERE q.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Question{}, apperr.NotFound("question")
	}
	if err != nil {
		return Question{}, fmt.Errorf("questions: get: %w", err)
	}
	return out, nil
}

// ListQuery filters a project's questions.
type ListQuery struct {
	// Statuses keeps questions in any of these states. Empty means open.
	Statuses []domain.QuestionStatus
	// AnswerableBy, when set, keeps questions whose floor this role meets.
	AnswerableBy domain.Role
	// RecipientID, when set, keeps questions routed to this user.
	RecipientID uuid.UUID
	// Limit is 1 to MaxListLimit. Zero means DefaultListLimit.
	Limit int
}

// List returns a project's questions, newest first.
func (s *Service) List(ctx context.Context, projectID uuid.UUID, lq ListQuery) ([]Question, error) {
	if lq.Limit == 0 {
		lq.Limit = DefaultListLimit
	}
	if lq.Limit < 1 || lq.Limit > MaxListLimit {
		return nil, apperr.Invalid(fmt.Sprintf("limit must be 1 to %d", MaxListLimit))
	}
	statuses := []string{string(domain.QuestionOpen)}
	if len(lq.Statuses) > 0 {
		statuses = statuses[:0]
		for _, st := range lq.Statuses {
			if !st.Valid() {
				return nil, apperr.Invalid("status must be open, answered, or expired")
			}
			statuses = append(statuses, string(st))
		}
	}
	var floors []string
	if lq.AnswerableBy != "" {
		floors = []string{}
		for _, r := range domain.Roles {
			if lq.AnswerableBy.AtLeast(r) {
				floors = append(floors, string(r))
			}
		}
	}
	var recipient *uuid.UUID
	if lq.RecipientID != uuid.Nil {
		recipient = &lq.RecipientID
	}
	rows, err := s.db.Query(ctx, selectQuestion+`
		WHERE q.project_id = $1 AND q.status = ANY($2)
		  AND ($3::text[] IS NULL OR q.answer_floor = ANY($3))
		  AND ($4::uuid IS NULL OR q.recipient_id = $4)
		ORDER BY q.created_at DESC, q.id DESC
		LIMIT $5`, projectID, statuses, floors, recipient, lq.Limit)
	if err != nil {
		return nil, fmt.Errorf("questions: list: %w", err)
	}
	defer rows.Close()
	out := []Question{}
	for rows.Next() {
		q, err := scanQuestion(rows)
		if err != nil {
			return nil, fmt.Errorf("questions: list: %w", err)
		}
		out = append(out, q)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("questions: list: %w", err)
	}
	return out, nil
}
