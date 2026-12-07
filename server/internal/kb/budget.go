// SPDX-License-Identifier: Apache-2.0

package kb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/oneline"
	"zentri.dev/zentri/server/internal/store"
)

// MaxServedItems bounds the items one session's usage lists. Serves past it
// count in the totals only, so a session's rows stay bounded however long
// it runs.
const MaxServedItems = 200

// servedTitleRunes caps a served item's title. A question's title is its
// text, which may be long.
const servedTitleRunes = 120

// Reader is the session knowledge-base text is served to.
type Reader struct {
	SessionID uuid.UUID
	OrgID     uuid.UUID
	ProjectID uuid.UUID
}

// Budget is how many bytes of results a session may receive and has
// received. The limit is the project's current setting, so a lead's change
// applies to running sessions at their next search.
type Budget struct {
	LimitBytes int64 `json:"limit_bytes"`
	UsedBytes  int64 `json:"used_bytes"`
}

// Remaining is what the session may still receive.
func (b Budget) Remaining() int64 { return max(b.LimitBytes-b.UsedBytes, 0) }

// SessionResults is a search answered to a session. More says the search
// found more than the reply or the budget let through. Note says why
// results were held back by the budget.
type SessionResults struct {
	Results []Result `json:"results"`
	More    bool     `json:"more"`
	Budget  Budget   `json:"budget"`
	Note    string   `json:"note,omitempty"`
}

// ServedItem is one item a session received, with every serve of it
// summed.
type ServedItem struct {
	Kind          Kind      `json:"kind"`
	ID            uuid.UUID `json:"id"`
	Title         string    `json:"title"`
	Bytes         int64     `json:"bytes"`
	Times         int       `json:"times"`
	FirstServedAt time.Time `json:"first_served_at"`
	LastServedAt  time.Time `json:"last_served_at"`
}

// Usage is what went into a session from the knowledge base, newest serve
// first.
type Usage struct {
	SessionID uuid.UUID `json:"session_id"`
	Budget
	Items []ServedItem `json:"items"`
	// UnlistedServes counts serves after Items reached MaxServedItems.
	UnlistedServes int `json:"unlisted_serves"`
}

// SearchFor runs r's search within r's budget. It refuses without
// searching once the budget is spent, so a session cannot spend the
// embedder and the database on searches it cannot receive. room, when
// positive, bounds the bytes of results that fit the caller's reply.
// Results are cut from the end, so what is served is always the best
// ranked.
func (s *Service) SearchFor(ctx context.Context, r Reader, sq SearchQuery, room int) (SessionResults, error) {
	kinds, err := sq.check()
	if err != nil {
		return SessionResults{}, err
	}
	b, err := s.budget(ctx, r)
	if err != nil {
		return SessionResults{}, err
	}
	if b.Remaining() == 0 {
		return SessionResults{Results: []Result{}, Budget: b, Note: spentNote(b, -1)}, nil
	}
	list, err := s.search(ctx, r.ProjectID, sq, kinds)
	if err != nil {
		return SessionResults{}, err
	}
	sizes := make([]int64, len(list))
	fit := len(list)
	used := 0
	for i, res := range list {
		raw, err := json.Marshal(res)
		if err != nil {
			return SessionResults{}, fmt.Errorf("kb: encode result: %w", err)
		}
		sizes[i] = int64(len(raw))
		if room > 0 && fit == len(list) {
			if used+len(raw) > room {
				fit = i
			}
			used += len(raw) + 1
		}
	}
	served, b, err := s.serve(ctx, r, list[:fit], sizes[:fit])
	if err != nil {
		return SessionResults{}, err
	}
	out := SessionResults{Results: served, More: len(served) < len(list), Budget: b}
	if len(served) < fit {
		out.Note = spentNote(b, fit-len(served))
	}
	return out, nil
}

func spentNote(b Budget, held int) string {
	what := "so nothing was searched"
	if held >= 0 {
		what = fmt.Sprintf("so %d more results were held back", held)
	}
	return fmt.Sprintf("This session's knowledge-base budget is spent (%d of %d bytes), %s. "+
		"This is not an error: plan with what you have, or ask a person if you need more. "+
		"A lead raises the budget with zt context budget set.", b.UsedBytes, b.LimitBytes, what)
}

// budget reads r's budget without locking.
func (s *Service) budget(ctx context.Context, r Reader) (Budget, error) {
	var b Budget
	err := s.db.QueryRow(ctx, `
		SELECT p.context_budget_bytes, coalesce(u.used_bytes, 0)
		FROM projects p LEFT JOIN session_context_usage u ON u.session_id = $1
		WHERE p.id = $2`, r.SessionID, r.ProjectID).Scan(&b.LimitBytes, &b.UsedBytes)
	if errors.Is(err, pgx.ErrNoRows) {
		return Budget{}, apperr.NotFound("project")
	}
	if err != nil {
		return Budget{}, fmt.Errorf("kb: budget: %w", err)
	}
	return b, nil
}

