// SPDX-License-Identifier: Apache-2.0

package claims

import (
	"context"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/server/internal/domain"
)

// sortPaths orders paths by bytes, the order claims are locked in.
func sortPaths(p []string) { slices.Sort(p) }

// maxList bounds one listing. A session holds at most 500 claims, so only
// project listings can reach it.
const maxList = 5000

// ListSession returns a session's live claims by path.
func (s *Service) ListSession(ctx context.Context, sessionID uuid.UUID) ([]Claim, error) {
	return s.list(ctx, `c.session_id = $1`, sessionID)
}

// ListProject returns every live claim in a project by path, with the
// holder's handle.
func (s *Service) ListProject(ctx context.Context, projectID uuid.UUID) ([]Claim, error) {
	return s.list(ctx, `c.project_id = $1`, projectID)
}

func (s *Service) list(ctx context.Context, where string, id uuid.UUID) ([]Claim, error) {
	rows, err := s.db.Query(ctx, `
		SELECT c.id, c.project_id, c.session_id, c.path, c.mode, c.acquired_at, c.expires_at, u.handle
		FROM file_claims c
		JOIN sessions s ON s.id = c.session_id
		JOIN users u ON u.id = s.user_id
		WHERE `+where+` AND c.released_at IS NULL AND c.expires_at > $2
		ORDER BY c.path COLLATE "C" LIMIT $3`, id, s.clock.Now(), maxList)
	if err != nil {
		return nil, fmt.Errorf("claims: list: %w", err)
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Claim, error) {
		var c Claim
		var mode string
		err := r.Scan(&c.ID, &c.ProjectID, &c.SessionID, &c.Path, &mode, &c.AcquiredAt, &c.ExpiresAt, &c.UserHandle)
		c.Mode = domain.ClaimMode(mode)
		return c, err
	})
}
