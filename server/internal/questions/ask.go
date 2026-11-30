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
	"zentri.dev/zentri/server/internal/audit"
	"zentri.dev/zentri/server/internal/auth"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/notify"
	"zentri.dev/zentri/server/internal/oneline"
	"zentri.dev/zentri/server/internal/secretscan"
	"zentri.dev/zentri/server/internal/store"
)

// AskResult is the answer to an ask. Status is answered only when an
// earlier answer was reused. Otherwise it is pending.
type AskResult struct {
	Status   string   `json:"status"`
	Question Question `json:"question"`
}

// The ask statuses.
const (
	AskPending  = "pending"
	AskAnswered = "answered"
)

// lockNamespace is the first key of the per-session ask lock ("zqst"). The
// second is hashtext of the session ID.
const lockNamespace int32 = 0x7a717374

// maxTaskRunes bounds the task line the template and the model see.
const maxTaskRunes = 200

// asker is the session that asks and the person its question goes to.
type asker struct {
	orgID, projectID uuid.UUID
	owner            UserRef
	intentID         *uuid.UUID
	task             string
	recipient        UserRef
	level            domain.SkillLevel
}

func (s *Service) asker(ctx context.Context, sessionID uuid.UUID, kind domain.QuestionKind) (asker, error) {
	var (
		a           asker
		ended       *time.Time
		requester   *uuid.UUID
		summary     *string
		description *string
	)
	err := s.db.QueryRow(ctx, `
		SELECT p.org_id, s.project_id, s.user_id, u.handle, s.intent_id, s.ended_at, i.user_id, i.summary, i.normalized_text
		FROM sessions s
		JOIN projects p ON p.id = s.project_id
		JOIN users u ON u.id = s.user_id
		LEFT JOIN intents i ON i.id = s.intent_id
		WHERE s.id = $1`, sessionID).Scan(&a.orgID, &a.projectID, &a.owner.ID, &a.owner.Handle, &a.intentID, &ended,
		&requester, &summary, &description)
	if errors.Is(err, pgx.ErrNoRows) {
		return asker{}, apperr.NotFound("session")
	}
	if err != nil {
		return asker{}, fmt.Errorf("questions: session: %w", err)
	}
	if ended != nil {
		return asker{}, apperr.Conflict("session_ended", "the session has ended")
	}
	switch {
	case summary != nil && *summary != "":
		a.task = *summary
	case description != nil:
		a.task = *description
	}
	a.task, _ = secretscan.Redact(oneline.Truncate(oneline.Clean(a.task), maxTaskRunes))

	// A product question is a gap in what to build, so it goes to whoever
	// asked for the work. Everything else goes to the session's owner.
	a.recipient.ID = a.owner.ID
	if kind == domain.QuestionProduct && requester != nil {
		a.recipient.ID = *requester
	}
	var (
		role     domain.Role
		override *string
	)
	if err := s.db.QueryRow(ctx, `SELECT handle, role, skill_level FROM users WHERE id = $1`, a.recipient.ID).
		Scan(&a.recipient.Handle, &role, &override); err != nil {
		return asker{}, fmt.Errorf("questions: recipient: %w", err)
	}
	var level domain.SkillLevel
	if override != nil {
		level = domain.SkillLevel(*override)
	}
	a.level = domain.SkillFor(role, level)
	return a, nil
}

// match is a person's earlier answer close enough to reuse.
type match struct {
	answerID, questionID uuid.UUID
	text                 string
	similarity           float64
}

// reusable finds the best person's answer to an answered question in the
// project with the same kind, embedded by the same model, at or above the
// project's duplicate threshold. The newest wins a tie. Answers never change
// once written, so a match read before the ask's transaction stays valid.
func (s *Service) reusable(ctx context.Context, a asker, kind domain.QuestionKind, vec, model string) (*match, error) {
	th, err := s.intents.Thresholds(ctx, a.projectID)
	if err != nil {
		return nil, err
	}
	var m match
	err = s.db.QueryRow(ctx, `
		SELECT a.id, q.id, a.text, 1 - (q.embedding <=> $1::text::vector) AS similarity
		FROM questions q
		JOIN answers a ON a.question_id = q.id
		WHERE q.project_id = $2 AND q.kind = $3 AND q.status = 'answered' AND q.embedding_model = $4
		  AND a.source = 'human'
		  AND 1 - (q.embedding <=> $1::text::vector) >= $5
		ORDER BY q.embedding <=> $1::text::vector, q.created_at DESC, q.id DESC
		LIMIT 1`, vec, a.projectID, kind, model, th.Effective.DuplicateCosine).
		Scan(&m.answerID, &m.questionID, &m.text, &m.similarity)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("questions: reuse: %w", err)
	}
	return &m, nil
}

