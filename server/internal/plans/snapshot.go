// SPDX-License-Identifier: Apache-2.0

package plans

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/overlap"
	"zentri.dev/zentri/server/internal/store"
)

// SnapshotResult is a stored snapshot and how its symbols overlap other
// sessions' symbols.
type SnapshotResult struct {
	SnapshotID uuid.UUID               `json:"snapshot_id"`
	CreatedAt  time.Time               `json:"created_at"`
	Redacted   bool                    `json:"redacted"`
	Overlaps   []overlap.SymbolOverlap `json:"overlaps"`
}

// CreateSnapshot stores a session's work so far, which becomes its diff, and
// matches the public symbols it adds or changes against the other active
// sessions' latest snapshots and current plans, by name and, for snapshots,
// by doc text (ADR-0017). Both sessions of each overlap get a notice.
func (s *Service) CreateSnapshot(ctx context.Context, sessionID uuid.UUID, in SnapshotInput) (SnapshotResult, error) {
	snd, err := s.sender(ctx, sessionID)
	if err != nil {
		return SnapshotResult{}, err
	}
	snap, err := checkSnapshot(in, snd.pathOptions())
	if err != nil {
		return SnapshotResult{}, err
	}
	if ok, _ := s.snapshots.Allow(sessionID.String()); !ok {
		return SnapshotResult{}, apperr.TooMany("snapshot_rate_limited", "at most 30 snapshots a minute per session")
	}
	numstat, err := json.Marshal(snap.numstat)
	if err != nil {
		return SnapshotResult{}, fmt.Errorf("plans: numstat: %w", err)
	}
	mine := make([]overlap.Symbol, len(snap.symbols))
	cols := struct{ kind, name, normalized, path, lang, signature, doc []string }{}
	for i, sy := range snap.symbols {
		mine[i] = overlap.Symbol{Kind: sy.Kind, Name: sy.Name, Normalized: sy.Normalized, Path: sy.Path}
		cols.kind = append(cols.kind, string(sy.Kind))
		cols.name = append(cols.name, sy.Name)
		cols.normalized = append(cols.normalized, sy.Normalized)
		cols.path = append(cols.path, sy.Path)
		cols.lang = append(cols.lang, sy.Lang)
		cols.signature = append(cols.signature, sy.Signature)
		cols.doc = append(cols.doc, sy.Doc)
	}

	docs, err := s.docVectors(ctx, sessionID, snd.projectID, snap.symbols)
	if err != nil {
		return SnapshotResult{}, err
	}

	res := SnapshotResult{Redacted: len(snap.redacted) > 0}
	err = store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		now := s.clock.Now()
		id := store.NewID()
		if err := stillLive(ctx, tx, sessionID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO session_snapshots (id, session_id, project_id, base_commit, numstat, paths, patch,
			                               patch_truncated, redacted, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
			id, sessionID, snd.projectID, snap.baseCommit, numstat, snap.paths, snap.patch, snap.truncated,
			res.Redacted, now); err != nil {
			return fmt.Errorf("plans: insert snapshot: %w", err)
		}
		if len(mine) > 0 {
			ids := make([]uuid.UUID, len(mine))
			for i := range ids {
				ids[i] = store.NewID()
			}
			if err := docs.store(ctx, tx, snd.projectID, now); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO session_symbols (id, snapshot_id, session_id, project_id, kind, name, normalized, path, lang,
				                             signature, doc, doc_key, created_at)
				SELECT u.id, $2, $3, $4, u.kind, u.name, u.normalized, u.path, u.lang, u.signature, u.doc, u.doc_key, $5
				FROM unnest($1::uuid[], $6::text[], $7::text[], $8::text[], $9::text[], $10::text[], $11::text[], $12::text[],
				            $13::bytea[])
				     AS u (id, kind, name, normalized, path, lang, signature, doc, doc_key)`,
				ids, id, sessionID, snd.projectID, now, cols.kind, cols.name, cols.normalized, cols.path, cols.lang,
				cols.signature, cols.doc, docs.keys); err != nil {
				return fmt.Errorf("plans: insert symbols: %w", err)
			}
		}
		cands, err := candidates(ctx, tx, snd.projectID, sessionID, mine)
		if err != nil {
			return err
		}
		byDoc, err := s.docCandidates(ctx, tx, snd.projectID, sessionID, mine, docs)
		if err != nil {
			return err
		}
		overlaps := overlap.Snapshot(mine, append(cands, byDoc...), s.docs.Threshold)
		if err := notifySnapshot(ctx, tx, now, snd, overlaps); err != nil {
			return err
		}
		if err := snd.auditRedaction(ctx, tx, now, "snapshot.redacted", "session_snapshot", id, snap.redacted); err != nil {
			return err
		}
		res.SnapshotID, res.CreatedAt, res.Overlaps = id, now, overlaps
		return nil
	})
	if err != nil {
		return SnapshotResult{}, err
	}
	return res, nil
}
