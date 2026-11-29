// SPDX-License-Identifier: Apache-2.0

package notices

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/pkg/paths"
	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/audit"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/overlap"
	"zentri.dev/zentri/server/internal/secretscan"
	"zentri.dev/zentri/server/internal/store"
)

// Note limits (ADR-0007).
const (
	// MaxNoteBytes bounds a note's text.
	MaxNoteBytes = 1024
	// MaxNotePaths bounds the paths one note may address.
	MaxNotePaths = 50
)

// NoteInput is a note and its one target: the sessions that hold Paths, or
// the session SessionID.
type NoteInput struct {
	Text      string     `json:"text"`
	Paths     []string   `json:"paths"`
	SessionID *uuid.UUID `json:"session_id"`
}

func (in NoteInput) check(from uuid.UUID) error {
	switch {
	case len(in.Text) == 0 || len(in.Text) > MaxNoteBytes:
		return apperr.Invalid(fmt.Sprintf("text must be 1 to %d bytes", MaxNoteBytes))
	case strings.TrimSpace(in.Text) == "":
		return apperr.Invalid("text must not be blank")
	case (len(in.Paths) > 0) == (in.SessionID != nil):
		return apperr.Invalid("give exactly one target: paths or session_id")
	case len(in.Paths) > MaxNotePaths:
		return apperr.Invalid(fmt.Sprintf("at most %d paths per note", MaxNotePaths))
	case in.SessionID != nil && *in.SessionID == from:
		return apperr.Invalid("a note cannot go to its own session")
	}
	return nil
}

// sender is the session a note comes from.
type sender struct {
	projectID, userID uuid.UUID
	handle            string
	ended             *time.Time
	caseInsensitive   bool
}

