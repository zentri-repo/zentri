// SPDX-License-Identifier: Apache-2.0

package sessions

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/server/internal/audit"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/store"
)

// SweepResult counts what one sweep changed.
type SweepResult struct {
	Abandoned int
	Expired   int
}

// sweepBatch bounds how many sessions one sweep abandons. The next sweep
// picks up the rest.
const sweepBatch = 500

// SweepOnce abandons sessions that missed heartbeats for AbandonAfter and
// releases claims whose TTL passed. Each session ends in its own
// transaction, so one failure does not block the others.
func (s *Service) SweepOnce(ctx context.Context) (SweepResult, error) {
	var res SweepResult
	cutoff := s.clock.Now().Add(-AbandonAfter)
	rows, err := s.db.Query(ctx, `
		SELECT id FROM sessions WHERE ended_at IS NULL AND last_heartbeat_at < $1
		ORDER BY last_heartbeat_at LIMIT $2`, cutoff, sweepBatch)
	if err != nil {
		return res, fmt.Errorf("sessions: find stale: %w", err)
	}
	stale, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return res, fmt.Errorf("sessions: find stale: %w", err)
	}
	var firstErr error
	for _, id := range stale {
		done, err := s.abandon(ctx, id)
		if err != nil {
			s.log.Error("abandon session", "session_id", id, "error", err)
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if done {
			res.Abandoned++
			s.metrics.SessionAbandoned()
		}
	}
	res.Expired, err = s.claims.ExpireDue(ctx)
	if err != nil && firstErr == nil {
		firstErr = err
	}
	return res, firstErr
}

// abandon ends one stale session. It rechecks staleness under the row lock,
// since a heartbeat may have landed after the scan.
func (s *Service) abandon(ctx context.Context, id uuid.UUID) (bool, error) {
	done := false
	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		done = false
		now := s.clock.Now()
		sess, err := lock(ctx, tx, id)
		if err != nil {
			return err
		}
		if sess.Status.Terminal() || !sess.LastHeartbeatAt.Before(now.Add(-AbandonAfter)) {
			return nil
		}
		var l audit.Log
		if _, err := transitionTx(ctx, tx, &l, audit.System, now, sess, domain.SessionAbandoned); err != nil {
			return err
		}
		done = true
		return l.Flush(ctx, tx)
	})
	return done, err
}

// Run sweeps every interval until ctx ends.
func (s *Service) Run(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			res, err := s.SweepOnce(ctx)
			if err != nil && ctx.Err() == nil {
				s.log.Error("sweep", "error", err)
			}
			if res.Abandoned > 0 || res.Expired > 0 {
				s.log.Info("sweep", "abandoned_sessions", res.Abandoned, "expired_claims", res.Expired)
			}
		}
	}
}