// serve charges r for the longest prefix of list that fits its remaining
// budget, records each item, and returns that prefix. The usage row is
// locked for the whole charge, so two searches at once cannot both spend
// the same remainder.
func (s *Service) serve(ctx context.Context, r Reader, list []Result, sizes []int64) ([]Result, Budget, error) {
	var (
		b      Budget
		served []Result
	)
	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		served = served[:0]
		now := s.clock.Now()
		if _, err := tx.Exec(ctx, `
			INSERT INTO session_context_usage (session_id, org_id, project_id, used_bytes, unlisted_serves, updated_at)
			VALUES ($1, $2, $3, 0, 0, $4) ON CONFLICT (session_id) DO NOTHING`,
			r.SessionID, r.OrgID, r.ProjectID, now); err != nil {
			return fmt.Errorf("kb: usage row: %w", err)
		}
		var listed int
		if err := tx.QueryRow(ctx, `
			SELECT p.context_budget_bytes, u.used_bytes,
			       (SELECT count(*) FROM session_context_items i WHERE i.session_id = u.session_id)
			FROM session_context_usage u JOIN projects p ON p.id = u.project_id
			WHERE u.session_id = $1 FOR UPDATE OF u`, r.SessionID).Scan(&b.LimitBytes, &b.UsedBytes, &listed); err != nil {
			return fmt.Errorf("kb: lock usage: %w", err)
		}
		left, spent := b.Remaining(), int64(0)
		for i, res := range list {
			if sizes[i] > left-spent {
				break
			}
			spent += sizes[i]
			served = append(served, res)
		}
		if len(served) == 0 {
			return nil
		}
		unlisted := 0
		for i, res := range served {
			tag, err := tx.Exec(ctx, `
				UPDATE session_context_items SET bytes = bytes + $4, times = times + 1, last_served_at = $5
				WHERE session_id = $1 AND kind = $2 AND item_id = $3`, r.SessionID, res.Kind, res.ID, sizes[i], now)
			if err != nil {
				return fmt.Errorf("kb: record item: %w", err)
			}
			switch {
			case tag.RowsAffected() > 0:
			case listed < MaxServedItems:
				if _, err := tx.Exec(ctx, `
					INSERT INTO session_context_items (session_id, kind, item_id, bytes, times, first_served_at, last_served_at)
					VALUES ($1, $2, $3, $4, 1, $5, $5)`, r.SessionID, res.Kind, res.ID, sizes[i], now); err != nil {
					return fmt.Errorf("kb: record item: %w", err)
				}
				listed++
			default:
				unlisted++
			}
		}
		b.UsedBytes += spent
		_, err := tx.Exec(ctx, `
			UPDATE session_context_usage SET used_bytes = used_bytes + $2, unlisted_serves = unlisted_serves + $3, updated_at = $4
			WHERE session_id = $1`, r.SessionID, spent, unlisted, now)
		if err != nil {
			return fmt.Errorf("kb: charge: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, Budget{}, err
	}
	if served == nil {
		served = []Result{}
	}
	return served, b, nil
}

// usageItemsSQL lists a session's items with their titles, read from each
// item's source in the session's project ($2). An item whose source left
// the project, or never was in it, shows no title.
const usageItemsSQL = `
	SELECT i.kind, i.item_id, coalesce(t.title, ''), i.bytes, i.times, i.first_served_at, i.last_served_at
	FROM session_context_items i
	LEFT JOIN LATERAL (
		SELECT d.title FROM decisions d WHERE i.kind = 'decision' AND d.id = i.item_id AND d.project_id = $2
		UNION ALL
		SELECT q.text FROM questions q WHERE i.kind = 'question' AND q.id = i.item_id AND q.project_id = $2
		UNION ALL
		SELECT p.title FROM prd_revisions p WHERE i.kind = 'prd' AND p.id = i.item_id AND p.project_id = $2
		UNION ALL
		SELECT c.title FROM context_documents c WHERE i.kind = 'document' AND c.id = i.item_id AND c.project_id = $2
	) t ON true
	WHERE i.session_id = $1
	ORDER BY i.last_served_at DESC, i.kind, i.item_id`

// Usage reads what went into r's session. Callers authorize on the session
// first. A session that never searched has used nothing.
func (s *Service) Usage(ctx context.Context, r Reader) (Usage, error) {
	b, err := s.budget(ctx, r)
	if err != nil {
		return Usage{}, err
	}
	u := Usage{SessionID: r.SessionID, Budget: b}
	err = s.db.QueryRow(ctx, `SELECT unlisted_serves FROM session_context_usage WHERE session_id = $1`, r.SessionID).
		Scan(&u.UnlistedServes)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return Usage{}, fmt.Errorf("kb: usage: %w", err)
	}
	rows, err := s.db.Query(ctx, usageItemsSQL, r.SessionID, r.ProjectID)
	if err != nil {
		return Usage{}, fmt.Errorf("kb: usage items: %w", err)
	}
	u.Items, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (ServedItem, error) {
		var it ServedItem
		err := row.Scan(&it.Kind, &it.ID, &it.Title, &it.Bytes, &it.Times, &it.FirstServedAt, &it.LastServedAt)
		it.Title = oneline.Truncate(oneline.Clean(it.Title), servedTitleRunes)
		return it, err
	})
	if err != nil {
		return Usage{}, fmt.Errorf("kb: usage items: %w", err)
	}
	if u.Items == nil {
		u.Items = []ServedItem{}
	}
	return u, nil
}