// Post delivers a note from one session to other active sessions in its
// project: to SessionID, or else to every session whose live claims cover
// any of Paths exactly, whose current plan covers one, or whose latest
// snapshot changes one. It never delivers to the sender. The same text from
// the same sender folds into one unacked notice. Credentials in the text are
// redacted before it is stored, and the redaction is audited without them
// (threat T18). Post returns the sessions it delivered to, which may be none.
func (s *Service) Post(ctx context.Context, from uuid.UUID, in NoteInput) ([]uuid.UUID, error) {
	if err := in.check(from); err != nil {
		return nil, err
	}
	text, redacted := secretscan.Redact(in.Text)
	if ok, _ := s.notes.Allow(from.String()); !ok {
		return nil, apperr.TooMany("note_rate_limited", "at most 10 notes a minute per session")
	}
	var to []uuid.UUID
	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		to = []uuid.UUID{}
		now := s.clock.Now()
		var snd sender
		err := tx.QueryRow(ctx, `
			SELECT s.project_id, s.user_id, u.handle, s.ended_at, p.case_insensitive_paths
			FROM sessions s
			JOIN users u ON u.id = s.user_id
			JOIN projects p ON p.id = s.project_id
			WHERE s.id = $1`, from).Scan(&snd.projectID, &snd.userID, &snd.handle, &snd.ended, &snd.caseInsensitive)
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.NotFound("session")
		}
		if err != nil {
			return fmt.Errorf("notices: note sender: %w", err)
		}
		if snd.ended != nil {
			return apperr.Conflict("session_ended", "the session has ended")
		}

		payload := map[string]any{
			"from": map[string]any{"session_id": from, "user_id": snd.userID, "user_handle": snd.handle},
			"text": text,
		}
		if in.SessionID != nil {
			if to, err = noteTarget(ctx, tx, snd.projectID, *in.SessionID); err != nil {
				return err
			}
		} else {
			want, err := notePaths(in.Paths, snd.caseInsensitive)
			if err != nil {
				return err
			}
			payload["paths"] = want
			if to, err = noteHolders(ctx, tx, snd.projectID, from, want, now); err != nil {
				return err
			}
		}
		key := DedupKey("note", from, []string{text})
		for _, id := range to {
			if err := Insert(ctx, tx, now, id, domain.NoticeNote, key, payload); err != nil {
				return err
			}
		}
		if len(redacted) > 0 {
			pid := snd.projectID
			_, err := audit.Append(ctx, tx, audit.Entry{At: now, Actor: audit.Actor{Kind: domain.ActorSession, ID: &from},
				Action: "note.redacted", ProjectID: &pid, TargetKind: "session", TargetID: from.String(),
				Detail: map[string]any{"kinds": redacted, "delivered": len(to)}})
			if err != nil {
				return fmt.Errorf("notices: audit note redaction: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return to, nil
}

// noteTarget checks that a named recipient is an active session in the
// sender's project. A session in another project reads as missing.
func noteTarget(ctx context.Context, tx pgx.Tx, projectID, id uuid.UUID) ([]uuid.UUID, error) {
	var project uuid.UUID
	var ended *time.Time
	err := tx.QueryRow(ctx, `SELECT project_id, ended_at FROM sessions WHERE id = $1`, id).Scan(&project, &ended)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && project != projectID) {
		return nil, apperr.NotFound("session")
	}
	if err != nil {
		return nil, fmt.Errorf("notices: note target: %w", err)
	}
	if ended != nil {
		return nil, apperr.Conflict("session_ended", "the target session has ended")
	}
	return []uuid.UUID{id}, nil
}

// notePaths normalizes a note's paths the way claims are, so they compare
// equal to claimed paths.
func notePaths(raw []string, caseInsensitive bool) ([]string, error) {
	out := make([]string, 0, len(raw))
	for i, p := range raw {
		n, err := paths.Normalize(p, paths.Options{CaseInsensitive: caseInsensitive})
		if err != nil {
			return nil, apperr.Invalid(fmt.Sprintf("paths[%d]: %v", i, err))
		}
		out = append(out, n)
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// noteHolders lists the other active sessions that a note on these paths
// reaches: those with a live claim on one of them, those whose current plan
// covers one (a plan directory covers the files under it), and those whose
// latest snapshot changes one.
func noteHolders(ctx context.Context, tx pgx.Tx, projectID, from uuid.UUID, want []string, now time.Time) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `
		WITH live AS (
			SELECT id FROM sessions WHERE project_id = $1 AND id <> $4 AND ended_at IS NULL),
		plan AS (
			SELECT DISTINCT ON (p.session_id) p.session_id, p.files
			FROM plans p JOIN live ON live.id = p.session_id
			ORDER BY p.session_id, p.created_at DESC, p.id DESC),
		snap AS (
			SELECT DISTINCT ON (ss.session_id) ss.session_id, ss.paths
			FROM session_snapshots ss JOIN live ON live.id = ss.session_id
			ORDER BY ss.session_id, ss.created_at DESC, ss.id DESC)
		SELECT c.session_id, false, NULL::text[]
		FROM file_claims c JOIN live ON live.id = c.session_id
		WHERE c.project_id = $1 AND c.path = ANY($2) AND c.released_at IS NULL AND c.expires_at > $3
		UNION ALL
		SELECT session_id, true, files FROM plan
		UNION ALL
		SELECT session_id, false, NULL FROM snap WHERE paths && $2`, projectID, want, now, from)
	if err != nil {
		return nil, fmt.Errorf("notices: note holders: %w", err)
	}
	// A claim or snapshot row already matched in SQL. A plan row carries its
	// files, and the plan path rule decides.
	type hit struct {
		id    uuid.UUID
		plan  bool
		files []string
	}
	hits, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (hit, error) {
		var h hit
		return h, r.Scan(&h.id, &h.plan, &h.files)
	})
	if err != nil {
		return nil, fmt.Errorf("notices: note holders: %w", err)
	}
	ids := []uuid.UUID{}
	for _, h := range hits {
		if !h.plan || slices.ContainsFunc(h.files, func(f string) bool {
			return slices.ContainsFunc(want, func(p string) bool { return overlap.PathsOverlap(f, p) })
		}) {
			ids = append(ids, h.id)
		}
	}
	slices.SortFunc(ids, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	return slices.Compact(ids), nil
}
