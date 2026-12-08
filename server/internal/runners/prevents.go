// SPDX-License-Identifier: Apache-2.0

package runners

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/audit"
	"zentri.dev/zentri/server/internal/auth"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/store"
)

// Pull request event limits (ADR-0025).
const (
	// MaxPRReviews is the most reviews kept per run pull request. Later
	// ones are dropped.
	MaxPRReviews = 200
	// prEventSkew is how far an event's times may sit outside the row's
	// life, for clock skew between GitHub and the coordinator.
	prEventSkew = 5 * time.Minute
)

// runBranch mirrors run_pull_requests_branch_format.
var runBranch = regexp.MustCompile(`^zentri/[a-z0-9-]{1,200}-[0-9a-f]{8}$`)

// MergedBy is the kind of account GitHub names as a pull request's merger.
type MergedBy string

// The mergers.
const (
	MergedByUser MergedBy = "user"
	MergedByBot  MergedBy = "bot"
)

// PRStateEvent is a run pull request's state after one pull_request
// webhook. At is GitHub's updated_at, which orders the events. ReadyAt is
// set when the event shows the pull request ready for review. MergedBy goes
// with MergedAt, and a merged pull request is also closed.
type PRStateEvent struct {
	At        time.Time  `json:"at"`
	ReadyAt   *time.Time `json:"ready_at,omitempty"`
	ClosedAt  *time.Time `json:"closed_at,omitempty"`
	MergedAt  *time.Time `json:"merged_at,omitempty"`
	MergedBy  MergedBy   `json:"merged_by,omitempty"`
	AutoMerge bool       `json:"auto_merge"`
}

// PRReviewEvent is one human review from a pull_request_review webhook.
type PRReviewEvent struct {
	ID          int64              `json:"id"`
	State       domain.ReviewState `json:"state"`
	SubmittedAt time.Time          `json:"submitted_at"`
}

// PREvent is what the GitHub App reports about a run pull request. It names
// the pull request by project, branch, and number, and carries exactly one
// of State and Review.
type PREvent struct {
	ProjectID uuid.UUID      `json:"project_id"`
	Branch    string         `json:"branch"`
	Number    int            `json:"number"`
	State     *PRStateEvent  `json:"state,omitempty"`
	Review    *PRReviewEvent `json:"review,omitempty"`
}

// PREventResult says whether an event changed anything. A repeat, an event
// older than the last applied, one after the merge, and a review past
// MaxPRReviews change nothing.
type PREventResult struct {
	Applied bool `json:"applied"`
}

func checkPREvent(in PREvent) error {
	if in.ProjectID == uuid.Nil {
		return apperr.Invalid("project_id is required")
	}
	if !runBranch.MatchString(in.Branch) {
		return apperr.Invalid("branch must be a run branch: zentri/<slug>-<8 hex characters>")
	}
	if in.Number < 1 {
		return apperr.Invalid("number must be positive")
	}
	switch {
	case (in.State == nil) == (in.Review == nil):
		return apperr.Invalid("an event carries exactly one of state and review")
	case in.State != nil:
		st := in.State
		if st.At.IsZero() {
			return apperr.Invalid("state.at is required")
		}
		if (st.MergedAt == nil) != (st.MergedBy == "") {
			return apperr.Invalid("state.merged_by goes with state.merged_at")
		}
		if st.MergedBy != "" && st.MergedBy != MergedByUser && st.MergedBy != MergedByBot {
			return apperr.Invalid("state.merged_by must be user or bot")
		}
		if st.MergedAt != nil && st.ClosedAt == nil {
			return apperr.Invalid("a merged pull request is closed: state.closed_at is required")
		}
	default:
		rv := in.Review
		if rv.ID < 1 {
			return apperr.Invalid("review.id must be positive")
		}
		valid := false
		for _, s := range domain.ReviewStates {
			valid = valid || rv.State == s
		}
		if !valid {
			return apperr.Invalid("review.state must be approved, changes_requested, commented, or dismissed")
		}
		if rv.SubmittedAt.IsZero() {
			return apperr.Invalid("review.submitted_at is required")
		}
	}
	return nil
}

// eventTimes lists an event's times for the bounds check.
func eventTimes(in PREvent) []*time.Time {
	if in.Review != nil {
		return []*time.Time{&in.Review.SubmittedAt}
	}
	return []*time.Time{&in.State.At, in.State.ReadyAt, in.State.ClosedAt, in.State.MergedAt}
}

