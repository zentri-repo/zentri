// SPDX-License-Identifier: Apache-2.0

package retro

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/store"
)

// maxRows bounds each kind of row Load reads, newest first, so a noisy
// session cannot make it read without end. Build drops the oldest anyway.
const maxRows = 200

// Load reads the facts of sessionID: its questions and answers, its own
// side of claim conflicts and unclaimed edits, the failed merge checks of
// its pull request, and its latest snapshot's paths. Outcome is the
// session's status; Finish passes the run's outcome instead.
func Load(ctx context.Context, q store.Querier, sessionID uuid.UUID) (Facts, error) {
	f := Facts{SessionID: sessionID}
	var created time.Time
	err := q.QueryRow(ctx, `SELECT project_id, status, skills_version, created_at FROM sessions WHERE id = $1`, sessionID).
		Scan(&f.ProjectID, &f.Outcome, &f.SkillsVersion, &created)
	if errors.Is(err, pgx.ErrNoRows) {
		return Facts{}, apperr.NotFound("session")
	}
	if err != nil {
		return Facts{}, fmt.Errorf("retro: session: %w", err)
	}
	if err := q.QueryRow(ctx, `
		SELECT count(*), coalesce((SELECT paths FROM session_snapshots WHERE session_id = $1
		                           ORDER BY created_at DESC, id DESC LIMIT 1), '{}')
		FROM session_snapshots WHERE session_id = $1`, sessionID).Scan(&f.Snapshots, &f.Files); err != nil {
		return Facts{}, fmt.Errorf("retro: snapshots: %w", err)
	}
	read := func(what, sql string, scan func(pgx.CollectableRow) (Item, error), args ...any) error {
		rows, err := q.Query(ctx, sql, args...)
		if err != nil {
			return fmt.Errorf("retro: %s: %w", what, err)
		}
		items, err := pgx.CollectRows(rows, scan)
		if err != nil {
			return fmt.Errorf("retro: %s: %w", what, err)
		}
		f.Items = append(f.Items, items...)
		return nil
	}
	if err := read("questions", `
		SELECT q.created_at, q.text, coalesce(a.text, ''), coalesce(a.source = 'reuse', false)
		FROM questions q LEFT JOIN answers a ON a.question_id = q.id
		WHERE q.session_id = $1 ORDER BY q.created_at DESC, q.id DESC LIMIT $2`,
		func(r pgx.CollectableRow) (Item, error) {
			it := Item{Kind: KindQuestion}
			return it, r.Scan(&it.At, &it.Text, &it.Answer, &it.Repeat)
		}, sessionID, maxRows); err != nil {
		return Facts{}, err
	}
	if err := read("notices", `
		SELECT kind, created_at, payload FROM notices
		WHERE session_id = $1 AND ((kind = 'claim_conflict' AND payload->>'role' = 'requester')
		                        OR (kind = 'unclaimed_edit' AND payload->>'role' = 'editor'))
		ORDER BY created_at DESC, id DESC LIMIT $2`,
		func(r pgx.CollectableRow) (Item, error) {
			var it Item
			var raw []byte
			if err := r.Scan(&it.Kind, &it.At, &raw); err != nil {
				return it, err
			}
			var p struct {
				Paths  []string `json:"paths"`
				Holder struct {
					Handle string `json:"user_handle"`
				} `json:"holder"`
			}
			if err := json.Unmarshal(raw, &p); err != nil {
				return it, err
			}
			it.Paths, it.Holder = p.Paths, p.Holder.Handle
			return it, nil
		}, sessionID, maxRows); err != nil {
		return Facts{}, err
	}
	// The merge check names the session in its audit detail. Only checks
	// since the session began can name it.
	if err := read("checks", `
		SELECT at, detail FROM audit_log
		WHERE project_id = $1 AND action = 'automerge.check' AND at >= $3
		  AND detail->>'session_id' = $2::text AND detail->>'conclusion' <> 'success'
		ORDER BY seq DESC LIMIT $4`,
		func(r pgx.CollectableRow) (Item, error) {
			it := Item{Kind: KindFailedCheck}
			var raw []byte
			if err := r.Scan(&it.At, &raw); err != nil {
				return it, err
			}
			var d struct {
				Rules []string `json:"rules"`
			}
			if err := json.Unmarshal(raw, &d); err != nil {
				return it, err
			}
			it.Rules = d.Rules
			return it, nil
		}, f.ProjectID, sessionID, created, maxRows); err != nil {
		return Facts{}, err
	}
	return f, nil
}
