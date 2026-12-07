// SPDX-License-Identifier: Apache-2.0

package runners

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/audit"
	"zentri.dev/zentri/server/internal/auth"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/notices"
	"zentri.dev/zentri/server/internal/store"
)

// Pull request queue limits (ADR-0019, D3 as built).
const (
	MaxPRLease        = 20
	MinPRLeaseSeconds = 30
	MaxPRLeaseSeconds = 600
	// MaxPRAttempts leases make a row dead, whether or not the App acked
	// them.
	MaxPRAttempts = 12
	// prRetryBase doubles per attempt up to prMaxBackoff.
	prRetryBase  = time.Minute
	prMaxBackoff = time.Hour
	maxPRURL     = 2048
)

// queuePullRequest writes, inside the finish transaction, the row the
// GitHub App leases to open the run's pull request.
func queuePullRequest(ctx context.Context, tx pgx.Tx, now time.Time, sessionID, intentID, projectID uuid.UUID,
	branch string, outcome Outcome) error {
	if _, err := tx.Exec(ctx, `
		INSERT INTO run_pull_requests (session_id, org_id, project_id, intent_id, branch, outcome, status,
			attempts, next_attempt_at, created_at)
		SELECT $1, org_id, id, $3, $4, $5, 'pending', 0, $6, $6 FROM projects WHERE id = $2`,
		sessionID, projectID, intentID, branch, string(outcome), now); err != nil {
		return fmt.Errorf("runners: queue pull request: %w", err)
	}
	return nil
}

// PullRequest is one leased row, as the GitHub App sees it before the API
// adds the title, body, and draft flag from the session's report.
type PullRequest struct {
	SessionID uuid.UUID `json:"session_id"`
	LeaseID   uuid.UUID `json:"lease_id"`
	// Attempt counts leases, this one included.
	Attempt   int       `json:"attempt"`
	ProjectID uuid.UUID `json:"project_id"`
	IntentID  uuid.UUID `json:"intent_id"`
	Branch    string    `json:"branch"`
	Outcome   Outcome   `json:"outcome"`
	CreatedAt time.Time `json:"created_at"`
	// RetroOfSessionID is set for a retro run's pull request: the session
	// the retro reviewed (ADR-0023, E2).
	RetroOfSessionID *uuid.UUID `json:"retro_of_session_id,omitempty"`
	due              time.Time
}