// RecordPullRequestEvent applies one GitHub event to a run pull request in
// the principal's org. The pull request must be one the coordinator queued:
// its project and branch match a row, and the number matches once the App
// has acked the row. Anything else is 404. Events apply in GitHub's order
// whatever order they arrive in, and a repeat changes nothing.
func (s *Service) RecordPullRequestEvent(ctx context.Context, p auth.Principal, in PREvent) (PREventResult, error) {
	if err := checkPREvent(in); err != nil {
		return PREventResult{}, err
	}
	var res PREventResult
	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		now := s.clock.Now()
		var sessionID, intentID uuid.UUID
		var number *int
		var created time.Time
		var readyAt, mergedAt, githubAt *time.Time
		var autoMerge *bool
		err := tx.QueryRow(ctx, `
			SELECT session_id, intent_id, number, created_at, ready_at, merged_at, github_at, auto_merge
			FROM run_pull_requests WHERE org_id = $1 AND project_id = $2 AND branch = $3
			ORDER BY created_at DESC LIMIT 1 FOR UPDATE`, p.OrgID, in.ProjectID, in.Branch).
			Scan(&sessionID, &intentID, &number, &created, &readyAt, &mergedAt, &githubAt, &autoMerge)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && number != nil && *number != in.Number {
			return apperr.NotFound("pull request")
		}
		if err != nil {
			return fmt.Errorf("runners: read pull request: %w", err)
		}
		for _, t := range eventTimes(in) {
			if t != nil && (t.Before(created.Add(-prEventSkew)) || t.After(now.Add(prEventSkew))) {
				return apperr.Invalid("event times must fall between the run's finish and now")
			}
		}
		if in.Review != nil {
			res.Applied, err = recordReview(ctx, tx, sessionID, in.Review)
			return err
		}
		if mergedAt != nil {
			return nil
		}
		st := in.State
		ready := readyAt
		if st.ReadyAt != nil && (ready == nil || st.ReadyAt.Before(*ready)) {
			ready = st.ReadyAt
		}
		if st.MergedAt == nil && githubAt != nil && st.At.Before(*githubAt) {
			// An older state. Only an earlier ready time still counts.
			if ready == readyAt {
				return nil
			}
			res.Applied = true
			_, err := tx.Exec(ctx, `UPDATE run_pull_requests SET ready_at = $2 WHERE session_id = $1`, sessionID, ready)
			return err
		}
		at := st.At
		if githubAt != nil && githubAt.After(at) {
			at = *githubAt
		}
		var kind *string
		if st.MergedAt != nil {
			k := domain.MergeOther
			switch {
			case st.AutoMerge || autoMerge != nil && *autoMerge:
				k = domain.MergeAuto
			case st.MergedBy == MergedByUser:
				k = domain.MergeHuman
			}
			ks := string(k)
			kind = &ks
		}
		tag, err := tx.Exec(ctx, `
			UPDATE run_pull_requests SET ready_at = $2, closed_at = $3, merged_at = $4, merge_kind = $5,
				auto_merge = $6, github_at = $7
			WHERE session_id = $1 AND (ready_at, closed_at, merged_at, merge_kind, auto_merge, github_at)
				IS DISTINCT FROM ($2, $3, $4, $5, $6, $7)`,
			sessionID, ready, st.ClosedAt, st.MergedAt, kind, st.AutoMerge, at)
		if err != nil {
			return fmt.Errorf("runners: record pull request event: %w", err)
		}
		res.Applied = tag.RowsAffected() == 1
		if kind == nil {
			return nil
		}
		var l audit.Log
		l.Add(audit.Entry{At: now, Actor: p.Actor(), Action: "run.pull_request", ProjectID: &in.ProjectID,
			TargetKind: "intent", TargetID: intentID.String(), Detail: map[string]any{
				"session_id": sessionID.String(), "branch": in.Branch, "number": in.Number,
				"outcome": "merged", "merge_kind": *kind,
			}})
		return l.Flush(ctx, tx)
	})
	if err != nil {
		return PREventResult{}, err
	}
	return res, nil
}

// recordReview keeps one review. A repeat changes nothing, except that a
// dismissal replaces the state it dismissed.
func recordReview(ctx context.Context, tx pgx.Tx, sessionID uuid.UUID, rv *PRReviewEvent) (bool, error) {
	tag, err := tx.Exec(ctx, `
		INSERT INTO run_pr_reviews (review_id, session_id, org_id, project_id, state, submitted_at)
		SELECT $2, r.session_id, r.org_id, r.project_id, $3, $4 FROM run_pull_requests r
		WHERE r.session_id = $1
		  AND ((SELECT count(*) FROM run_pr_reviews WHERE session_id = $1) < $5
		    OR EXISTS (SELECT 1 FROM run_pr_reviews WHERE review_id = $2))
		ON CONFLICT (review_id) DO UPDATE SET state = 'dismissed'
		WHERE excluded.state = 'dismissed' AND run_pr_reviews.state <> 'dismissed'
		  AND run_pr_reviews.session_id = excluded.session_id`,
		sessionID, rv.ID, string(rv.State), rv.SubmittedAt, MaxPRReviews)
	if err != nil {
		return false, fmt.Errorf("runners: record review: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}
