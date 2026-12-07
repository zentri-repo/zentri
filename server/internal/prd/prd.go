// SPDX-License-Identifier: Apache-2.0

// Package prd stores each revision of an intent's product requirements
// document (ADR-0009, section 6). A revision names the revision it was
// written on, so two writers never overwrite each other silently. Revisions
// are never changed. The newest one is the PRD.
package prd

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/audit"
	"zentri.dev/zentri/server/internal/auth"
	"zentri.dev/zentri/server/internal/clock"
	"zentri.dev/zentri/server/internal/intents"
	"zentri.dev/zentri/server/internal/secretscan"
	"zentri.dev/zentri/server/internal/store"
)

// Limits on a revision.
const (
	MaxTitleBytes = 200
	MaxBodyBytes  = 32 << 10
)

// lockNamespace is the first key of the per-intent write lock ("zprd").
const lockNamespace int32 = 0x7a707264

// UserRef names a user.
type UserRef struct {
	ID     uuid.UUID `json:"id"`
	Handle string    `json:"handle"`
}

// PRD is one revision of an intent's PRD.
type PRD struct {
	ID        uuid.UUID `json:"id"`
	ProjectID uuid.UUID `json:"project_id"`
	IntentID  uuid.UUID `json:"intent_id"`
	Revision  int       `json:"revision"`
	Title     string    `json:"title"`
	Body      string    `json:"body"`
	SessionID uuid.UUID `json:"session_id"`
	Author    UserRef   `json:"author"`
	Redacted  bool      `json:"redacted"`
	CreatedAt time.Time `json:"created_at"`
}

// Input is a new revision as a session writes it. BaseRevision is the
// revision it was written on: 0 for the first.
type Input struct {
	Title        string `json:"title"`
	Body         string `json:"body"`
	BaseRevision int    `json:"base_revision"`
}

// Service writes and reads PRD revisions.
type Service struct {
	db      store.DB
	clock   clock.Clock
	intents *intents.Service
	log     *slog.Logger
}

// NewService returns a PRD service. It embeds each revision with in's model,
// so zentri_search_context ranks PRDs by meaning (ADR-0024); a nil in
// stores none. A nil log discards.
func NewService(db store.DB, c clock.Clock, in *intents.Service, log *slog.Logger) *Service {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Service{db: db, clock: c, intents: in, log: log}
}

func unprocessable(format string, a ...any) error {
	return apperr.Unprocessable(fmt.Sprintf(format, a...))
}

func text(s string) bool {
	return utf8.ValidString(s) && strings.IndexByte(s, 0) < 0 && strings.TrimSpace(s) != ""
}

func check(in Input) (title, body string, redacted []string, err error) {
	switch {
	case len(in.Title) == 0 || len(in.Title) > MaxTitleBytes || !text(in.Title) || strings.ContainsAny(in.Title, "\r\n"):
		return "", "", nil, unprocessable("title must be one line of 1 to %d bytes", MaxTitleBytes)
	case len(in.Body) == 0 || len(in.Body) > MaxBodyBytes || !text(in.Body):
		return "", "", nil, unprocessable("body must be 1 to %d bytes of text that is not blank", MaxBodyBytes)
	case in.BaseRevision < 0:
		return "", "", nil, unprocessable("base_revision must be 0 or more")
	}
	title, k1 := secretscan.Redact(in.Title)
	body, k2 := secretscan.Redact(in.Body)
	return title, body, append(k1, k2...), nil
}

