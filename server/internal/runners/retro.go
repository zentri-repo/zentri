// SPDX-License-Identifier: Apache-2.0

package runners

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
	"zentri.dev/zentri/server/internal/intents"
	"zentri.dev/zentri/server/internal/projects"
	"zentri.dev/zentri/server/internal/retro"
	"zentri.dev/zentri/server/internal/store"
)

// Retro limits (ADR-0023, E2).
const (
	// RetrosPerDay is the most retros one project queues in 24 hours.
	RetrosPerDay = 5
	// retroBatch bounds the rows one sweep registers.
	retroBatch = 20
	// retroAttempts failed registrations skip a row.
	retroAttempts = 5
)

// Reasons a retro row is skipped.
const (
	RetroReasonDailyCap = "daily_cap"
	retroReasonError    = "register_failed"
)

// queueRetro writes, inside the finish transaction, the retro_queue row
// for sessionID when its project turned retro on, the run had at least one
// signal, it was not itself a retro, and the project queued fewer than
// RetrosPerDay in the last 24 hours. It reports whether it queued one.
func queueRetro(ctx context.Context, tx pgx.Tx, l *audit.Log, actor audit.Actor, now time.Time,
	sessionID, intentID, projectID uuid.UUID, outcome Outcome) (bool, error) {
	var on bool
	err := tx.QueryRow(ctx, `SELECT retro FROM project_dispatch_settings WHERE project_id = $1`, projectID).Scan(&on)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !on) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("runners: retro setting: %w", err)
	}
	var isRetro bool
	if err := tx.QueryRow(ctx, `SELECT retro_of_session_id IS NOT NULL FROM intents WHERE id = $1`, intentID).
		Scan(&isRetro); err != nil {
		return false, fmt.Errorf("runners: retro intent: %w", err)
	}
	if isRetro {
		return false, nil
	}
	f, err := retro.Load(ctx, tx, sessionID)
	if err != nil {
		return false, err
	}
	c := retro.Count(f.Items)
	if c.Total() == 0 {
		return false, nil
	}
	// Serialize one project's finishes, so two cannot both take the last
	// retro of the day.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('retro:' || $1::text, 0))`, projectID); err != nil {
		return false, fmt.Errorf("runners: retro lock: %w", err)
	}
	var today int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM retro_queue WHERE project_id = $1 AND created_at > $2`,
		projectID, now.Add(-24*time.Hour)).Scan(&today); err != nil {
		return false, fmt.Errorf("runners: retro count: %w", err)
	}
	detail := map[string]any{"session_id": sessionID.String(), "signals": c.Total()}
	if today >= RetrosPerDay {
		detail["reason"] = RetroReasonDailyCap
		l.Add(audit.Entry{At: now, Actor: actor, Action: "retro.skip", ProjectID: &projectID,
			TargetKind: "session", TargetID: sessionID.String(), Detail: detail})
		return false, nil
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO retro_queue (session_id, project_id, outcome, status, questions, repeat_questions,
			claim_conflicts, unclaimed_edits, failed_checks, created_at, updated_at)
		VALUES ($1, $2, $3, 'pending', $4, $5, $6, $7, $8, $9, $9)
		ON CONFLICT (session_id) DO NOTHING`,
		sessionID, projectID, string(outcome), c.Questions, c.RepeatQuestions, c.ClaimConflicts,
		c.UnclaimedEdits, c.FailedChecks, now); err != nil {
		return false, fmt.Errorf("runners: queue retro: %w", err)
	}
	l.Add(audit.Entry{At: now, Actor: actor, Action: "retro.queue", ProjectID: &projectID,
		TargetKind: "session", TargetID: sessionID.String(), Detail: detail})
	return true, nil
}

type retroRow struct {
	session, project uuid.UUID
	outcome          string
	attempts         int
}

// DrainRetros registers a queued retro intent for each pending retro_queue
// row, as the owner of the session it reviews. It runs outside the finish
// transaction because registration calls the models. A row ends queued
// with its intent, or skipped with a reason; a transient error leaves it
// pending for the next sweep, up to retroAttempts.
func (s *Service) DrainRetros(ctx context.Context) (int, error) {
	rows, err := s.db.Query(ctx, `SELECT session_id, project_id, outcome, attempts FROM retro_queue
		WHERE status = 'pending' ORDER BY created_at, session_id LIMIT $1`, retroBatch)
	if err != nil {
		return 0, fmt.Errorf("runners: retro queue: %w", err)
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (retroRow, error) {
		var x retroRow
		return x, r.Scan(&x.session, &x.project, &x.outcome, &x.attempts)
	})
	if err != nil {
		return 0, fmt.Errorf("runners: retro queue: %w", err)
	}
	n := 0
	for _, row := range list {
		if ctx.Err() != nil {
			return n, nil
		}
		ok, err := s.registerRetro(ctx, row)
		if err != nil {
			return n, err
		}
		if ok {
			n++
		}
	}
	return n, nil
}

