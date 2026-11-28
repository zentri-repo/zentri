// SPDX-License-Identifier: Apache-2.0

// Package projects stores projects. A project is one repository that
// sessions work on, and the scope of file claims.
package projects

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
	"zentri.dev/zentri/server/internal/clock"
	"zentri.dev/zentri/server/internal/store"
)

// nameFormat mirrors the projects_name_format constraint.
var nameFormat = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// Project is one repository.
type Project struct {
	ID    uuid.UUID `json:"id"`
	OrgID uuid.UUID `json:"org_id"`
	Name  string    `json:"name"`
	// CaseInsensitivePaths folds path case before claims compare paths, for
	// repositories checked out on case-insensitive filesystems.
	CaseInsensitivePaths bool `json:"case_insensitive_paths"`
	// EditsFailOpen lets an agent's edit go ahead when the coordinator
	// cannot be reached. Off, the edit is refused (ADR-0007).
	EditsFailOpen bool      `json:"edits_fail_open"`
	CreatedAt     time.Time `json:"created_at"`
}

// Settings are the switches a project is created with.
type Settings struct {
	CaseInsensitivePaths bool
	EditsFailOpen        bool
}

// Service stores projects.
type Service struct {
	db    store.DB
	clock clock.Clock
}

// NewService returns a project service.
func NewService(db store.DB, c clock.Clock) *Service { return &Service{db: db, clock: c} }

const columns = `id, org_id, name, case_insensitive_paths, edits_fail_open, created_at`

func scan(row pgx.Row) (Project, error) {
	var p Project
	err := row.Scan(&p.ID, &p.OrgID, &p.Name, &p.CaseInsensitivePaths, &p.EditsFailOpen, &p.CreatedAt)
	return p, err
}

// Create adds a project to an org.
func (s *Service) Create(ctx context.Context, actor audit.Actor, orgID uuid.UUID, name string, set Settings) (Project, error) {
	if !nameFormat.MatchString(name) {
		return Project{}, apperr.Invalid("name must match " + nameFormat.String())
	}
	var p Project
	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		now := s.clock.Now()
		var err error
		p, err = scan(tx.QueryRow(ctx, `
			INSERT INTO projects (id, org_id, name, case_insensitive_paths, edits_fail_open, created_at)
			VALUES ($1, $2, $3, $4, $5, $6) RETURNING `+columns,
			store.NewID(), orgID, name, set.CaseInsensitivePaths, set.EditsFailOpen, now))
		if store.UniqueViolation(err, "projects_name_unique") {
			return apperr.Conflict("name_taken", "a project with that name already exists")
		}
		if err != nil {
			return fmt.Errorf("projects: insert: %w", err)
		}
		var l audit.Log
		l.Add(audit.Entry{At: now, Actor: actor, Action: "project.create", ProjectID: &p.ID,
			TargetKind: "project", TargetID: p.ID.String(),
			Detail: map[string]any{"name": name, "case_insensitive_paths": set.CaseInsensitivePaths,
				"edits_fail_open": set.EditsFailOpen}})
		return l.Flush(ctx, tx)
	})
	return p, err
}

// SetEditsFailOpen turns fail-open edits on or off for a project. Callers
// authorize on the project first. Setting the current value again is
// allowed and audited like a change.
func (s *Service) SetEditsFailOpen(ctx context.Context, actor audit.Actor, id uuid.UUID, on bool) (Project, error) {
	var p Project
	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		now := s.clock.Now()
		var err error
		p, err = scan(tx.QueryRow(ctx, `UPDATE projects SET edits_fail_open = $2 WHERE id = $1 RETURNING `+columns, id, on))
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.NotFound("project")
		}
		if err != nil {
			return fmt.Errorf("projects: update: %w", err)
		}
		var l audit.Log
		l.Add(audit.Entry{At: now, Actor: actor, Action: "project.update", ProjectID: &p.ID,
			TargetKind: "project", TargetID: p.ID.String(), Detail: map[string]any{"edits_fail_open": on}})
		return l.Flush(ctx, tx)
	})
	return p, err
}

// Get returns a project by ID, from any org. Callers authorize on its OrgID.
func (s *Service) Get(ctx context.Context, id uuid.UUID) (Project, error) {
	p, err := scan(s.db.QueryRow(ctx, `SELECT `+columns+` FROM projects WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Project{}, apperr.NotFound("project")
	}
	return p, err
}

// List returns an org's projects by name.
func (s *Service) List(ctx context.Context, orgID uuid.UUID) ([]Project, error) {
	rows, err := s.db.Query(ctx, `SELECT `+columns+` FROM projects WHERE org_id = $1 ORDER BY name LIMIT 1000`, orgID)
	if err != nil {
		return nil, fmt.Errorf("projects: list: %w", err)
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Project, error) { return scan(r) })
}
