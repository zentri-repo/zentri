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
	// PrunedBuckets counts claim rate buckets idle for an hour, deleted.
	PrunedBuckets int64
}

// sweepBatch bounds how many sessions one sweep abandons. The next sweep
// picks up the rest.
const sweepBatch = 500

// SweepOnce abandons sessions that stayed silent for AbandonAfter, releases
// claims whose TTL passed, and prunes idle claim rate buckets. Each session
// ends in its own transaction, so one failure does not block the others.
func (s *Service) SweepOnce(ctx context.Context) (SweepResult, error) {
	var res SweepResult
	stale, err := s.findStale(ctx, s.clock.Now())
	if err != nil {
		return res, err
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
	res.PrunedBuckets, err = s.claims.PruneRateBuckets(ctx)
	if err != nil && firstErr == nil {
		firstErr = err
	}
	return res, firstErr
}

// stale reports whether a session whose last heartbeat was at lastHeartbeat
// has been silent for AbandonAfter at now.
func (s *Service) stale(lastHeartbeat, now time.Time) bool {
	since := lastHeartbeat
	if since.Before(s.startedAt) {
		since = s.startedAt
	}
	return since.Before(now.Add(-AbandonAfter))
}

// staleSession is stale for a session: a runner session also goes stale
// after RunnerAbandonAfter of silence, or at its deadline.
func (s *Service) staleSession(sess Session, now time.Time) bool {
	if sess.Run == nil {
		return s.stale(sess.LastHeartbeatAt, now)
	}
	if !now.Before(sess.Run.DeadlineAt) {
		return true
	}
	since := sess.LastHeartbeatAt
	if since.Before(s.startedAt) {
		since = s.startedAt
	}
	return since.Before(now.Add(-RunnerAbandonAfter))
}

// findStale lists up to sweepBatch live sessions that are stale at now.
// Every silence counts from the start at the earliest, so a cutoff before
// the start matches nothing; a deadline always counts.
func (s *Service) findStale(ctx context.Context, now time.Time) ([]uuid.UUID, error) {
	floor := func(d time.Duration) time.Time {
		cutoff := now.Add(-d)
		if !s.startedAt.Before(cutoff) {
			return time.Time{}
		}
		return cutoff
	}
	rows, err := s.db.Query(ctx, `
		SELECT id FROM sessions WHERE ended_at IS NULL AND (last_heartbeat_at < $1
		  OR (runner_id IS NOT NULL AND (last_heartbeat_at < $2 OR deadline_at <= $3)))
		ORDER BY last_heartbeat_at LIMIT $4`, floor(AbandonAfter), floor(RunnerAbandonAfter), now, sweepBatch)
	if err != nil {
		return nil, fmt.Errorf("sessions: find stale: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, fmt.Errorf("sessions: find stale: %w", err)
	}
	return ids, nil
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
		if sess.Status.Terminal() || !s.staleSession(sess, now) {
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
			if res.Abandoned > 0 || res.Expired > 0 || res.PrunedBuckets > 0 {
				s.log.Info("sweep", "abandoned_sessions", res.Abandoned, "expired_claims", res.Expired,
					"pruned_claim_rate_buckets", res.PrunedBuckets)
			}
		}
	}
}
