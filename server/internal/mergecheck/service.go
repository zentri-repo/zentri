// SPDX-License-Identifier: Apache-2.0

package mergecheck

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/clock"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/projects"
	"zentri.dev/zentri/server/internal/store"
)

// Service loads the rows a verdict reads. It writes nothing.
type Service struct {
	db    store.DB
	clock clock.Clock
}

// NewService returns a merge check service.
func NewService(db store.DB, c clock.Clock) *Service {
	return &Service{db: db, clock: c}
}

// Run validates the request and decides it against the project's state.
// Every read sees one snapshot, so a claim that moves during the check is
// either seen in both places or in neither.
func (s *Service) Run(ctx context.Context, p projects.Project, in Request) (Verdict, error) {
	if err := in.Validate(); err != nil {
		return Verdict{}, apperr.Invalid(err.Error())
	}
	f := Facts{
		Branch: ParseBranch(in.HeadRef),
		Files:  NormalizeFiles(in.Files, p.CaseInsensitivePaths),
		Now:    s.clock.Now(),
	}
	keys := make([]string, 0, len(f.Files))
	for _, file := range f.Files {
		if file.Key != "" {
			keys = append(keys, file.Key)
		}
	}
	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET TRANSACTION ISOLATION LEVEL REPEATABLE READ, READ ONLY`); err != nil {
			return fmt.Errorf("mergecheck: snapshot: %w", err)
		}
		var own *Session
		if f.Branch.Suffix != "" {
			var err error
			if f.Sessions, err = sessionsEndingIn(ctx, tx, p.ID, f.Branch.Suffix); err != nil {
				return err
			}
			if len(f.Sessions) == 1 {
				own = &f.Sessions[0]
				if own.Intent, err = intentOf(ctx, tx, p.ID, own.ID); err != nil {
					return err
				}
				if f.Decisions, err = blockingDecisions(ctx, tx, p.ID, own.ID); err != nil {
					return err
				}
			}
		}
		var err error
		f.Claims, err = claimsOn(ctx, tx, p.ID, keys, own, f.Now)
		return err
	})
	if err != nil {
		return Verdict{}, err
	}
	return Decide(f), nil
}

// sessionsEndingIn returns up to two of the project's sessions whose ID ends
// in suffix, ended ones included: a branch outlives its session.
func sessionsEndingIn(ctx context.Context, q store.Querier, projectID uuid.UUID, suffix string) ([]Session, error) {
	rows, err := q.Query(ctx, `
		SELECT s.id, u.handle
		FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.project_id = $1 AND right(s.id::text, 8) = $2
		ORDER BY s.created_at LIMIT 2`, projectID, suffix)
	if err != nil {
		return nil, fmt.Errorf("mergecheck: sessions: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Session, error) {
		var s Session
		return s, r.Scan(&s.ID, &s.UserHandle)
	})
	if err != nil {
		return nil, fmt.Errorf("mergecheck: sessions: %w", err)
	}
	return out, nil
}

// intentOf returns the intent a session runs for, with the intent it was
// registered against and the live session running that one. It returns nil
// when the session has no intent.
func intentOf(ctx context.Context, q store.Querier, projectID, sessionID uuid.UUID) (*Intent, error) {
	var in Intent
	var status, class, resolution string
	var mID *uuid.UUID
	var mStatus *string
	var mSession *uuid.UUID
	err := q.QueryRow(ctx, `
		SELECT i.id, i.status, i.class, coalesce(i.resolution, ''), m.id, m.status,
		       (SELECT ms.id FROM sessions ms
		        WHERE ms.intent_id = m.id AND ms.ended_at IS NULL
		        ORDER BY ms.created_at DESC LIMIT 1)
		FROM sessions s
		JOIN intents i ON i.id = s.intent_id AND i.project_id = s.project_id
		LEFT JOIN intents m ON m.id = i.matched_intent_id AND m.project_id = i.project_id
		WHERE s.id = $1 AND s.project_id = $2`, sessionID, projectID).
		Scan(&in.ID, &status, &class, &resolution, &mID, &mStatus, &mSession)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("mergecheck: intent: %w", err)
	}
	in.Status, in.Class, in.Resolution = domain.IntentStatus(status), domain.IntentClass(class), domain.Resolution(resolution)
	if mID != nil && mStatus != nil {
		in.Matched = &Intent{ID: *mID, Status: domain.IntentStatus(*mStatus), SessionID: mSession}
	}
	return &in, nil
}

// blockingDecisions returns the session's high-risk decisions that are
// proposed or rejected, oldest first, each with whether a decision of the
// same session replaced it. A successor that was accepted and later
// superseded in turn still counts: a decision becomes superseded only when
// an accepted one replaces it. The rows are not bounded by a limit. A
// session holds at most decisions.MaxPendingPerSession proposed at once,
// and only a person's review makes one rejected.
func blockingDecisions(ctx context.Context, q store.Querier, projectID, sessionID uuid.UUID) ([]Decision, error) {
	rows, err := q.Query(ctx, `
		SELECT d.id, d.status,
		       EXISTS (SELECT 1 FROM decisions n
		               WHERE n.supersedes = d.id AND n.session_id = d.session_id
		                 AND n.status IN ('accepted', 'superseded'))
		FROM decisions d
		WHERE d.session_id = $1 AND d.project_id = $2 AND d.risk = 'high' AND d.status IN ('proposed', 'rejected')
		ORDER BY d.created_at, d.id`, sessionID, projectID)
	if err != nil {
		return nil, fmt.Errorf("mergecheck: decisions: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Decision, error) {
		var d Decision
		var status string
		err := r.Scan(&d.ID, &status, &d.Replaced)
		d.Status = domain.DecisionStatus(status)
		return d, err
	})
	if err != nil {
		return nil, fmt.Errorf("mergecheck: decisions: %w", err)
	}
	return out, nil
}

// claimsOn returns the claims on keys that a verdict reads: every live one
// in the project, and one row per key the branch's session ever claimed.
// Both are bounded by the number of keys.
func claimsOn(ctx context.Context, q store.Querier, projectID uuid.UUID, keys []string, own *Session, now time.Time) ([]Claim, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	rows, err := q.Query(ctx, `
		SELECT c.path, c.session_id, u.handle, s.intent_id, c.expires_at
		FROM file_claims c
		JOIN sessions s ON s.id = c.session_id
		JOIN users u ON u.id = s.user_id
		WHERE c.project_id = $1 AND c.path = ANY($2) AND c.released_at IS NULL AND c.expires_at > $3`,
		projectID, keys, now)
	if err != nil {
		return nil, fmt.Errorf("mergecheck: claims: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Claim, error) {
		var c Claim
		return c, r.Scan(&c.Path, &c.SessionID, &c.UserHandle, &c.IntentID, &c.ExpiresAt)
	})
	if err != nil {
		return nil, fmt.Errorf("mergecheck: claims: %w", err)
	}
	if own == nil {
		return out, nil
	}
	// Released and expired claims count: claim history is never deleted.
	rows, err = q.Query(ctx, `
		SELECT DISTINCT c.path
		FROM file_claims c
		WHERE c.session_id = $1 AND c.project_id = $2 AND c.path = ANY($3)`,
		own.ID, projectID, keys)
	if err != nil {
		return nil, fmt.Errorf("mergecheck: session claims: %w", err)
	}
	mine, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("mergecheck: session claims: %w", err)
	}
	for _, p := range mine {
		out = append(out, Claim{Path: p, SessionID: own.ID, UserHandle: own.UserHandle})
	}
	return out, nil
}
