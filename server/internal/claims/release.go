// SPDX-License-Identifier: Apache-2.0

package claims

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/server/internal/audit"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/notices"
	"zentri.dev/zentri/server/internal/store"
)

// Release ends a session's claims on the given paths, or on every path when
// all is true. Paths the session does not hold are ignored. It returns the
// released paths.
func (s *Service) Release(ctx context.Context, actor audit.Actor, sessionID uuid.UUID, raw []string, all bool) ([]string, error) {
	var released []string
	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		si, err := lockSession(ctx, tx, sessionID)
		if err != nil {
			return err
		}
		var want []string // nil releases everything
		if !all {
			if want, err = normalize(raw, si.caseInsensitive); err != nil {
				return err
			}
		}
		released, err = release(ctx, tx, sessionID, want, s.clock.Now(), domain.ReleaseExplicit)
		if err != nil || len(released) == 0 {
			return err
		}
		var l audit.Log
		l.Add(releaseEntry(s.clock.Now(), actor, si.projectID, sessionID, domain.ReleaseExplicit, released))
		return l.Flush(ctx, tx)
	})
	return released, err
}

// ReleaseSessionTx ends every claim of a session inside tx, for example when
// the session ends. The caller holds the session row lock.
func ReleaseSessionTx(ctx context.Context, tx pgx.Tx, l *audit.Log, actor audit.Actor, now time.Time,
	sessionID, projectID uuid.UUID, reason domain.ReleaseReason) ([]string, error) {
	released, err := release(ctx, tx, sessionID, nil, now, reason)
	if err != nil || len(released) == 0 {
		return released, err
	}
	l.Add(releaseEntry(now, actor, projectID, sessionID, reason, released))
	return released, nil
}

// release locks the claims in path order, then releases them. want nil means
// every claim of the session.
func release(ctx context.Context, tx pgx.Tx, sessionID uuid.UUID, want []string, now time.Time, reason domain.ReleaseReason) ([]string, error) {
	rows, err := tx.Query(ctx, `
		WITH target AS (
			SELECT id FROM file_claims
			WHERE session_id = $1 AND released_at IS NULL AND ($2::text[] IS NULL OR path = ANY($2))
			ORDER BY path COLLATE "C"
			FOR UPDATE
		)
		UPDATE file_claims c SET released_at = $3, release_reason = $4
		FROM target WHERE c.id = target.id
		RETURNING c.path`, sessionID, want, now, string(reason))
	if err != nil {
		return nil, fmt.Errorf("claims: release: %w", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("claims: release: %w", err)
	}
	sortPaths(out)
	return out, notifyReleased(ctx, tx, now, sessionID, out)
}

// notifyReleased tells every live session that was refused one of paths by
// sessionID, or edited one while sessionID held it, that the path is free.
// The holder's own conflict notices name those sessions, so the lookup
// stays on the holder's rows. It also acknowledges each such session's own
// conflict notices about sessionID whose paths are all free now, so the
// session does not see "held" next to "released".
func notifyReleased(ctx context.Context, tx pgx.Tx, now time.Time, sessionID uuid.UUID, paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	rows, err := tx.Query(ctx, `
		WITH asked AS (
			SELECT (COALESCE(n.payload->'requester', n.payload->'editor')->>'session_id')::uuid AS sid, p.path
			FROM notices n, jsonb_array_elements_text(n.payload->'paths') AS p(path)
			WHERE n.session_id = $1 AND n.kind IN ('claim_conflict', 'unclaimed_edit')
			  AND n.payload->>'role' = 'holder' AND p.path = ANY($2)
		)
		SELECT a.sid, array_agg(DISTINCT a.path), u.handle
		FROM asked a
		JOIN sessions s ON s.id = a.sid
		JOIN sessions h ON h.id = $1
		JOIN users u ON u.id = h.user_id
		WHERE a.sid <> $1 AND s.status NOT IN ('done', 'failed', 'abandoned')
		GROUP BY a.sid, u.handle
		ORDER BY a.sid`, sessionID, paths)
	if err != nil {
		return fmt.Errorf("claims: released notices: %w", err)
	}
	type waiter struct {
		sid    uuid.UUID
		paths  []string
		handle string
	}
	waiters, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (waiter, error) {
		var w waiter
		return w, r.Scan(&w.sid, &w.paths, &w.handle)
	})
	if err != nil {
		return fmt.Errorf("claims: released notices: %w", err)
	}
	for _, w := range waiters {
		sortPaths(w.paths)
		if err := notices.Insert(ctx, tx, now, w.sid, domain.NoticeClaimReleased, notices.DedupKey("released", sessionID, w.paths),
			map[string]any{"paths": w.paths, "from": map[string]any{"session_id": sessionID, "user_handle": w.handle}}); err != nil {
			return err
		}
	}
	if len(waiters) == 0 {
		return nil
	}
	sids := make([]uuid.UUID, len(waiters))
	for i, w := range waiters {
		sids[i] = w.sid
	}
	if _, err := tx.Exec(ctx, `
		UPDATE notices SET acked_at = $4
		WHERE session_id = ANY($3) AND acked_at IS NULL
		  AND kind IN ('claim_conflict', 'unclaimed_edit')
		  AND payload->>'role' IN ('requester', 'editor')
		  AND payload->'holder'->>'session_id' = $1::text
		  AND payload->'paths' <@ to_jsonb($2::text[])`, sessionID, paths, sids, now); err != nil {
		return fmt.Errorf("claims: settle conflict notices: %w", err)
	}
	return nil
}

