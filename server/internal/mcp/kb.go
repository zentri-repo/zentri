// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"context"
	"encoding/json"
	"fmt"

	"zentri.dev/zentri/server/internal/auth"
	"zentri.dev/zentri/server/internal/kb"
)

type searchContextInput struct {
	Query string    `json:"query"`
	Kinds []kb.Kind `json:"kinds,omitempty"`
	Limit int       `json:"limit,omitempty"`
}

// searchContext ranks the session's project's knowledge base (ADR-0024).
// Results are cut, like decision search's, so they all fit the result.
func searchContext(ctx context.Context, c *call, in searchContextInput) (string, error) {
	s, err := c.session(ctx)
	if err != nil {
		return "", err
	}
	sr := s.Resource()
	if _, err := c.authorize(auth.ContextSearch, auth.Resource{OrgID: sr.OrgID, ProjectID: sr.ProjectID}); err != nil {
		return "", err
	}
	list, err := c.d.Context.Search(ctx, s.ProjectID, kb.SearchQuery{Q: in.Query, Kinds: in.Kinds, Limit: in.Limit})
	if err != nil {
		return "", err
	}
	out := []kb.Result{}
	used := 0
	for _, r := range list {
		raw, err := json.Marshal(r)
		if err != nil {
			return "", fmt.Errorf("mcp: encode result: %w", err)
		}
		if used+len(raw) > searchBudget {
			break
		}
		out = append(out, r)
		used += len(raw) + 1
	}
	return jsonText(struct {
		Results []kb.Result `json:"results"`
		// More says the search found more than fit.
		More bool `json:"more"`
	}{out, len(list) > len(out)})
}