// LeasePullRequests hands the App up to maxRows due rows of orgID for
// leaseSeconds. A row is due when it is pending, its next attempt has come,
// and no lease holds it. A row whose last lease ran out at the attempt cap
// becomes dead here.
func (s *Service) LeasePullRequests(ctx context.Context, orgID uuid.UUID, maxRows, leaseSeconds int) ([]PullRequest, error) {
	if maxRows < 1 || maxRows > MaxPRLease {
		return nil, apperr.Invalid(fmt.Sprintf("max must be 1-%d", MaxPRLease))
	}
	if leaseSeconds < MinPRLeaseSeconds || leaseSeconds > MaxPRLeaseSeconds {
		return nil, apperr.Invalid(fmt.Sprintf("lease_seconds must be %d-%d", MinPRLeaseSeconds, MaxPRLeaseSeconds))
	}
	var out []PullRequest
	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		now := s.clock.Now()
		if _, err := tx.Exec(ctx, `
			UPDATE run_pull_requests SET status = 'dead', leased_until = NULL
			WHERE org_id = $1 AND status = 'pending' AND attempts >= $2 AND leased_until <= $3`,
			orgID, MaxPRAttempts, now); err != nil {
			return fmt.Errorf("runners: expire pull requests: %w", err)
		}
		rows, err := tx.Query(ctx, `
			WITH due AS (
				SELECT session_id FROM run_pull_requests
				WHERE org_id = $1 AND status = 'pending' AND attempts < $2 AND next_attempt_at <= $3
					AND (leased_until IS NULL OR leased_until <= $3)
				ORDER BY next_attempt_at, session_id
				LIMIT $4
				FOR UPDATE SKIP LOCKED
			)
			UPDATE run_pull_requests r
			SET lease_id = gen_random_uuid(), leased_until = $5, attempts = r.attempts + 1
			FROM due
			WHERE r.session_id = due.session_id
			RETURNING r.session_id, r.lease_id, r.attempts, r.project_id, r.intent_id, r.branch, r.outcome,
				r.created_at, r.next_attempt_at, (SELECT i.retro_of_session_id FROM intents i WHERE i.id = r.intent_id)`,
			orgID, MaxPRAttempts, now, maxRows, now.Add(time.Duration(leaseSeconds)*time.Second))
		if err != nil {
			return fmt.Errorf("runners: lease pull requests: %w", err)
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (PullRequest, error) {
			var p PullRequest
			err := r.Scan(&p.SessionID, &p.LeaseID, &p.Attempt, &p.ProjectID, &p.IntentID, &p.Branch, &p.Outcome,
				&p.CreatedAt, &p.due, &p.RetroOfSessionID)
			return p, err
		})
		if err != nil {
			return fmt.Errorf("runners: lease pull requests: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	// RETURNING has no order.
	slices.SortFunc(out, func(a, b PullRequest) int {
		return cmp.Or(a.due.Compare(b.due), cmp.Compare(a.SessionID.String(), b.SessionID.String()))
	})
	if out == nil {
		out = []PullRequest{}
	}
	return out, nil
}

// PullRequestOrg is the org of a session's pull request row, so the API
// can authorize an ack before reading the row.
func (s *Service) PullRequestOrg(ctx context.Context, sessionID uuid.UUID) (uuid.UUID, error) {
	var org uuid.UUID
	err := s.db.QueryRow(ctx, `SELECT org_id FROM run_pull_requests WHERE session_id = $1`, sessionID).Scan(&org)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, apperr.NotFound("pull request")
	}
	if err != nil {
		return uuid.Nil, fmt.Errorf("runners: read pull request: %w", err)
	}
	return org, nil
}

// PROutcome is how one attempt to open a pull request ended, as the App
// reports it. retry is for errors that may pass, failed for permanent ones.
type PROutcome string

// The App's outcomes.
const (
	PROpened PROutcome = "opened"
	PRRetry  PROutcome = "retry"
	PRFailed PROutcome = "failed"
)

// PRAck is the App's report on one leased row. Number and URL name the
// pull request when the outcome is opened, whether the App opened it or
// found it already open for the branch.
type PRAck struct {
	LeaseID uuid.UUID `json:"lease_id"`
	Outcome PROutcome `json:"outcome"`
	Number  *int      `json:"number"`
	URL     *string   `json:"url"`
}

// PRState is a row's state after an ack.
type PRState struct {
	Status        domain.RunPRStatus `json:"status"`
	NextAttemptAt *time.Time         `json:"next_attempt_at,omitempty"`
}

var errPRLeaseLost = apperr.Conflict("lease_lost", "the lease on this pull request is no longer current")

func checkPRAck(in PRAck) error {
	if in.LeaseID == uuid.Nil {
		return apperr.Invalid("lease_id is required")
	}
	switch in.Outcome {
	case PROpened:
		if in.Number == nil || *in.Number < 1 {
			return apperr.Invalid("an opened pull request needs a positive number")
		}
		if in.URL == nil || !prURL(*in.URL) {
			return apperr.Invalid(fmt.Sprintf("an opened pull request needs an https url of at most %d bytes", maxPRURL))
		}
	case PRRetry, PRFailed:
		if in.Number != nil || in.URL != nil {
			return apperr.Invalid("number and url go only with opened")
		}
	default:
		return apperr.Invalid("outcome must be opened, retry, or failed")
	}
	return nil
}

// prURL accepts an absolute https URL with a host and no user, of at most
// maxPRURL bytes and no space or control character.
func prURL(s string) bool {
	if len(s) > maxPRURL || strings.ContainsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return false
	}
	u, err := url.Parse(s)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil
}

