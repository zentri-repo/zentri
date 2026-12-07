// SPDX-License-Identifier: Apache-2.0

package client

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Knowledge base limits, as the coordinator sets them (ADR-0024).
const (
	MaxContextTitle = 200
	MaxContextBody  = 64 << 10
	MaxContextQuery = 1 << 10
	MaxContextList  = 50
)

// ContextKinds are the knowledge base's sources.
var ContextKinds = []string{"decision", "question", "prd", "document"}

// ContextDocument is a document a person added to a project's knowledge
// base. Body is empty in a list.
type ContextDocument struct {
	ID        string    `json:"id"`
	ProjectID string    `json:"project_id"`
	Title     string    `json:"title"`
	Body      string    `json:"body,omitempty"`
	Bytes     int       `json:"bytes"`
	Author    UserRef   `json:"author"`
	Redacted  bool      `json:"redacted"`
	Embedded  bool      `json:"embedded"`
	CreatedAt time.Time `json:"created_at"`
}

// ContextInput is a document to add.
type ContextInput struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}

// ContextResult is one knowledge base search hit. Author is set for
// documents.
type ContextResult struct {
	Kind      string    `json:"kind"`
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Snippet   string    `json:"snippet"`
	Score     float64   `json:"score"`
	Author    *UserRef  `json:"author,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// ContextQuery ranks a project's knowledge base.
type ContextQuery struct {
	Q     string
	Kinds []string
	Limit int
}

func contextPath(projectID string) string {
	return "/v1/projects/" + url.PathEscape(projectID) + "/context"
}

// AddContext adds a document. The coordinator redacts secrets first.
func (c *Client) AddContext(ctx context.Context, projectID string, in ContextInput) (ContextDocument, error) {
	var out ContextDocument
	return out, c.do(ctx, http.MethodPost, contextPath(projectID), nil, in, &out)
}

// ContextDocuments lists a project's documents, newest first, without
// bodies.
func (c *Client) ContextDocuments(ctx context.Context, projectID string) ([]ContextDocument, error) {
	var out struct {
		Documents []ContextDocument `json:"documents"`
	}
	return out.Documents, c.do(ctx, http.MethodGet, contextPath(projectID), nil, nil, &out)
}

// ContextDocument reads one document with its body.
func (c *Client) ContextDocument(ctx context.Context, projectID, id string) (ContextDocument, error) {
	var out ContextDocument
	return out, c.do(ctx, http.MethodGet, contextPath(projectID)+"/"+url.PathEscape(id), nil, nil, &out)
}

// RemoveContext removes a document. Its author or a lead may.
func (c *Client) RemoveContext(ctx context.Context, projectID, id string) error {
	return c.do(ctx, http.MethodDelete, contextPath(projectID)+"/"+url.PathEscape(id), nil, nil, nil)
}

// SearchContext ranks a project's knowledge base by q.Q.
func (c *Client) SearchContext(ctx context.Context, projectID string, f ContextQuery) ([]ContextResult, error) {
	q := url.Values{"q": {f.Q}}
	if len(f.Kinds) > 0 {
		q.Set("kind", strings.Join(f.Kinds, ","))
	}
	if f.Limit > 0 {
		q.Set("limit", strconv.Itoa(f.Limit))
	}
	var out struct {
		Results []ContextResult `json:"results"`
	}
	return out.Results, c.do(ctx, http.MethodGet, contextPath(projectID)+"/search", q, nil, &out)
}

// MaxContextBudget is the largest context budget a project may set.
const MaxContextBudget = 1 << 20

// ContextBudget is what a session may receive from the knowledge base and
// has received, in bytes.
type ContextBudget struct {
	LimitBytes int64 `json:"limit_bytes"`
	UsedBytes  int64 `json:"used_bytes"`
}

// ContextServedItem is one item a session received, every serve summed.
type ContextServedItem struct {
	Kind          string    `json:"kind"`
	ID            string    `json:"id"`
	Title         string    `json:"title"`
	Bytes         int64     `json:"bytes"`
	Times         int       `json:"times"`
	FirstServedAt time.Time `json:"first_served_at"`
	LastServedAt  time.Time `json:"last_served_at"`
}

// ContextUsage is what went into a session from the knowledge base, newest
// serve first. UnlistedServes counts serves after Items reached its cap.
type ContextUsage struct {
	SessionID string `json:"session_id"`
	ContextBudget
	Items          []ContextServedItem `json:"items"`
	UnlistedServes int                 `json:"unlisted_serves"`
}

// SessionContextUsage reads what went into a session from the knowledge
// base. The session's owner, people in its org, and the session itself
// may.
func (c *Client) SessionContextUsage(ctx context.Context, sessionID string) (ContextUsage, error) {
	var out ContextUsage
	return out, c.do(ctx, http.MethodGet, "/v1/sessions/"+url.PathEscape(sessionID)+"/context-usage", nil, nil, &out)
}

// UpdateProject changes a project's settings. Only a lead or admin may.
func (c *Client) UpdateProject(ctx context.Context, projectID string, u ProjectUpdate) (Project, error) {
	var out Project
	return out, c.do(ctx, http.MethodPatch, "/v1/projects/"+url.PathEscape(projectID), nil, u, &out)
}
