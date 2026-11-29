// SPDX-License-Identifier: Apache-2.0

package notices

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/server/internal/domain"
)

// UnblockQueued tells the owner of each queued intent that waited on ended
// that it may start now, with one intent_unblocked user notice each. Every
// path that ends an intent calls it in the transaction that ends it, so an
// intent that ends once notifies once.
func UnblockQueued(ctx context.Context, tx pgx.Tx, now time.Time, ended uuid.UUID, status domain.IntentStatus) error {
	type queued struct {
		id, userID uuid.UUID
		summary    string
	}
	rows, err := tx.Query(ctx, `
		SELECT id, user_id, COALESCE(summary, normalized_text)
		FROM intents WHERE matched_intent_id = $1 AND status = 'queued'
		ORDER BY created_at, id`, ended)
	if err != nil {
		return fmt.Errorf("notices: queued intents: %w", err)
	}
	waiting, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (queued, error) {
		var q queued
		return q, r.Scan(&q.id, &q.userID, &q.summary)
	})
	if err != nil {
		return fmt.Errorf("notices: queued intents: %w", err)
	}
	for _, q := range waiting {
		payload := map[string]any{"intent_id": q.id, "summary": q.summary, "waited_on": ended, "waited_on_status": status}
		if err := InsertUser(ctx, tx, now, q.userID, domain.NoticeIntentUnblocked, payload); err != nil {
			return err
		}
	}
	return nil
}
