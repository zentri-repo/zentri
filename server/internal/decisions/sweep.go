// SPDX-License-Identifier: Apache-2.0

package decisions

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

// sweepBatch bounds the decisions one sweep reminds.
const sweepBatch = 200

// Sweep reminds the leads, once, of each decision still proposed RemindAfter
// after it was proposed. It returns how many decisions it reminded. The
// guarded UPDATE names reminded_at IS NULL, so a second sweep reminds none.
func (s *Service) Sweep(ctx context.Context) (int, error) {
	var n int
	var batch *notify.Batch
	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		batch = &notify.Batch{}
		now := s.clock.Now()
		rows, err := tx.Query(ctx, `
			WITH moved AS (
				UPDATE decisions SET reminded_at = $1
				WHERE id IN (SELECT id FROM decisions
				             WHERE status = 'proposed' AND reminded_at IS NULL AND created_at <= $2
				             ORDER BY created_at, id LIMIT $3)
				  AND status = 'proposed' AND reminded_at IS NULL
				RETURNING id, org_id, project_id, session_id, proposed_by, title)
			SELECT m.id, m.org_id, m.project_id, m.session_id, m.proposed_by, u.handle, m.title
			FROM moved m JOIN users u ON u.id = m.proposed_by
			ORDER BY m.id`, now, now.Add(-RemindAfter), sweepBatch)
		if err != nil {
			return fmt.Errorf("decisions: remind: %w", err)
		}
		type due struct {
			id, orgID, projectID, sessionID, by uuid.UUID
			handle, title                       string
		}
		moved, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (due, error) {
			var d due
			return d, r.Scan(&d.id, &d.orgID, &d.projectID, &d.sessionID, &d.by, &d.handle, &d.title)
		})
		if err != nil {
			return fmt.Errorf("decisions: remind: %w", err)
		}
		for _, d := range moved {
			leads, err := notify.Leads(ctx, tx, d.orgID, d.by)
			if err != nil {
				return err
			}
			for _, u := range leads {
				batch.User(u, domain.NoticeDecisionPending, map[string]any{
					"decision_id": d.id, "title": d.title, "by": d.handle, "session_id": d.sessionID,
					"project_id": d.projectID, "reminder": true,
				})
			}
		}
		n = len(moved)
		return batch.Commit(ctx, tx, now)
	})
	if err != nil {
		return 0, err
	}
	s.notifier.Send(ctx, batch)
	return n, nil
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
			n, err := s.Sweep(ctx)
			if err != nil && ctx.Err() == nil {
				s.log.Error("decisions: sweep", "error", err)
			}
			if n > 0 {
				s.log.Info("decisions: sweep", "reminded", n)
			}
		}
	}
}
