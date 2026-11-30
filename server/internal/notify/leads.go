// SPDX-License-Identifier: Apache-2.0

package notify

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/server/internal/store"
)

// MaxLeads bounds the people one escalation or review request notifies.
const MaxLeads = 50

// Leads returns who hears an escalation or a review request in an org: its
// leads, or its admins when no lead other than except exists. except never
// appears in the result, so a proposer is never asked to review their own
// decision and a recipient is never told about their own silence.
func Leads(ctx context.Context, q store.Querier, orgID, except uuid.UUID) ([]uuid.UUID, error) {
	rows, err := q.Query(ctx, `
		SELECT id FROM users
		WHERE org_id = $1 AND id <> $2 AND role = (
			SELECT CASE WHEN EXISTS (SELECT 1 FROM users WHERE org_id = $1 AND role = 'lead' AND id <> $2)
			            THEN 'lead' ELSE 'admin' END)
		ORDER BY created_at, id LIMIT $3`, orgID, except, MaxLeads)
	if err != nil {
		return nil, fmt.Errorf("notify: leads: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, fmt.Errorf("notify: leads: %w", err)
	}
	return ids, nil
}