// Update stores a new revision of the PRD of sessionID's intent. It is 422
// when the session has no intent, and 409 stale_revision, naming the latest
// revision, when BaseRevision is not the latest. caller is the session's
// principal, already authorized for prd.update.
func (s *Service) Update(ctx context.Context, caller auth.Principal, sessionID uuid.UUID, in Input) (PRD, error) {
	title, body, redacted, err := check(in)
	if err != nil {
		return PRD{}, err
	}
	var (
		projectID uuid.UUID
		intentID  *uuid.UUID
		authorID  uuid.UUID
		ended     *time.Time
	)
	err = s.db.QueryRow(ctx, `SELECT project_id, intent_id, user_id, ended_at FROM sessions WHERE id = $1`, sessionID).
		Scan(&projectID, &intentID, &authorID, &ended)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return PRD{}, apperr.NotFound("session")
	case err != nil:
		return PRD{}, fmt.Errorf("prd: session: %w", err)
	case ended != nil:
		return PRD{}, apperr.Conflict("session_ended", "the session has ended")
	case intentID == nil:
		return PRD{}, apperr.Unprocessable("the session has no intent, so there is no PRD to write; start the work with zt start")
	}

	// The embedding runs before the transaction, on redacted text. A failure
	// only costs ranking by meaning, so the revision is stored without one.
	var vec, model *string
	if s.intents != nil {
		if v, m, err := s.intents.EmbedText(ctx, title+"\n"+body); err != nil {
			s.log.WarnContext(ctx, "prd: embedding failed; trigram search only", "session_id", sessionID, "err", err)
		} else {
			vec, model = &v, &m
		}
	}

	id := store.NewID()
	err = store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		now := s.clock.Now()
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1::int4, hashtext($2::text))`, lockNamespace, intentID.String()); err != nil {
			return fmt.Errorf("prd: lock: %w", err)
		}
		var latest int
		if err := tx.QueryRow(ctx, `SELECT coalesce(max(revision), 0) FROM prd_revisions WHERE intent_id = $1`, *intentID).
			Scan(&latest); err != nil {
			return fmt.Errorf("prd: latest: %w", err)
		}
		if in.BaseRevision != latest {
			return apperr.Conflict("stale_revision", fmt.Sprintf(
				"the PRD is at revision %d, not %d; read revision %d, merge your change into it, and send base_revision %d",
				latest, in.BaseRevision, latest, latest))
		}
		revision := latest + 1
		if _, err := tx.Exec(ctx, `
			INSERT INTO prd_revisions (id, project_id, intent_id, revision, title, body, session_id, author_id, redacted,
			                           embedding, embedding_model, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10::text::vector, $11, $12)`,
			id, projectID, *intentID, revision, title, body, sessionID, authorID, len(redacted) > 0, vec, model, now); err != nil {
			return fmt.Errorf("prd: insert: %w", err)
		}
		detail := map[string]any{"session_id": sessionID.String(), "intent_id": intentID.String(), "revision": revision}
		if len(redacted) > 0 {
			detail["redacted"] = sortedUnique(redacted)
		}
		if _, err := audit.Append(ctx, tx, audit.Entry{At: now, Actor: caller.Actor(), Action: "prd.update",
			ProjectID: &projectID, TargetKind: "prd", TargetID: id.String(), Detail: detail}); err != nil {
			return fmt.Errorf("prd: audit: %w", err)
		}
		return nil
	})
	if err != nil {
		return PRD{}, err
	}
	return s.get(ctx, `r.id = $1`, id)
}

// Get returns revision of intentID's PRD, or the latest when revision is 0.
// It is 404 when there is none.
func (s *Service) Get(ctx context.Context, intentID uuid.UUID, revision int) (PRD, error) {
	if revision < 0 {
		return PRD{}, apperr.Invalid("revision must be 1 or more")
	}
	if revision == 0 {
		return s.get(ctx, `r.intent_id = $1 ORDER BY r.revision DESC LIMIT 1`, intentID)
	}
	return s.get(ctx, `r.intent_id = $1 AND r.revision = $2`, intentID, revision)
}

func (s *Service) get(ctx context.Context, where string, args ...any) (PRD, error) {
	var p PRD
	err := s.db.QueryRow(ctx, `
		SELECT r.id, r.project_id, r.intent_id, r.revision, r.title, r.body, r.session_id, r.author_id, u.handle,
		       r.redacted, r.created_at
		FROM prd_revisions r JOIN users u ON u.id = r.author_id
		WHERE `+where, args...).Scan(&p.ID, &p.ProjectID, &p.IntentID, &p.Revision, &p.Title, &p.Body, &p.SessionID,
		&p.Author.ID, &p.Author.Handle, &p.Redacted, &p.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return PRD{}, apperr.NotFound("prd")
	}
	if err != nil {
		return PRD{}, fmt.Errorf("prd: get: %w", err)
	}
	return p, nil
}

func sortedUnique(s []string) []string {
	s = slices.Clone(s)
	slices.Sort(s)
	return slices.Compact(s)
}
