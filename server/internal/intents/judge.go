// SPDX-License-Identifier: Apache-2.0

package intents

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/server/internal/modelclient"
	"zentri.dev/zentri/server/internal/store"
)

// judgeCandidates is how many of the closest candidates the judge reads in
// one check. Each is one model call, two when the first answer is same.
const judgeCandidates = 3

type judgeCandidate struct {
	id     uuid.UUID
	cosine float64
	ticket *string
	areas  []string
	sealed []byte
}

// judgeClose asks the judge about the closest candidates by meaning. It
// runs in prepare, outside the registration lock, so model time never holds
// the lock. A candidate that appears between here and the lock gets the
// threshold verdict alone. The judge reads both prompts as written, so it
// runs only with the data key and only on candidates whose prompt the key
// opens. On the training set, reading a candidate's normalized text instead
// dropped duplicate precision from 0.95 to 0.89. A text longer than the
// judge reads whole is left to the thresholds: two long prompts that share a
// pasted header must not be judged on the header.
//
// A same answer is asked again with the texts swapped, and the second answer
// stands. A small model reads a superset or a related task as the same work,
// and on the training set the swapped reading removed 4 of its 10 false
// duplicates. The candidate query runs on ctx, and the model calls on mctx,
// which ends at the check's model budget, so a slow judge cannot hold a
// check past the server's write timeout. The judge stops at its first
// failure, the budget running out included.
func (s *Service) judgeClose(ctx, mctx context.Context, prompt string, p *prepared) error {
	if s.judge == nil || s.sealer == nil || p.vec == nil || !judgeFits(prompt) {
		return nil
	}
	var cands []judgeCandidate
	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL hnsw.iterative_scan = strict_order`); err != nil {
			return fmt.Errorf("intents: hnsw setting: %w", err)
		}
		rows, err := tx.Query(ctx, `
			SELECT i.id, 1 - (i.embedding <=> $4::text::vector), i.ticket_ref, i.touched_areas, i.raw_prompt
			FROM intents i
			WHERE i.project_id = $1 AND i.embedding IS NOT NULL AND i.embedding_model = $3
			  AND i.raw_prompt IS NOT NULL AND i.status IN `+matchable+notFamily+`
			ORDER BY i.embedding <=> $4::text::vector LIMIT $5`,
			p.project.ID, p.forkRoot, p.model, *p.vec, judgeCandidates)
		if err != nil {
			return fmt.Errorf("intents: judge candidates: %w", err)
		}
		cands, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (judgeCandidate, error) {
			var c judgeCandidate
			err := r.Scan(&c.id, &c.cosine, &c.ticket, &c.areas, &c.sealed)
			return c, err
		})
		if err != nil {
			return fmt.Errorf("intents: judge candidates: %w", err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, c := range cands {
		cos := round3(c.cosine)
		if !Judgeable(signalsFor(p.ex, &cos, c.ticket, c.areas), p.th) {
			continue
		}
		b, err := s.sealer.Open(p.project.ID, c.id, c.sealed)
		if err != nil || !judgeFits(string(b)) {
			// Sealed under another key, or too long to read whole.
			continue
		}
		text := string(b)
		rel, err := s.compare(mctx, prompt, text)
		if err == nil && rel == RelationSame {
			rel, err = s.compare(mctx, text, prompt)
		}
		if err != nil {
			// A judge that failed once is likely down. Stop rather than wait
			// out a timeout per candidate.
			p.fail(s, StepJudge, err)
			return nil
		}
		if p.judged == nil {
			p.judged = map[uuid.UUID]Relation{}
		}
		p.judged[c.id] = rel
	}
	return nil
}

// judgeFits reports whether the judge reads all of text.
func judgeFits(text string) bool { return len(text) <= modelclient.MaxJudgeTextBytes }

func (s *Service) compare(ctx context.Context, incoming, existing string) (Relation, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	rel, err := s.judge.Compare(ctx, incoming, existing)
	switch {
	case err != nil:
		return RelationNone, err
	case rel != RelationSame && rel != RelationOverlap && rel != RelationDifferent:
		return RelationNone, errRejected
	}
	return rel, nil
}
