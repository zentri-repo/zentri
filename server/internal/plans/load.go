// SPDX-License-Identifier: Apache-2.0

package plans

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/pkg/symbols"
	"zentri.dev/zentri/server/internal/overlap"
)

// maxCandidates bounds the symbol rows one match reads. Exact and closest
// matches sort first, so a cut drops the weakest.
const maxCandidates = 500

// maxClaims bounds the claim rows one plan match reads.
const maxClaims = 1000

// live lists the other active sessions of a project. $1 is the project and
// $2 the sender.
const live = `
	live AS (
		SELECT s.id, u.handle FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.project_id = $1 AND s.id <> $2 AND s.ended_at IS NULL
	)`

// candidates loads the symbols of other active sessions, from their latest
// snapshots and current plans, that have the same kind as one of ours and an
// equal or trigram-similar normalized name. The trigram index serves the
// "%" test at overlap.NearDuplicateSimilarity, which the transaction sets.
func candidates(ctx context.Context, tx pgx.Tx, projectID, me uuid.UUID, mine []overlap.Symbol) ([]overlap.Candidate, error) {
	if len(mine) == 0 {
		return nil, nil
	}
	if _, err := tx.Exec(ctx, `SELECT set_config('pg_trgm.similarity_threshold', $1, true)`,
		strconv.FormatFloat(overlap.NearDuplicateSimilarity, 'f', -1, 64)); err != nil {
		return nil, fmt.Errorf("plans: trigram threshold: %w", err)
	}
	kinds, norms := make([]string, len(mine)), make([]string, len(mine))
	for i, s := range mine {
		kinds[i], norms[i] = string(s.Kind), s.Normalized
	}
	rows, err := tx.Query(ctx, `
		WITH`+live+`,
		snap AS (
			SELECT DISTINCT ON (ss.session_id) ss.session_id, ss.id
			FROM session_snapshots ss JOIN live ON live.id = ss.session_id
			ORDER BY ss.session_id, ss.created_at DESC, ss.id DESC
		),
		cur AS (
			SELECT DISTINCT ON (p.session_id) p.session_id, p.symbols
			FROM plans p JOIN live ON live.id = p.session_id
			ORDER BY p.session_id, p.created_at DESC, p.id DESC
		),
		mine AS (
			SELECT (m.ord - 1)::int AS i, m.kind, m.normalized
			FROM unnest($3::text[], $4::text[]) WITH ORDINALITY AS m (kind, normalized, ord)
		)
		SELECT mine.i, live.id, live.handle, 'snapshot', sy.kind, sy.name, sy.normalized, sy.path,
		       similarity(sy.normalized, mine.normalized) AS sim
		FROM mine
		JOIN session_symbols sy ON sy.project_id = $1 AND sy.kind = mine.kind
		     AND (sy.normalized = mine.normalized OR sy.normalized % mine.normalized)
		JOIN snap ON snap.id = sy.snapshot_id
		JOIN live ON live.id = snap.session_id
		UNION ALL
		SELECT mine.i, live.id, live.handle, 'plan', ps.kind, ps.name, ps.normalized, '',
		       similarity(ps.normalized, mine.normalized)
		FROM cur
		JOIN live ON live.id = cur.session_id
		CROSS JOIN LATERAL jsonb_to_recordset(cur.symbols) AS ps (kind text, name text, normalized text)
		JOIN mine ON ps.kind = mine.kind AND (ps.normalized = mine.normalized OR ps.normalized % mine.normalized)
		ORDER BY sim DESC, 3, 2, 6, 8
		LIMIT $5`, projectID, me, kinds, norms, maxCandidates)
	if err != nil {
		return nil, fmt.Errorf("plans: candidates: %w", err)
	}
	defer rows.Close()
	var out []overlap.Candidate
	for rows.Next() {
		var c overlap.Candidate
		var source, kind string
		if err := rows.Scan(&c.Mine, &c.SessionID, &c.UserHandle, &source, &kind, &c.Symbol.Name,
			&c.Symbol.Normalized, &c.Symbol.Path, &c.Similarity); err != nil {
			return nil, fmt.Errorf("plans: scan candidate: %w", err)
		}
		c.Source, c.Symbol.Kind = overlap.Source(source), symbols.Kind(kind)
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("plans: candidates: %w", err)
	}
	return out, nil
}

// claims loads the live claims of other active sessions that a plan's files
// cover: the same path, or a path under one of its directories.
func claims(ctx context.Context, tx pgx.Tx, projectID, me uuid.UUID, files []string, now time.Time) ([]overlap.Claim, error) {
	if len(files) == 0 {
		return nil, nil
	}
	exact, dirs := []string{}, []string{}
	for _, f := range files {
		if strings.HasSuffix(f, "/") {
			dirs = append(dirs, f)
		} else {
			exact = append(exact, f)
		}
	}
	rows, err := tx.Query(ctx, `
		WITH`+live+`
		SELECT c.session_id, live.handle, c.path
		FROM file_claims c JOIN live ON live.id = c.session_id
		WHERE c.project_id = $1 AND c.released_at IS NULL AND c.expires_at > $3
		  AND (c.path = ANY($4::text[]) OR EXISTS (SELECT 1 FROM unnest($5::text[]) AS d (dir) WHERE starts_with(c.path, d.dir)))
		ORDER BY live.handle, c.session_id, c.path
		LIMIT $6`, projectID, me, now, exact, dirs, maxClaims)
	if err != nil {
		return nil, fmt.Errorf("plans: claims: %w", err)
	}
	defer rows.Close()
	var out []overlap.Claim
	for rows.Next() {
		var c overlap.Claim
		if err := rows.Scan(&c.SessionID, &c.UserHandle, &c.Path); err != nil {
			return nil, fmt.Errorf("plans: scan claim: %w", err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("plans: claims: %w", err)
	}
	return out, nil
}

// otherPlans loads the current plans of other active sessions, each with
// the cosine similarity of its summary to vec when both were embedded by
// model. vec is nil when this plan's summary has no embedding.
func otherPlans(ctx context.Context, tx pgx.Tx, projectID, me uuid.UUID, vec *string, model string) ([]overlap.OtherPlan, error) {
	rows, err := tx.Query(ctx, `
		WITH`+live+`,
		cur AS (
			SELECT DISTINCT ON (p.session_id) p.session_id, p.files, p.embedding, p.embedding_model
			FROM plans p JOIN live ON live.id = p.session_id
			ORDER BY p.session_id, p.created_at DESC, p.id DESC
		)
		SELECT cur.session_id, live.handle, cur.files,
		       CASE WHEN $3::text IS NOT NULL AND cur.embedding IS NOT NULL AND cur.embedding_model = $4
		            THEN 1 - (cur.embedding <=> $3::text::vector) END
		FROM cur JOIN live ON live.id = cur.session_id
		ORDER BY live.handle, cur.session_id`, projectID, me, vec, model)
	if err != nil {
		return nil, fmt.Errorf("plans: other plans: %w", err)
	}
	defer rows.Close()
	var out []overlap.OtherPlan
	for rows.Next() {
		var o overlap.OtherPlan
		if err := rows.Scan(&o.SessionID, &o.UserHandle, &o.Files, &o.Similarity); err != nil {
			return nil, fmt.Errorf("plans: scan plan: %w", err)
		}
		out = append(out, o)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("plans: other plans: %w", err)
	}
	return out, nil
}