// Ask stores a question from sessionID. It returns at once: answered when a
// person's earlier answer is reused, otherwise pending, with a
// question_asked notice for the recipient. caller is the session's
// principal, already authorized for questions.create.
func (s *Service) Ask(ctx context.Context, caller auth.Principal, sessionID uuid.UUID, in Input) (AskResult, error) {
	c, err := check(in)
	if err != nil {
		return AskResult{}, err
	}
	a, err := s.asker(ctx, sessionID, c.kind)
	if err != nil {
		return AskResult{}, err
	}

	// Model calls run before the transaction. An embedding failure only
	// costs reuse.
	var vec, model *string
	if v, m, err := s.intents.EmbedText(ctx, c.text); err != nil {
		s.log.WarnContext(ctx, "questions: embedding failed; reuse skipped", "session_id", sessionID, "err", err)
	} else {
		vec, model = &v, &m
	}
	var reuse *match
	if vec != nil && !c.fresh {
		if reuse, err = s.reusable(ctx, a, c.kind, *vec, *model); err != nil {
			return AskResult{}, err
		}
	}
	tmpl := templateInput{text: c.text, kind: c.kind, context: c.context, options: c.options, task: a.task, level: a.level}
	phrased, by := render(tmpl), domain.PhrasedByTemplate
	if reuse == nil {
		phrased, by = s.phrase(ctx, tmpl)
	}

	id := store.NewID()
	var batch *notify.Batch
	err = store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		batch = &notify.Batch{}
		now := s.clock.Now()
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1::int4, hashtext($2::text))`, lockNamespace, sessionID.String()); err != nil {
			return fmt.Errorf("questions: lock: %w", err)
		}
		var ended bool
		var open int
		if err := tx.QueryRow(ctx, `
			SELECT s.ended_at IS NOT NULL, (SELECT count(*) FROM questions WHERE session_id = s.id AND status = 'open')
			FROM sessions s WHERE s.id = $1`, sessionID).Scan(&ended, &open); err != nil {
			return fmt.Errorf("questions: session: %w", err)
		}
		if ended {
			return apperr.Conflict("session_ended", "the session has ended")
		}
		if reuse == nil && open >= MaxOpenPerSession {
			return apperr.Conflict("too_many_open_questions",
				fmt.Sprintf("the session already has %d open questions; wait for an answer first", MaxOpenPerSession))
		}
		d := DeadlinesFor(c.blocking)
		status, closed := domain.QuestionOpen, (*time.Time)(nil)
		if reuse != nil {
			status, closed = domain.QuestionAnswered, &now
		}
		var background *string
		if c.context != "" {
			background = &c.context
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO questions (id, org_id, project_id, session_id, intent_id, asked_by, recipient_id, kind, answer_floor,
			                       text, context, options, blocking, phrased_text, phrased_for, phrased_by, redacted,
			                       embedding, embedding_model, status, created_at, remind_at, escalate_at, expire_at, closed_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17,
			        $18::text::vector, $19, $20, $21, $22, $23, $24, $25)`,
			id, a.orgID, a.projectID, sessionID, a.intentID, a.owner.ID, a.recipient.ID, c.kind, c.kind.Floor(),
			c.text, background, c.options, c.blocking, phrased, a.level, by, len(c.redacted) > 0,
			vec, model, status, now, now.Add(d.Remind), now.Add(d.Escalate), now.Add(d.Expire), closed); err != nil {
			return fmt.Errorf("questions: insert: %w", err)
		}
		detail := map[string]any{"session_id": sessionID.String(), "kind": string(c.kind), "blocking": c.blocking,
			"recipient_id": a.recipient.ID.String()}
		if len(c.redacted) > 0 {
			detail["redacted"] = c.redacted
		}
		if reuse != nil {
			if _, err := tx.Exec(ctx, `
				INSERT INTO answers (id, question_id, source, reused_from, similarity, text, redacted, created_at)
				SELECT $1, $2, 'reuse', a.id, $4, a.text, a.redacted, $5 FROM answers a WHERE a.id = $3`,
				store.NewID(), id, reuse.answerID, reuse.similarity, now); err != nil {
				return fmt.Errorf("questions: reuse answer: %w", err)
			}
			detail["reused_from"] = reuse.questionID.String()
			detail["similarity"] = reuse.similarity
		} else {
			batch.User(a.recipient.ID, domain.NoticeQuestionAsked, map[string]any{
				"question_id": id, "question": c.text, "by": a.owner.Handle, "session_id": sessionID,
				"project_id": a.projectID, "kind": c.kind, "blocking": c.blocking,
			})
		}
		if _, err := audit.Append(ctx, tx, audit.Entry{At: now, Actor: caller.Actor(), Action: "question.ask",
			ProjectID: &a.projectID, TargetKind: "question", TargetID: id.String(), Detail: detail}); err != nil {
			return fmt.Errorf("questions: audit: %w", err)
		}
		return batch.Commit(ctx, tx, now)
	})
	if err != nil {
		return AskResult{}, err
	}
	s.notifier.Send(ctx, batch)

	q, err := s.Get(ctx, id)
	if err != nil {
		return AskResult{}, err
	}
	res := AskResult{Status: AskPending, Question: q}
	if reuse != nil {
		res.Status = AskAnswered
	}
	return res, nil
}