// registerRetro handles one row. It returns an error only when the store
// fails; a refused or failed registration is recorded on the row.
func (s *Service) registerRetro(ctx context.Context, row retroRow) (bool, error) {
	// Another replica, or an earlier sweep that lost its ack, may already
	// have registered it.
	var existing uuid.UUID
	err := s.db.QueryRow(ctx, `SELECT id FROM intents WHERE retro_of_session_id = $1`, row.session).Scan(&existing)
	if err == nil {
		return true, s.settleRetro(ctx, row, &existing, "", nil)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return false, fmt.Errorf("runners: retro intent: %w", err)
	}
	var owner auth.Principal
	var role string
	if err := s.db.QueryRow(ctx, `SELECT u.id, u.org_id, u.handle, u.role FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.id = $1`, row.session).Scan(&owner.UserID, &owner.OrgID, &owner.Handle, &role); err != nil {
		return false, fmt.Errorf("runners: retro owner: %w", err)
	}
	owner.Kind, owner.Role, owner.Via = domain.TokenUser, domain.Role(role), auth.ViaRetro
	project, err := projects.NewService(s.db, s.clock).Get(ctx, row.project)
	if err != nil {
		return false, err
	}
	f, err := retro.Load(ctx, s.db, row.session)
	if err != nil {
		return false, err
	}
	f.Outcome = row.outcome
	prompt, _ := retro.Prompt(f)
	sid := row.session
	res, err := s.intents.Register(ctx, owner, project, intents.RegisterInput{Input: intents.Input{Prompt: prompt},
		RetroOfSessionID: &sid})
	switch {
	case err == nil && res.Registered:
		return true, s.settleRetro(ctx, row, &res.Intent.ID, "", nil)
	case err == nil:
		return false, s.settleRetro(ctx, row, nil, res.Reason, nil)
	}
	if ae, ok := apperr.As(err); ok {
		return false, s.settleRetro(ctx, row, nil, ae.Code, nil)
	}
	s.log.Warn("runners: register retro", "session_id", row.session, "error", err)
	return false, s.settleRetro(ctx, row, nil, retroReasonError, err)
}

// settleRetro records how a row's registration went, if the row is still
// pending. A transient failure counts an attempt and leaves the row
// pending until the last one.
func (s *Service) settleRetro(ctx context.Context, row retroRow, intentID *uuid.UUID, reason string, failure error) error {
	return store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		now := s.clock.Now()
		status := domain.RetroQueued
		switch {
		case intentID != nil:
		case failure != nil && row.attempts+1 < retroAttempts:
			_, err := tx.Exec(ctx, `UPDATE retro_queue SET attempts = attempts + 1, updated_at = $2
				WHERE session_id = $1 AND status = 'pending'`, row.session, now)
			return err
		default:
			status = domain.RetroSkipped
		}
		tag, err := tx.Exec(ctx, `UPDATE retro_queue SET status = $2, intent_id = $3, reason = nullif($4, ''),
			attempts = attempts + 1, updated_at = $5
			WHERE session_id = $1 AND status = 'pending'`, row.session, string(status), intentID, reason, now)
		if err != nil {
			return fmt.Errorf("runners: settle retro: %w", err)
		}
		if tag.RowsAffected() == 0 || status == domain.RetroQueued {
			// A queued retro is audited as intent.register.
			return nil
		}
		var l audit.Log
		l.Add(audit.Entry{At: now, Actor: audit.System, Action: "retro.skip", ProjectID: &row.project,
			TargetKind: "session", TargetID: row.session.String(), Detail: map[string]any{"reason": reason}})
		return l.Flush(ctx, tx)
	})
}

// RetroSignals returns the signal counts finish recorded for the session a
// retro reviews.
func (s *Service) RetroSignals(ctx context.Context, sessionID uuid.UUID) (retro.Counts, error) {
	var c retro.Counts
	err := s.db.QueryRow(ctx, `SELECT questions, repeat_questions, claim_conflicts, unclaimed_edits, failed_checks
		FROM retro_queue WHERE session_id = $1`, sessionID).
		Scan(&c.Questions, &c.RepeatQuestions, &c.ClaimConflicts, &c.UnclaimedEdits, &c.FailedChecks)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, apperr.NotFound("retro")
	}
	if err != nil {
		return c, fmt.Errorf("runners: retro signals: %w", err)
	}
	return c, nil
}

// RetroDigest is the digest a retro of sessionID would read, capped at
// retro.MaxDigest. Callers authorize on the session first.
func (s *Service) RetroDigest(ctx context.Context, sessionID uuid.UUID) (retro.Digest, error) {
	f, err := retro.Load(ctx, s.db, sessionID)
	if err != nil {
		return retro.Digest{}, err
	}
	return retro.Build(f, retro.MaxDigest), nil
}
