// SPDX-License-Identifier: Apache-2.0

package client

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

// Runner is a factory runner: a process on a team's host that leases
// dispatched intents and runs them in OpenShell (ADR-0019). Providers are
// the provider names its gateway reports; Zentri never holds their values.
type Runner struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Agents     []string   `json:"agents"`
	Providers  []string   `json:"providers"`
	ProjectIDs []string   `json:"project_ids"`
	CreatedAt  time.Time  `json:"created_at"`
	LastSeenAt *time.Time `json:"last_seen_at"`
	RetiredAt  *time.Time `json:"retired_at,omitempty"`
}

// RunnerInput registers a runner.
type RunnerInput struct {
	Name       string   `json:"name"`
	Agents     []string `json:"agents"`
	ProjectIDs []string `json:"project_ids"`
	Providers  []string `json:"providers"`
}

// RunnerRegistered carries the runner's zt_r_ token, shown only once.
type RunnerRegistered struct {
	Runner    Runner    `json:"runner"`
	Token     string    `json:"token"`
	TokenInfo TokenInfo `json:"token_info"`
}

// RunnerMapping is the caller's own provider for an agent on a runner.
type RunnerMapping struct {
	RunnerID     string  `json:"runner_id"`
	Agent        string  `json:"agent"`
	ProviderName *string `json:"provider_name"`
}

// Dispatched is an intent approved for a runner.
type Dispatched struct {
	IntentID     string    `json:"intent_id"`
	Dispatch     string    `json:"dispatch"`
	Agent        string    `json:"agent"`
	ProviderName string    `json:"provider_name"`
	ProviderKind string    `json:"provider_kind"`
	RunnerID     *string   `json:"runner_id"`
	ExpiresAt    time.Time `json:"expires_at"`
}

// DispatchSettings are a project's runner settings. A nil part is off.
type DispatchSettings struct {
	GitProvider     *string          `json:"git_provider"`
	ServiceProvider *ServiceProvider `json:"service_provider"`
	AutoDispatch    *AutoDispatch    `json:"auto_dispatch"`
	UpdatedAt       *time.Time       `json:"updated_at"`
	UpdatedBy       *string          `json:"updated_by"`
}

// ServiceProvider is the project's own provider per agent, for intents
// whose owner mapped none. It is capped per day and expires.
type ServiceProvider struct {
	Providers map[string]string `json:"providers"`
	DailyCap  int               `json:"daily_cap"`
	ExpiresAt time.Time         `json:"expires_at"`
}

// AutoDispatch names the triggers whose intents dispatch with no person.
type AutoDispatch struct {
	Triggers  []string  `json:"triggers"`
	Agent     string    `json:"agent"`
	ExpiresAt time.Time `json:"expires_at"`
}

// DispatchUpdate changes the parts it holds. A key whose value is nil
// turns that part off; a key left out keeps it.
type DispatchUpdate map[string]any

// RegisterRunner registers a runner. It needs an admin.
func (c *Client) RegisterRunner(ctx context.Context, in RunnerInput) (RunnerRegistered, error) {
	var out RunnerRegistered
	return out, c.do(ctx, http.MethodPost, "/v1/runners", nil, in, &out)
}

// Runners lists the org's runners.
func (c *Client) Runners(ctx context.Context) ([]Runner, error) {
	var out struct {
		Runners []Runner `json:"runners"`
	}
	return out.Runners, c.do(ctx, http.MethodGet, "/v1/runners", nil, nil, &out)
}

// RetireRunner revokes a runner's token; it serves no project after. It
// needs an admin.
func (c *Client) RetireRunner(ctx context.Context, id string) (Runner, error) {
	var out Runner
	return out, c.do(ctx, http.MethodDelete, "/v1/runners/"+url.PathEscape(id), nil, nil, &out)
}

// SetRunnerMapping names the caller's own provider for an agent on a
// runner; a nil provider clears it.
func (c *Client) SetRunnerMapping(ctx context.Context, runnerID, agent string, provider *string) (RunnerMapping, error) {
	var out RunnerMapping
	path := "/v1/runners/" + url.PathEscape(runnerID) + "/mappings/" + url.PathEscape(agent)
	return out, c.do(ctx, http.MethodPut, path, nil, map[string]*string{"provider": provider}, &out)
}

// DispatchIntent approves a queued intent for a runner.
func (c *Client) DispatchIntent(ctx context.Context, intentID, agent string) (Dispatched, error) {
	var out Dispatched
	body := map[string]string{}
	if agent != "" {
		body["agent"] = agent
	}
	return out, c.do(ctx, http.MethodPost, "/v1/intents/"+url.PathEscape(intentID)+"/dispatch", nil, body, &out)
}

// DispatchSettings reads a project's runner settings.
func (c *Client) DispatchSettings(ctx context.Context, projectID string) (DispatchSettings, error) {
	var out DispatchSettings
	return out, c.do(ctx, http.MethodGet, "/v1/projects/"+url.PathEscape(projectID)+"/dispatch", nil, nil, &out)
}

// UpdateDispatchSettings changes a project's runner settings. It needs a
// lead.
func (c *Client) UpdateDispatchSettings(ctx context.Context, projectID string, in DispatchUpdate) (DispatchSettings, error) {
	var out DispatchSettings
	return out, c.do(ctx, http.MethodPatch, "/v1/projects/"+url.PathEscape(projectID)+"/dispatch", nil, in, &out)
}
