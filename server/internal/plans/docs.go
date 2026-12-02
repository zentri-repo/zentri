// SPDX-License-Identifier: Apache-2.0

package plans

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/pkg/symbols"
	"zentri.dev/zentri/server/internal/intents"
	"zentri.dev/zentri/server/internal/overlap"
)

// Limits on the doc signal of one snapshot (ADR-0017).
const (
	// maxDocSymbols bounds the symbols of one snapshot whose docs take part.
	maxDocSymbols = 200
	// maxDocEmbeds bounds the doc texts one snapshot sends to a semantic
	// embedder. Vectors are kept, so the rest go with later snapshots.
	maxDocEmbeds = 32
	// docEmbedBudget bounds how long a snapshot waits on the embedder for
	// docs. The commit hook that sends the snapshot waits five seconds.
	docEmbedBudget = 2 * time.Second
)

// docVectors are the doc keys of a snapshot's symbols and the vectors it
// adds. keys[i] is symbol i's key, or nil when its doc takes no part.
type docVectors struct {
	model   string
	keys    [][]byte
	newKeys [][]byte
	newVecs []string
}

// docVectors finds the doc text of each symbol, reads which texts already
// have a vector of the scorer's model, and embeds the rest. It runs before
// the snapshot's transaction, because a semantic embedder is a network
// call. When the embedder fails, the snapshot goes on with the vectors
// already stored. The warning names a count and a reason, never a text.
func (s *Service) docVectors(ctx context.Context, sessionID, projectID uuid.UUID, syms []symbols.Symbol) (docVectors, error) {
	d := docVectors{model: s.docs.Model(), keys: make([][]byte, len(syms))}
	texts := map[[sha256.Size]byte]string{}
	var order [][sha256.Size]byte
	used := 0
	for i, sy := range syms {
		if used == maxDocSymbols {
			break
		}
		t := s.docs.Text(sy.Name, sy.Doc)
		if t == "" {
			continue
		}
		used++
		k := sha256.Sum256([]byte(t))
		d.keys[i] = k[:]
		if _, ok := texts[k]; !ok {
			texts[k] = t
			order = append(order, k)
		}
	}
	if len(order) == 0 {
		return d, nil
	}
	all := make([][]byte, len(order))
	for i := range order {
		all[i] = order[i][:]
	}
	rows, err := s.db.Query(ctx, `
		SELECT doc_key FROM symbol_doc_embeddings
		WHERE project_id = $1 AND model = $2 AND doc_key = ANY($3::bytea[])`, projectID, d.model, all)
	if err != nil {
		return d, fmt.Errorf("plans: doc vectors: %w", err)
	}
	stored, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
	if err != nil {
		return d, fmt.Errorf("plans: doc vectors: %w", err)
	}
	limit := maxDocSymbols
	if !s.docs.Lexical {
		limit = maxDocEmbeds
	}
	var missing []string
	for _, k := range order {
		if len(d.newKeys) == limit {
			break
		}
		if !containsKey(stored, k[:]) {
			d.newKeys = append(d.newKeys, bytes.Clone(k[:]))
			missing = append(missing, texts[k])
		}
	}
	if len(missing) == 0 {
		return d, nil
	}
	ectx, cancel := context.WithTimeout(ctx, docEmbedBudget)
	defer cancel()
	d.newVecs, err = s.intents.EmbedWith(ectx, s.docs.Embedder, missing)
	if err != nil {
		if ctx.Err() != nil {
			return d, ctx.Err()
		}
		s.log.WarnContext(ctx, "plans: doc embedding failed; doc overlaps use stored vectors only",
			"session_id", sessionID, "model", d.model, "docs", len(missing), "reason", intents.ErrorReason(err))
		d.newKeys, d.newVecs = nil, nil
	}
	return d, nil
}

func containsKey(keys [][]byte, k []byte) bool {
	for _, x := range keys {
		if bytes.Equal(x, k) {
			return true
		}
	}
	return false
}