func releaseEntry(now time.Time, actor audit.Actor, projectID, sessionID uuid.UUID, reason domain.ReleaseReason, released []string) audit.Entry {
	return audit.Entry{At: now, Actor: actor, Action: "claim.release", ProjectID: &projectID,
		TargetKind: "session", TargetID: sessionID.String(),
		Detail: map[string]any{"reason": string(reason), "paths": released}}
}

// ExtendSessionTx pushes the expiry of a session's live claims to at least
// now plus the TTL. Claims that already expired stay expired, so a late
// heartbeat cannot revive a path someone else may now hold.
func (s *Service) ExtendSessionTx(ctx context.Context, tx pgx.Tx, now time.Time, sessionID uuid.UUID) (int64, error) {
	tag, err := tx.Exec(ctx, `
		WITH target AS (
			SELECT id FROM file_claims
			WHERE session_id = $1 AND released_at IS NULL AND expires_at > $2
			ORDER BY path COLLATE "C"
			FOR UPDATE
		)
		UPDATE file_claims c SET expires_at = GREATEST(c.expires_at, $3)
		FROM target WHERE c.id = target.id`, sessionID, now, now.Add(s.ttl))
	if err != nil {
		return 0, fmt.Errorf("claims: extend: %w", err)
	}
	return tag.RowsAffected(), nil
}

// ExpireDue releases every claim whose TTL has passed, and returns how many
// it released. Rows another transaction holds are skipped and caught on the
// next sweep.
func (s *Service) ExpireDue(ctx context.Context) (int, error) {
	n := 0
	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		n = 0
		now := s.clock.Now()
		rows, err := tx.Query(ctx, `
			WITH target AS (
				SELECT id FROM file_claims
				WHERE released_at IS NULL AND expires_at <= $1
				ORDER BY project_id, path COLLATE "C"
				LIMIT 5000
				FOR UPDATE SKIP LOCKED
			)
			UPDATE file_claims c SET released_at = $1, release_reason = 'expired'
			FROM target WHERE c.id = target.id
			RETURNING c.project_id, c.session_id, c.path`, now)
		if err != nil {
			return fmt.Errorf("claims: expire due: %w", err)
		}
		type key struct{ project, session uuid.UUID }
		var order []key
		groups := map[key][]string{}
		var k key
		var path string
		_, err = pgx.ForEachRow(rows, []any{&k.project, &k.session, &path}, func() error {
			if _, ok := groups[k]; !ok {
				order = append(order, k)
			}
			groups[k] = append(groups[k], path)
			n++
			return nil
		})
		if err != nil {
			return fmt.Errorf("claims: expire due: %w", err)
		}
		var l audit.Log
		for _, k := range order {
			ps := groups[k]
			sortPaths(ps)
			l.Add(releaseEntry(now, audit.System, k.project, k.session, domain.ReleaseExpired, ps))
			if err := notifyReleased(ctx, tx, now, k.session, ps); err != nil {
				return err
			}
		}
		return l.Flush(ctx, tx)
	})
	if err == nil {
		s.metrics.Claims("expired", n)
	}
	return n, err
}
