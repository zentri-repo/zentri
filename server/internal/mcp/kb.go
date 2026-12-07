// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"context"

	"zentri.dev/zentri/server/internal/auth"
	"zentri.dev/zentri/server/internal/kb"
)

type searchContextInput struct {
	Query string    `json:"query"`
	Kinds []kb.Kind `json:"kinds,omitempty"`
	Limit int       `json:"limit,omitempty"`
}

// searchContext ranks the session's project's knowledge base (ADR-0024).
// Results are cut, like decision search's, so they all fit the result, and
// then to what the session's context budget has left.
func searchContext(ctx context.Context, c *call, in searchContextInput) (string, error) {
	s, err := c.session(ctx)
	if err != nil {
		return "", err
	}
	sr := s.Resource()
	if _, err := c.authorize(auth.ContextSearch, auth.Resource{OrgID: sr.OrgID, ProjectID: sr.ProjectID}); err != nil {
		return "", err
	}
	out, err := c.d.Context.SearchFor(ctx, kb.Reader{SessionID: s.ID, OrgID: sr.OrgID, ProjectID: s.ProjectID},
		kb.SearchQuery{Q: in.Query, Kinds: in.Kinds, Limit: in.Limit}, searchBudget)
	if err != nil {
		return "", err
	}
	return jsonText(out)
}
