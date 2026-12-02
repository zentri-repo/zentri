// SPDX-License-Identifier: Apache-2.0

package claims

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/ratelimit"
)

// errRateLimited is what a session past its claim request limit gets.
func errRateLimited() error {
	return apperr.TooMany("claim_rate_limited", "at most 60 claim requests a minute per session")
}

// charge takes one token from the session's claim bucket in
// claim_rate_buckets (migration 00014), inside the claim's transaction. It
// reports false, and changes nothing, when the bucket holds less than one.
//
// The bucket lives in Postgres so every coordinator on the database counts
// one limit. The upsert locks the session's row, so concurrent requests from
// any coordinator queue on it and each sees the tokens the last one left.
// The charge commits or rolls back with the claim, so a retried transaction
// pays once and a failed one pays nothing.
//
// Elapsed time is never negative and updated_at never moves back, so a
// coordinator whose clock lags another's refills nothing until its clock
// passes the bucket's. Skew can make the limit stricter, never looser.
func charge(ctx context.Context, tx pgx.Tx, sessionID uuid.UUID, now time.Time, l ratelimit.Limit) (bool, error) {
	var left float64
	err := tx.QueryRow(ctx, `
		INSERT INTO claim_rate_buckets AS b (session_id, tokens, updated_at)
		VALUES ($1, $3::float8 - 1, $2)
		ON CONFLICT (session_id) DO UPDATE
		SET tokens = LEAST($3::float8,
		        b.tokens + GREATEST(0, extract(epoch FROM $2::timestamptz - b.updated_at)::float8) * $4::float8) - 1,
		    updated_at = GREATEST(b.updated_at, $2::timestamptz)
		WHERE LEAST($3::float8,
		        b.tokens + GREATEST(0, extract(epoch FROM $2::timestamptz - b.updated_at)::float8) * $4::float8) >= 1
		RETURNING b.tokens`, sessionID, now, float64(l.Burst), l.PerSecond).Scan(&left)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("claims: charge rate bucket: %w", err)
	}
	return true, nil
}

// PruneRateBuckets deletes claim buckets idle for an hour and returns how
// many it deleted. A bucket idle for a minute is full, and a full bucket
// acts like a missing one, so pruning never changes a limit. The
// coordinator's role cannot delete, so it calls prune_claim_rate_buckets
// (migration 00014), which runs as zentri_retention and reads the hour from
// the database clock.
func (s *Service) PruneRateBuckets(ctx context.Context) (int64, error) {
	var n int64
	if err := s.db.QueryRow(ctx, `SELECT prune_claim_rate_buckets()`).Scan(&n); err != nil {
		return 0, fmt.Errorf("claims: prune rate buckets: %w", err)
	}
	return n, nil
}
