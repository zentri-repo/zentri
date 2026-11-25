// SPDX-License-Identifier: Apache-2.0

package intents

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
	"zentri.dev/zentri/server/internal/store"
)

// Override is a project's thresholds row. A nil field falls back to the
// default for the configured embedder, so switching embedders keeps a
// project on that embedder's calibrated scale unless a lead pinned a value.
type Override struct {
	DuplicateCosine *float64 `json:"duplicate_cosine"`
	PartialCosine   *float64 `json:"partial_cosine"`
	AreaJaccard     *float64 `json:"area_jaccard"`
	DedupWindowMS   *int64   `json:"dedup_window_ms"`
	DedupCosine     *float64 `json:"dedup_cosine"`
	JudgeCosine     *float64 `json:"judge_cosine"`
	TicketPatterns  []string `json:"ticket_patterns"`
}

func (o Override) apply(t Thresholds) Thresholds {
	set := func(dst *float64, v *float64) {
		if v != nil {
			*dst = *v
		}
	}
	set(&t.DuplicateCosine, o.DuplicateCosine)
	set(&t.PartialCosine, o.PartialCosine)
	set(&t.AreaJaccard, o.AreaJaccard)
	set(&t.DedupCosine, o.DedupCosine)
	set(&t.JudgeCosine, o.JudgeCosine)
	if o.DedupWindowMS != nil {
		t.DedupWindowMS = *o.DedupWindowMS
	}
	if o.TicketPatterns != nil {
		t.TicketPatterns = o.TicketPatterns
	}
	return t
}

// ThresholdsView is what a project's thresholds look like to a reader.
type ThresholdsView struct {
	Effective      Thresholds `json:"effective"`
	Defaults       Thresholds `json:"defaults"`
	Override       Override   `json:"override"`
	EmbeddingModel string     `json:"embedding_model"`
	UpdatedAt      *time.Time `json:"updated_at"`
}

func (s *Service) thresholds(ctx context.Context, q store.Querier, projectID uuid.UUID) (Thresholds, ThresholdsView, error) {
	def := DefaultsFor(s.emb.Model())
	def.TicketPatterns = []string{}
	v := ThresholdsView{Defaults: def, EmbeddingModel: s.emb.Model()}
	var o Override
	var at time.Time
	err := q.QueryRow(ctx, `
		SELECT duplicate_cosine, partial_cosine, area_jaccard, dedup_window_ms, dedup_cosine, judge_cosine,
		       ticket_patterns, updated_at
		FROM intent_thresholds WHERE project_id = $1`, projectID).
		Scan(&o.DuplicateCosine, &o.PartialCosine, &o.AreaJaccard, &o.DedupWindowMS, &o.DedupCosine, &o.JudgeCosine,
			&o.TicketPatterns, &at)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return Thresholds{}, v, fmt.Errorf("intents: thresholds: %w", err)
	default:
		v.UpdatedAt = &at
	}
	v.Override = o
	v.Effective = o.apply(def)
	return v.Effective, v, nil
}

// Thresholds returns a project's thresholds.
func (s *Service) Thresholds(ctx context.Context, projectID uuid.UUID) (ThresholdsView, error) {
	_, v, err := s.thresholds(ctx, s.db, projectID)
	return v, err
}

// SetThresholds replaces a project's override. The result must validate
// against the configured embedder's defaults.
func (s *Service) SetThresholds(ctx context.Context, caller auth.Principal, projectID uuid.UUID, o Override) (ThresholdsView, error) {
	if len(o.TicketPatterns) > MaxTicketPatterns {
		return ThresholdsView{}, apperr.Invalid(fmt.Sprintf("at most %d ticket patterns", MaxTicketPatterns))
	}
	if err := o.apply(DefaultsFor(s.emb.Model())).Validate(); err != nil {
		return ThresholdsView{}, apperr.Invalid(err.Error())
	}
	var out ThresholdsView
	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		now := s.clock.Now()
		if _, err := tx.Exec(ctx, `
			INSERT INTO intent_thresholds (project_id, duplicate_cosine, partial_cosine, area_jaccard,
				dedup_window_ms, dedup_cosine, judge_cosine, ticket_patterns, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
			ON CONFLICT (project_id) DO UPDATE SET duplicate_cosine = $2, partial_cosine = $3, area_jaccard = $4,
				dedup_window_ms = $5, dedup_cosine = $6, judge_cosine = $7, ticket_patterns = $8, updated_at = $9`,
			projectID, o.DuplicateCosine, o.PartialCosine, o.AreaJaccard, o.DedupWindowMS, o.DedupCosine,
			o.JudgeCosine, o.TicketPatterns, now); err != nil {
			return fmt.Errorf("intents: set thresholds: %w", err)
		}
		var err error
		if _, out, err = s.thresholds(ctx, tx, projectID); err != nil {
			return err
		}
		e := out.Effective
		var l audit.Log
		// Audit details carry no floats, so the values go in as text.
		l.Add(audit.Entry{At: now, Actor: caller.Actor(), Action: "intent_thresholds.update", ProjectID: &projectID,
			TargetKind: "project", TargetID: projectID.String(), Detail: map[string]any{
				"duplicate_cosine": fmt.Sprint(e.DuplicateCosine), "partial_cosine": fmt.Sprint(e.PartialCosine),
				"area_jaccard": fmt.Sprint(e.AreaJaccard), "dedup_window_ms": e.DedupWindowMS,
				"dedup_cosine": fmt.Sprint(e.DedupCosine), "judge_cosine": fmt.Sprint(e.JudgeCosine),
				"ticket_patterns": e.TicketPatterns,
			}})
		return l.Flush(ctx, tx)
	})
	return out, err
}
