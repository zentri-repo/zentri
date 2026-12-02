// SPDX-License-Identifier: Apache-2.0

// Package plans keeps what each session says it will do, its plan, and what
// it has done so far, its snapshot, and tells sessions when either overlaps
// another session's work (ADR-0007, section 10). The matching rules live in
// package overlap. This package loads their inputs, stores the results, and
// writes the notices.
package plans

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/pkg/paths"
	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/audit"
	"zentri.dev/zentri/server/internal/clock"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/intents"
	"zentri.dev/zentri/server/internal/overlap"
	"zentri.dev/zentri/server/internal/ratelimit"
	"zentri.dev/zentri/server/internal/store"
)

// Service stores plans and snapshots and matches them.
type Service struct {
	db    store.DB
	clock clock.Clock
	// intents embeds plan summaries with the intent embedder, so a plan's
	// summary and an intent share a model and its thresholds.
	intents *intents.Service
	// docs compares symbols' doc comments (ADR-0017): the configured
	// embedder when it has a calibrated doc threshold, else the offline
	// lexical scorer.
	docs      overlap.DocScorer
	log       *slog.Logger
	plans     *ratelimit.Keyed
	snapshots *ratelimit.Keyed
}

// NewService returns a plan service.
func NewService(db store.DB, c clock.Clock, in *intents.Service, log *slog.Logger) *Service {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Service{db: db, clock: c, intents: in, docs: overlap.NewDocScorer(in.Embedder()), log: log,
		plans: ratelimit.New(ratelimit.Plans, c), snapshots: ratelimit.New(ratelimit.Snapshots, c)}
}

// sender is the session a plan or snapshot comes from.
type sender struct {
	id, projectID   uuid.UUID
	handle          string
	caseInsensitive bool
}

func (s *Service) sender(ctx context.Context, id uuid.UUID) (sender, error) {
	snd := sender{id: id}
	var ended *time.Time
	err := s.db.QueryRow(ctx, `
		SELECT s.project_id, u.handle, s.ended_at, p.case_insensitive_paths
		FROM sessions s
		JOIN users u ON u.id = s.user_id
		JOIN projects p ON p.id = s.project_id
		WHERE s.id = $1`, id).Scan(&snd.projectID, &snd.handle, &ended, &snd.caseInsensitive)
	if errors.Is(err, pgx.ErrNoRows) {
		return sender{}, apperr.NotFound("session")
	}
	if err != nil {
		return sender{}, fmt.Errorf("plans: sender: %w", err)
	}
	if ended != nil {
		return sender{}, apperr.Conflict("session_ended", "the session has ended")
	}
	return snd, nil
}

func (snd sender) pathOptions() paths.Options {
	return paths.Options{CaseInsensitive: snd.caseInsensitive}
}

func (snd sender) party() partyRef { return partyRef{SessionID: snd.id, UserHandle: snd.handle} }

// auditRedaction records that credentials were cut from what a session sent.
// It names the kinds found, never the text.
func (snd sender) auditRedaction(ctx context.Context, tx pgx.Tx, now time.Time, action, targetKind string, target uuid.UUID, kinds []string) error {
	if len(kinds) == 0 {
		return nil
	}
	_, err := audit.Append(ctx, tx, audit.Entry{At: now, Actor: audit.Actor{Kind: domain.ActorSession, ID: &snd.id},
		Action: action, ProjectID: &snd.projectID, TargetKind: targetKind, TargetID: target.String(),
		Detail: map[string]any{"kinds": kinds, "session_id": snd.id.String()}})
	if err != nil {
		return fmt.Errorf("plans: audit %s: %w", action, err)
	}
	return nil
}