// store adds the new vectors. A vector another snapshot stored first wins:
// both came from the same text and model.
func (d docVectors) store(ctx context.Context, tx pgx.Tx, projectID uuid.UUID, now time.Time) error {
	if len(d.newKeys) == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO symbol_doc_embeddings (project_id, model, doc_key, embedding, created_at)
		SELECT $1, $2, u.doc_key, u.embedding::vector, $3
		FROM unnest($4::bytea[], $5::text[]) AS u (doc_key, embedding)
		ON CONFLICT DO NOTHING`, projectID, d.model, now, d.newKeys, d.newVecs); err != nil {
		return fmt.Errorf("plans: store doc vectors: %w", err)
	}
	return nil
}

// docCandidates loads the symbols of other active sessions' latest
// snapshots that have the same kind as one of ours, a different normalized
// name, and a doc vector of the same model whose cosine with ours is at or
// above the scorer's threshold. Similarity is still the names' similarity.
func (s *Service) docCandidates(ctx context.Context, tx pgx.Tx, projectID, me uuid.UUID, mine []overlap.Symbol, d docVectors) ([]overlap.Candidate, error) {
	kinds, norms := make([]string, len(mine)), make([]string, len(mine))
	some := false
	for i, sy := range mine {
		kinds[i], norms[i] = string(sy.Kind), sy.Normalized
		some = some || d.keys[i] != nil
	}
	if !some {
		return nil, nil
	}
	rows, err := tx.Query(ctx, `
		WITH`+live+`,
		snap AS (
			SELECT DISTINCT ON (ss.session_id) ss.session_id, ss.id
			FROM session_snapshots ss JOIN live ON live.id = ss.session_id
			ORDER BY ss.session_id, ss.created_at DESC, ss.id DESC
		),
		mine AS (
			SELECT (m.ord - 1)::int AS i, m.kind, m.normalized, e.embedding
			FROM unnest($3::text[], $4::text[], $5::bytea[]) WITH ORDINALITY AS m (kind, normalized, doc_key, ord)
			JOIN symbol_doc_embeddings e ON e.project_id = $1 AND e.model = $6 AND e.doc_key = m.doc_key
		),
		pairs AS (
			SELECT mine.i, live.id, live.handle, sy.kind, sy.name, sy.normalized, sy.path,
			       similarity(sy.normalized, mine.normalized) AS sim,
			       1 - (e.embedding <=> mine.embedding) AS doc
			FROM mine
			JOIN session_symbols sy ON sy.project_id = $1 AND sy.kind = mine.kind
			     AND sy.normalized <> mine.normalized AND sy.doc_key IS NOT NULL
			JOIN snap ON snap.id = sy.snapshot_id
			JOIN live ON live.id = snap.session_id
			JOIN symbol_doc_embeddings e ON e.project_id = $1 AND e.model = $6 AND e.doc_key = sy.doc_key
		)
		SELECT i, id, handle, kind, name, normalized, path, sim, doc
		FROM pairs WHERE doc >= $7::float8
		ORDER BY doc DESC, 3, 2, 5, 7
		LIMIT $8`, projectID, me, kinds, norms, d.keys, d.model, s.docs.Threshold, maxCandidates)
	if err != nil {
		return nil, fmt.Errorf("plans: doc candidates: %w", err)
	}
	defer rows.Close()
	var out []overlap.Candidate
	for rows.Next() {
		var c overlap.Candidate
		var kind string
		var doc float64
		if err := rows.Scan(&c.Mine, &c.SessionID, &c.UserHandle, &kind, &c.Symbol.Name, &c.Symbol.Normalized,
			&c.Symbol.Path, &c.Similarity, &doc); err != nil {
			return nil, fmt.Errorf("plans: scan doc candidate: %w", err)
		}
		c.Source, c.Symbol.Kind, c.DocSimilarity = overlap.SourceSnapshot, symbols.Kind(kind), &doc
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("plans: doc candidates: %w", err)
	}
	return out, nil
}
