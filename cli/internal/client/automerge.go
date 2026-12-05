// SPDX-License-Identifier: Apache-2.0

package client

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

// Budget limits one metric CI reports: exactly one of Max and Min is set
// (ADR-0022).
type Budget struct {
	Metric string   `json:"metric" yaml:"metric"`
	Max    *float64 `json:"max,omitempty" yaml:"max,omitempty"`
	Min    *float64 `json:"min,omitempty" yaml:"min,omitempty"`
}

// AutomergeSettings are a project's auto-merge eligibility settings.
type AutomergeSettings struct {
	Enabled   bool       `json:"enabled"`
	Budgets   []Budget   `json:"budgets"`
	UpdatedAt *time.Time `json:"updated_at"`
	UpdatedBy *string    `json:"updated_by"`
}

// AutomergeUpdate changes the fields it sets. Budgets replaces the list.
type AutomergeUpdate struct {
	Enabled *bool     `json:"enabled,omitempty"`
	Budgets *[]Budget `json:"budgets,omitempty"`
}

// Automerge reads a project's eligibility settings.
func (c *Client) Automerge(ctx context.Context, projectID string) (AutomergeSettings, error) {
	var out AutomergeSettings
	return out, c.do(ctx, http.MethodGet, "/v1/projects/"+url.PathEscape(projectID)+"/automerge", nil, nil, &out)
}

// UpdateAutomerge changes a project's eligibility settings. It needs a lead.
func (c *Client) UpdateAutomerge(ctx context.Context, projectID string, in AutomergeUpdate) (AutomergeSettings, error) {
	var out AutomergeSettings
	return out, c.do(ctx, http.MethodPatch, "/v1/projects/"+url.PathEscape(projectID)+"/automerge", nil, in, &out)
}