// AckPullRequest records how one attempt ended. The lease ID must be the
// row's current one, or the ack is refused with 409 lease_lost. An ack of a
// closed row, or a repeated ack of the same lease, changes nothing and
// returns the row's state. opened tells the intent's owner, with the link.
func (s *Service) AckPullRequest(ctx context.Context, p auth.Principal, sessionID uuid.UUID, in PRAck) (PRState, error) {
	if err := checkPRAck(in); err != nil {
		return PRState{}, err
	}
	var res PRState
	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		now := s.clock.Now()
		var status string
		var attempts int
		var lease *uuid.UUID
		var leasedUntil *time.Time
		var next time.Time
		var projectID, intentID, owner uuid.UUID
		var branch string
		err := tx.QueryRow(ctx, `
			SELECT r.status, r.attempts, r.lease_id, r.leased_until, r.next_attempt_at, r.project_id, r.intent_id,
				r.branch, s.user_id
			FROM run_pull_requests r JOIN sessions s ON s.id = r.session_id
			WHERE r.org_id = $1 AND r.session_id = $2 FOR UPDATE OF r`, p.OrgID, sessionID).
			Scan(&status, &attempts, &lease, &leasedUntil, &next, &projectID, &intentID, &branch, &owner)
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.NotFound("pull request")
		}
		if err != nil {
			return fmt.Errorf("runners: read pull request: %w", err)
		}
		res = PRState{Status: domain.RunPRStatus(status)}
		if res.Status != domain.RunPRPending {
			return nil
		}
		if lease == nil || *lease != in.LeaseID {
			return errPRLeaseLost
		}
		if leasedUntil == nil {
			// This lease was already acked with retry.
			res.NextAttemptAt = &next
			return nil
		}
		actor := p.Actor()
		var l audit.Log
		detail := map[string]any{"session_id": sessionID.String(), "branch": branch, "outcome": string(in.Outcome)}
		switch {
		case in.Outcome == PROpened:
			res.Status = domain.RunPROpened
			if _, err := tx.Exec(ctx, `
				UPDATE run_pull_requests SET status = 'opened', number = $3, url = $4, opened_at = $5, leased_until = NULL
				WHERE session_id = $1 AND lease_id = $2`, sessionID, in.LeaseID, *in.Number, *in.URL, now); err != nil {
				return fmt.Errorf("runners: ack pull request: %w", err)
			}
			detail["number"], detail["url"] = *in.Number, *in.URL
			if err := notices.InsertUser(ctx, tx, now, owner, domain.NoticeRunPROpened, map[string]any{
				"intent_id": intentID.String(), "session_id": sessionID.String(), "project_id": projectID.String(),
				"branch": branch, "number": *in.Number, "url": *in.URL,
			}); err != nil {
				return err
			}
		case in.Outcome == PRFailed || attempts >= MaxPRAttempts:
			res.Status = domain.RunPRDead
			if _, err := tx.Exec(ctx, `
				UPDATE run_pull_requests SET status = 'dead', leased_until = NULL
				WHERE session_id = $1 AND lease_id = $2`, sessionID, in.LeaseID); err != nil {
				return fmt.Errorf("runners: ack pull request: %w", err)
			}
			detail["outcome"] = "dead"
		default:
			next = now.Add(prBackoff(attempts))
			res.NextAttemptAt = &next
			if _, err := tx.Exec(ctx, `
				UPDATE run_pull_requests SET next_attempt_at = $3, leased_until = NULL
				WHERE session_id = $1 AND lease_id = $2`, sessionID, in.LeaseID, next); err != nil {
				return fmt.Errorf("runners: ack pull request: %w", err)
			}
			// A retry changes no fact a person reads, so it is not audited.
			return nil
		}
		l.Add(audit.Entry{At: now, Actor: actor, Action: "run.pull_request", ProjectID: &projectID,
			TargetKind: "intent", TargetID: intentID.String(), Detail: detail})
		return l.Flush(ctx, tx)
	})
	if err != nil {
		return PRState{}, err
	}
	return res, nil
}

// prBackoff is the delay before the next attempt after attempts tries:
// prRetryBase doubled per earlier attempt, at most prMaxBackoff.
func prBackoff(attempts int) time.Duration {
	d := prRetryBase
	for i := 1; i < attempts && d < prMaxBackoff; i++ {
		d *= 2
	}
	return min(d, prMaxBackoff)
}
