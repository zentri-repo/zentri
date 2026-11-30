// SPDX-License-Identifier: Apache-2.0

package decisions

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/secretscan"
	"zentri.dev/zentri/server/internal/store"
)

const selectDecision = `
	SELECT d.id, d.org_id, d.project_id, d.session_id, d.intent_id, d.proposed_by, up.handle,
	       d.title, d.context, d.decision, d.consequences, coalesce(d.alternatives, ''),
	       d.risk, d.risk_stated, coalesce(d.risk_reason, ''), d.status, d.supersedes, d.redacted,
	       d.created_at, d.decided_at,
	       r.id, r.reviewer_id, ur.handle, r.verdict, coalesce(r.comment, ''), r.redacted, r.created_at`

const fromDecision = `
	FROM decisions d
	JOIN users up ON up.id = d.proposed_by
	LEFT JOIN decision_reviews r ON r.decision_id = d.id
	LEFT JOIN users ur ON ur.id = r.reviewer_id`

func scanDecision(row pgx.Row, extra ...any) (Decision, error) {
	var (
		d          Decision
		rID        *uuid.UUID
		reviewerID *uuid.UUID
		reviewer   *string
		verdict    *domain.Verdict
		comment    string
		rRedacted  *bool
		rCreated   *time.Time
	)
	dest := []any{&d.ID, &d.OrgID, &d.ProjectID, &d.SessionID, &d.IntentID, &d.ProposedBy.ID, &d.ProposedBy.Handle,
		&d.Title, &d.Context, &d.Decision, &d.Consequences, &d.Alternatives,
		&d.Risk, &d.RiskStated, &d.RiskReason, &d.Status, &d.Supersedes, &d.Redacted,
		&d.CreatedAt, &d.DecidedAt,
		&rID, &reviewerID, &reviewer, &verdict, &comment, &rRedacted, &rCreated}
	if err := row.Scan(append(dest, extra...)...); err != nil {
		return Decision{}, err
	}
	if rID != nil {
		d.Review = &Review{ID: *rID, Reviewer: UserRef{ID: *reviewerID, Handle: *reviewer}, Verdict: *verdict,
			Comment: comment, Redacted: *rRedacted, CreatedAt: *rCreated}
	}
	return d, nil
}

// Get returns one decision with its review.
func (s *Service) Get(ctx context.Context, id uuid.UUID) (Decision, error) {
	return get(ctx, s.db, id)
}

func get(ctx context.Context, q store.Querier, id uuid.UUID) (Decision, error) {
	d, err := scanDecision(q.QueryRow(ctx, selectDecision+fromDecision+` WHERE d.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Decision{}, apperr.NotFound("decision")
	}
	if err != nil {
		return Decision{}, fmt.Errorf("decisions: get: %w", err)
	}
	return d, nil
}

// SearchQuery filters and ranks a project's decisions.
type SearchQuery struct {
	// Q ranks by meaning when set. Empty lists newest first.
	Q string
	// Statuses defaults to accepted and proposed.
	Statuses []domain.DecisionStatus
	// Limit defaults to DefaultSearchLimit and is at most MaxSearchLimit.
	Limit int
}

// Search returns a project's decisions. With a query, each result's Score is
// the cosine of its embedding to the query's when both come from the same
// model, and otherwise the trigram similarity of the query to its title and
// decision text. Scores of the two kinds are not comparable, so a result
// list mixes them only while a project changes models.
func (s *Service) Search(ctx context.Context, projectID uuid.UUID, sq SearchQuery) ([]Decision, error) {
	if len(sq.Statuses) == 0 {
		sq.Statuses = []domain.DecisionStatus{domain.DecisionAccepted, domain.DecisionProposed}
	}
	for _, st := range sq.Statuses {
		if !st.Valid() {
			return nil, apperr.Invalid(fmt.Sprintf("unknown status %q", st))
		}
	}
	switch {
	case sq.Limit == 0:
		sq.Limit = DefaultSearchLimit
	case sq.Limit < 0 || sq.Limit > MaxSearchLimit:
		return nil, apperr.Invalid(fmt.Sprintf("limit must be 1 to %d", MaxSearchLimit))
	}
	if len(sq.Q) > MaxQueryBytes || (sq.Q != "" && !text(sq.Q)) {
		return nil, apperr.Invalid(fmt.Sprintf("q must be at most %d bytes of text", MaxQueryBytes))
	}
	statuses := make([]string, len(sq.Statuses))
	for i, st := range sq.Statuses {
		statuses[i] = string(st)
	}

	if strings.TrimSpace(sq.Q) == "" {
		rows, err := s.db.Query(ctx, selectDecision+fromDecision+`
			WHERE d.project_id = $1 AND d.status = ANY($2)
			ORDER BY d.created_at DESC, d.id DESC LIMIT $3`, projectID, statuses, sq.Limit)
		if err != nil {
			return nil, fmt.Errorf("decisions: search: %w", err)
		}
		return collect(rows, false)
	}

	// The query may reach a hosted embedder, so it is scanned like every
	// stored field. Stored text is redacted the same way, so trigrams still
	// match.
	q, _ := secretscan.Redact(sq.Q)
	// An embedding failure falls back to trigram ranking for every row.
	var vec, model *string
	if v, m, err := s.intents.EmbedText(ctx, q); err != nil {
		s.log.WarnContext(ctx, "decisions: query embedding failed; trigram ranking only", "project_id", projectID, "err", err)
	} else {
		vec, model = &v, &m
	}
	rows, err := s.db.Query(ctx, selectDecision+`,
	       CASE WHEN $4::text IS NOT NULL AND d.embedding_model = $4
	            THEN 1 - (d.embedding <=> $3::text::vector)
	            ELSE greatest(similarity(d.title, $5), word_similarity($5, d.title || ' ' || d.decision)) END AS score
		`+fromDecision+`
		WHERE d.project_id = $1 AND d.status = ANY($2)
		ORDER BY score DESC, d.created_at DESC, d.id DESC LIMIT $6`, projectID, statuses, vec, model, q, sq.Limit)
	if err != nil {
		return nil, fmt.Errorf("decisions: search: %w", err)
	}
	return collect(rows, true)
}

func collect(rows pgx.Rows, scored bool) ([]Decision, error) {
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Decision, error) {
		if !scored {
			return scanDecision(r)
		}
		var score float64
		d, err := scanDecision(r, &score)
		d.Score = &score
		return d, err
	})
	if err != nil {
		return nil, fmt.Errorf("decisions: search: %w", err)
	}
	if out == nil {
		out = []Decision{}
	}
	return out, nil
}
