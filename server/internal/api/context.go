// SPDX-License-Identifier: Apache-2.0

package api

import (
	"net/http"

	"github.com/google/uuid"

	"zentri.dev/zentri/server/internal/kb"
)

// The curated knowledge base (ADR-0024). Every route is scoped to the
// {project_id} project, and a document of another project reads as not
// found.

func searchContext(c *call) (int, any, error) {
	id, _, err := c.project()
	if err != nil {
		return 0, nil, err
	}
	q := c.r.URL.Query()
	sq := kb.SearchQuery{Q: q.Get("q")}
	for _, v := range splitList(q.Get("kind")) {
		sq.Kinds = append(sq.Kinds, kb.Kind(v))
	}
	if sq.Limit, err = queryInt(q.Get("limit"), "limit"); err != nil {
		return 0, nil, err
	}
	// A session's search is charged to its budget, as over MCP, so the REST
	// route is no way around it.
	if c.p.SessionID != uuid.Nil {
		out, err := c.s.d.Context.SearchFor(c.r.Context(), kb.Reader{SessionID: c.p.SessionID, OrgID: c.p.OrgID, ProjectID: id}, sq, 0)
		if err != nil {
			return 0, nil, err
		}
		return http.StatusOK, out, nil
	}
	list, err := c.s.d.Context.Search(c.r.Context(), id, sq)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, map[string]any{"results": list}, nil
}

// getSessionContextUsage returns what went into the session from the
// knowledge base: its budget and the items it received (ADR-0024, F2).
func getSessionContextUsage(c *call) (int, any, error) {
	s, _, err := c.session()
	if err != nil {
		return 0, nil, err
	}
	out, err := c.s.d.Context.Usage(c.r.Context(), kb.Reader{SessionID: s.ID, OrgID: s.Resource().OrgID, ProjectID: s.ProjectID})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, out, nil
}

func listContextDocuments(c *call) (int, any, error) {
	id, _, err := c.project()
	if err != nil {
		return 0, nil, err
	}
	list, err := c.s.d.Context.List(c.r.Context(), id)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, map[string]any{"documents": list}, nil
}

func addContextDocument(c *call) (int, any, error) {
	p, _, err := c.fullProject()
	if err != nil {
		return 0, nil, err
	}
	var in kb.Input
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	d, err := c.s.d.Context.Add(c.r.Context(), c.p, p.OrgID, p.ID, in)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, d, nil
}

// document loads the {document_id} document of the {project_id} project
// and authorizes the route on it. Its owner is its author.
func (c *call) document() (kb.Document, error) {
	pid, err := c.pathID("project_id")
	if err != nil {
		return kb.Document{}, err
	}
	id, err := c.pathID("document_id")
	if err != nil {
		return kb.Document{}, err
	}
	d, err := c.s.d.Context.Get(c.r.Context(), pid, id)
	if err != nil {
		return kb.Document{}, err
	}
	_, err = c.authorize(d.Resource())
	return d, err
}

func getContextDocument(c *call) (int, any, error) {
	d, err := c.document()
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, d, nil
}

func removeContextDocument(c *call) (int, any, error) {
	d, err := c.document()
	if err != nil {
		return 0, nil, err
	}
	if err := c.s.d.Context.Remove(c.r.Context(), c.p, d); err != nil {
		return 0, nil, err
	}
	return http.StatusNoContent, nil, nil
}
