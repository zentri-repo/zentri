// SPDX-License-Identifier: Apache-2.0

package kb

import (
	"context"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/oneline"
	"zentri.dev/zentri/server/internal/secretscan"
)

// score is the rank of one source row, as decision search ranks: the
// cosine of its embedding to the query's when both come from the same
// model, and otherwise the trigram similarity of the query to its title and
// the first RankRunes of its text. $3 is the query vector, $4 its model, $5
// the query, and $7 RankRunes.
func score(alias, title, body string) string {
	return fmt.Sprintf(`CASE WHEN $4::text IS NOT NULL AND %[1]s.embedding_model = $4
	            THEN 1 - (%[1]s.embedding <=> $3::text::vector)
	            ELSE greatest(similarity(%[2]s, $5), word_similarity($5, %[2]s || ' ' || left(%[3]s, $7))) END`,
		alias, title, body)
}

// searchSQL ranks the four sources of project $1 that $2 names, in one
// query over the tables that own them. A question's text ranks it, since
// its embedding is of the question; its human answer is the snippet.
// Reused answers copy a human one, so they are left out as duplicates.
var searchSQL = `
	WITH hits AS (
		SELECT 'decision' AS kind, d.id, d.title, d.decision AS body, NULL::uuid AS author_id, d.created_at,
		       ` + score("d", "d.title", "d.decision") + ` AS score
		FROM decisions d
		WHERE d.project_id = $1 AND d.status = 'accepted' AND 'decision' = ANY($2)
		UNION ALL
		SELECT 'question', q.id, q.text, a.text, NULL, a.created_at,
		       ` + score("q", "q.text", "a.text") + `
		FROM questions q JOIN answers a ON a.question_id = q.id AND a.source = 'human'
		WHERE q.project_id = $1 AND q.status = 'answered' AND 'question' = ANY($2)
		UNION ALL
		SELECT 'prd', p.id, p.title, p.body, NULL, p.created_at,
		       ` + score("p", "p.title", "p.body") + `
		FROM (SELECT DISTINCT ON (intent_id) * FROM prd_revisions
		      WHERE project_id = $1 AND 'prd' = ANY($2)
		      ORDER BY intent_id, revision DESC) p
		UNION ALL
		SELECT 'document', c.id, c.title, c.body, c.author_id, c.created_at,
		       ` + score("c", "c.title", "c.body") + `
		FROM context_documents c
		WHERE c.project_id = $1 AND c.removed_at IS NULL AND 'document' = ANY($2)
	)
	SELECT h.kind, h.id, h.title, left(h.body, $8), h.score, h.author_id, u.handle, h.created_at
	FROM hits h LEFT JOIN users u ON u.id = h.author_id
	ORDER BY h.score DESC, h.created_at DESC, h.id DESC LIMIT $6`

// Search ranks projectID's knowledge base by sq.Q. Scores of the two kinds
// are not comparable, so a result list mixes them only while a project
// changes models or the embedder fails.
func (s *Service) Search(ctx context.Context, projectID uuid.UUID, sq SearchQuery) ([]Result, error) {
	kinds, err := sq.check()
	if err != nil {
		return nil, err
	}
	return s.search(ctx, projectID, sq, kinds)
}

// check validates sq, sets its default limit, and returns its kinds
// without repeats.
func (sq *SearchQuery) check() ([]string, error) {
	if len(sq.Q) > MaxQueryBytes || !text(sq.Q) {
		return nil, apperr.Invalid(fmt.Sprintf("q must be 1 to %d bytes of text", MaxQueryBytes))
	}
	switch {
	case sq.Limit == 0:
		sq.Limit = DefaultSearchLimit
	case sq.Limit < 0 || sq.Limit > MaxSearchLimit:
		return nil, apperr.Invalid(fmt.Sprintf("limit must be 1 to %d", MaxSearchLimit))
	}
	if len(sq.Kinds) == 0 {
		sq.Kinds = Kinds
	}
	kinds := make([]string, 0, len(sq.Kinds))
	for _, k := range sq.Kinds {
		if !k.Valid() {
			return nil, apperr.Invalid(fmt.Sprintf("unknown kind %q", k))
		}
		if !slices.Contains(kinds, string(k)) {
			kinds = append(kinds, string(k))
		}
	}
	return kinds, nil
}

func (s *Service) search(ctx context.Context, projectID uuid.UUID, sq SearchQuery, kinds []string) ([]Result, error) {
	// The query may reach a hosted embedder, so it is scanned like every
	// stored field. Stored text is redacted the same way, so trigrams still
	// match.
	q, _ := secretscan.Redact(sq.Q)
	var vec, model *string
	if v, m, err := s.intents.EmbedText(ctx, q); err != nil {
		s.log.WarnContext(ctx, "kb: query embedding failed; trigram ranking only", "project_id", projectID, "err", err)
	} else {
		vec, model = &v, &m
	}
	// The snippet reads a little more than it shows, because Clean folds
	// runs of white space.
	rows, err := s.db.Query(ctx, searchSQL, projectID, kinds, vec, model, q, sq.Limit, RankRunes, 2*SnippetRunes)
	if err != nil {
		return nil, fmt.Errorf("kb: search: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Result, error) {
		var (
			res      Result
			authorID *uuid.UUID
			handle   *string
		)
		if err := r.Scan(&res.Kind, &res.ID, &res.Title, &res.Snippet, &res.Score, &authorID, &handle, &res.CreatedAt); err != nil {
			return Result{}, err
		}
		res.Title = oneline.Clean(res.Title)
		res.Snippet = oneline.Truncate(oneline.Clean(res.Snippet), SnippetRunes)
		if authorID != nil && handle != nil {
			res.Author = &UserRef{ID: *authorID, Handle: *handle}
		}
		return res, nil
	})
	if err != nil {
		return nil, fmt.Errorf("kb: search: %w", err)
	}
	if out == nil {
		out = []Result{}
	}
	return out, nil
}
