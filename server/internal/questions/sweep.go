// SPDX-License-Identifier: Apache-2.0

package questions

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/notify"
	"zentri.dev/zentri/server/internal/store"
)

// sweepBatch bounds the questions one sweep step moves, so a backlog drains
// over several sweeps without one long transaction.
const sweepBatch = 200

// SweepResult counts what one sweep did.
type SweepResult struct {
	Expired, Escalated, Reminded int
}

// due is an open question a sweep step just moved.
type due struct {
	id, orgID, projectID, sessionID uuid.UUID
	text                            string
	recipient, asker                UserRef
}

func collectDue(rows pgx.Rows) ([]due, error) {
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (due, error) {
		var d due
		err := r.Scan(&d.id, &d.orgID, &d.projectID, &d.sessionID, &d.text, &d.recipient.ID, &d.recipient.Handle,
			&d.asker.ID, &d.asker.Handle)
		return d, err
	})
}

// step moves the questions a WHERE clause selects with one guarded UPDATE
// and returns them with the handles their notices need. Each WHERE names the
// state it leaves, so a sweep that runs twice moves nothing twice.
func step(ctx context.Context, tx pgx.Tx, set, where string, now time.Time) ([]due, error) {
	rows, err := tx.Query(ctx, `
		WITH moved AS (
			UPDATE questions SET `+set+`
			WHERE id IN (SELECT id FROM questions WHERE status = 'open' AND `+where+`
			             ORDER BY created_at, id LIMIT $2)
			  AND status = 'open' AND `+where+`
			RETURNING id, org_id, project_id, session_id, text, recipient_id, asked_by)
		SELECT m.id, m.org_id, m.project_id, m.session_id, m.text, m.recipient_id, ur.handle, m.asked_by, ua.handle
		FROM moved m
		JOIN users ur ON ur.id = m.recipient_id
		JOIN users ua ON ua.id = m.asked_by
		ORDER BY m.id`, now, sweepBatch)
	if err != nil {
		return nil, err
	}
	return collectDue(rows)
}

// Sweep expires, escalates, and reminds open questions whose deadlines have
// passed, in that order, each with its notices in the same transaction.
// Expiry tells the asking session. Escalation tells the org's leads, or its
// admins when it has none, never the recipient. A reminder goes once to the
// recipient of a question not yet escalated.
func (s *Service) Sweep(ctx context.Context) (SweepResult, error) {
	var res SweepResult
	var batch *notify.Batch
	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		res, batch = SweepResult{}, &notify.Batch{}
		now := s.clock.Now()

		expired, err := step(ctx, tx, `status = 'expired', closed_at = $1`, `expire_at <= $1`, now)
		if err != nil {
			return fmt.Errorf("questions: expire: %w", err)
		}
		for _, d := range expired {
			batch.Session(d.sessionID, domain.NoticeQuestionExpired, "", map[string]any{
				"question_id": d.id, "question": d.text,
			})
		}

		escalated, err := step(ctx, tx, `escalated_at = $1`, `escalated_at IS NULL AND escalate_at <= $1`, now)
		if err != nil {
			return fmt.Errorf("questions: escalate: %w", err)
		}
		for _, d := range escalated {
			leads, err := notify.Leads(ctx, tx, d.orgID, d.recipient.ID)
			if err != nil {
				return err
			}
			for _, u := range leads {
				batch.User(u, domain.NoticeQuestionEscalated, map[string]any{
					"question_id": d.id, "question": d.text, "to": d.recipient.Handle, "by": d.asker.Handle,
					"session_id": d.sessionID, "project_id": d.projectID,
				})
			}
		}

		reminded, err := step(ctx, tx, `reminded_at = $1`,
			`reminded_at IS NULL AND escalated_at IS NULL AND remind_at <= $1`, now)
		if err != nil {
			return fmt.Errorf("questions: remind: %w", err)
		}
		for _, d := range reminded {
			batch.User(d.recipient.ID, domain.NoticeQuestionAsked, map[string]any{
				"question_id": d.id, "question": d.text, "by": d.asker.Handle, "session_id": d.sessionID,
				"project_id": d.projectID, "reminder": true,
			})
		}
		res = SweepResult{Expired: len(expired), Escalated: len(escalated), Reminded: len(reminded)}
		return batch.Commit(ctx, tx, now)
	})
	if err != nil {
		return SweepResult{}, err
	}
	s.notifier.Send(ctx, batch)
	return res, nil
}

// Run sweeps every interval until ctx is done.
func (s *Service) Run(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			res, err := s.Sweep(ctx)
			if err != nil && ctx.Err() == nil {
				s.log.Error("questions: sweep", "error", err)
			}
			if res != (SweepResult{}) {
				s.log.Info("questions: sweep", "expired", res.Expired, "escalated", res.Escalated, "reminded", res.Reminded)
			}
		}
	}
}
