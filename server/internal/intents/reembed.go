// SPDX-License-Identifier: Apache-2.0

package intents

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// reembedBatch is how many texts one embedder call carries.
const reembedBatch = 32

// downAfter is how many single-text failures, with no success, end a pass.
const downAfter = 3

// ReembedStats count one pass.
type ReembedStats struct {
	Embedded int `json:"embedded"`
	Failed   int `json:"failed"`
}

// Reembed gives a vector from the configured embedder to every matchable
// intent that has text and no vector: those registered while the embedder
// was down. With all, it also replaces vectors from other models, which is
// how a project moves to a new embedder. A row that fails alone is skipped
// and counted, so one bad text cannot stall the pass.
func (s *Service) Reembed(ctx context.Context, all bool) (ReembedStats, error) {
	var st ReembedStats
	model := s.emb.Model()
	var afterAt time.Time
	afterID := uuid.Nil
	for {
		rows, err := s.db.Query(ctx, `
			SELECT id, normalized_text, created_at FROM intents
			WHERE normalized_text <> '' AND status IN `+matchable+`
			  AND (embedding IS NULL OR ($1 AND embedding_model <> $2))
			  AND (created_at, id) > ($3, $4)
			ORDER BY created_at, id LIMIT $5`, all, model, afterAt, afterID, reembedBatch)
		if err != nil {
			return st, fmt.Errorf("intents: reembed: %w", err)
		}
		type item struct {
			id   uuid.UUID
			text string
			at   time.Time
		}
		batch, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (item, error) {
			var it item
			return it, r.Scan(&it.id, &it.text, &it.at)
		})
		if err != nil {
			return st, fmt.Errorf("intents: reembed: %w", err)
		}
		if len(batch) == 0 {
			return st, nil
		}
		afterAt, afterID = batch[len(batch)-1].at, batch[len(batch)-1].id
		texts := make([]string, len(batch))
		for i, it := range batch {
			texts[i] = it.text
		}
		vecs, err := s.embedMany(ctx, texts)
		if err != nil {
			// Retry one by one so a single poison text only skips itself.
			vecs = make([]*string, len(batch))
			ok, failed := false, 0
			var last error
			for i, t := range texts {
				v, err := s.embed(ctx, t)
				switch {
				case err == nil:
					vecs[i], ok = &v, true
				case ctx.Err() != nil:
					return st, ctx.Err()
				default:
					last, failed = err, failed+1
				}
				if !ok && failed == downAfter {
					// The first texts all failed alone too, so the embedder
					// is down rather than one text being bad. Stop; the next
					// pass starts over.
					st.Failed += len(batch)
					return st, fmt.Errorf("intents: reembed: embedder is failing: %w", last)
				}
			}
		}
		for i, it := range batch {
			if vecs[i] == nil {
				st.Failed++
				continue
			}
			// The text check keeps a vector from landing on a row whose text
			// changed since it was read.
			if _, err := s.db.Exec(ctx, `
				UPDATE intents SET embedding = $2::text::vector, embedding_model = $3
				WHERE id = $1 AND normalized_text = $4`, it.id, *vecs[i], model, it.text); err != nil {
				return st, fmt.Errorf("intents: reembed update: %w", err)
			}
			st.Embedded++
		}
	}
}

func (s *Service) embedMany(ctx context.Context, texts []string) ([]*string, error) {
	lits, err := s.EmbedWith(ctx, s.emb, texts)
	if err != nil {
		return nil, err
	}
	out := make([]*string, len(lits))
	for i := range lits {
		out[i] = &lits[i]
	}
	return out, nil
}

// EmbedWith embeds texts with emb under the service's model timeout and
// returns each vector in pgvector's text form, checked as every stored
// embedding is. emb is the configured embedder or a scorer of the same
// shape, such as the offline doc scorer.
func (s *Service) EmbedWith(ctx context.Context, emb Embedder, texts []string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	vs, err := emb.Embed(ctx, texts)
	if err != nil {
		return nil, err
	}
	if len(vs) != len(texts) {
		return nil, fmt.Errorf("intents: embedder returned %d vectors for %d texts", len(vs), len(texts))
	}
	out := make([]string, len(vs))
	for i, v := range vs {
		lit, err := vectorLiteral(v)
		if err != nil {
			return nil, err
		}
		out[i] = lit
	}
	return out, nil
}

// Run re-embeds on an interval until ctx ends. Failures are logged and the
// next tick tries again.
func (s *Service) Run(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			st, err := s.Reembed(ctx, false)
			if err != nil && ctx.Err() == nil {
				s.log.Warn("intents: re-embed pass failed", "reason", reason(err))
			}
			if st.Embedded+st.Failed > 0 {
				s.log.Info("intents: re-embed pass", "embedded", st.Embedded, "failed", st.Failed)
			}
		}
	}
}
