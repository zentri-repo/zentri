// SPDX-License-Identifier: Apache-2.0

package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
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
	// Retro queues a retro after each done or needs_human run with a
	// signal (ADR-0023, E2).
	Retro     bool       `json:"retro"`
	UpdatedAt *time.Time `json:"updated_at"`
	UpdatedBy *string    `json:"updated_by"`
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

// Lease is a dispatched intent that the coordinator handed a runner to run
// (ADR-0019, section 3.2). Token is the run's session token: a secret.
type Lease struct {
	SessionID    string    `json:"session_id"`
	IntentID     string    `json:"intent_id"`
	ProjectID    string    `json:"project_id"`
	ProjectName  string    `json:"project_name"`
	Token        string    `json:"token"`
	Prompt       string    `json:"prompt"`
	Agent        string    `json:"agent"`
	ProviderName string    `json:"provider_name"`
	ProviderKind string    `json:"provider_kind"`
	GitProvider  *string   `json:"git_provider"`
	DeadlineAt   time.Time `json:"deadline_at"`
	Route        *Route    `json:"route,omitempty"`
	// Retro marks a retro run: the runner pushes only a change confined to
	// zentri/skills/ whose skills pass the check (ADR-0023, E2).
	Retro bool `json:"retro"`
}

// Run outcomes that a runner reports with FinishRun.
const (
	OutcomeDone       = "done"
	OutcomeFailed     = "failed"
	OutcomeNeedsHuman = "needs_human"
)

// ReportProviders tells the coordinator which provider names the runner's
// gateway holds. It takes the runner's own token.
func (c *Client) ReportProviders(ctx context.Context, runnerID string, providers []string) (Runner, error) {
	var out Runner
	if providers == nil {
		providers = []string{}
	}
	return out, c.do(ctx, http.MethodPut, "/v1/runners/"+url.PathEscape(runnerID)+"/providers", nil,
		map[string][]string{"providers": providers}, &out)
}

// LeaseRun waits up to wait, at most 25 seconds, for a dispatched intent.
// It returns nil when none came. It takes the runner's own token.
func (c *Client) LeaseRun(ctx context.Context, runnerID string, wait time.Duration) (*Lease, error) {
	q := url.Values{"wait_seconds": {strconv.Itoa(int(wait / time.Second))}}
	path := "/v1/runners/" + url.PathEscape(runnerID) + "/lease"
	status, header, body, err := c.send(ctx, http.MethodPost, path, q, nil)
	switch {
	case err != nil:
		return nil, err
	case status == http.StatusNoContent:
		return nil, nil
	case status != http.StatusOK:
		return nil, apiError(status, header, body)
	}
	var l Lease
	if err := json.Unmarshal(body, &l); err != nil {
		return nil, fmt.Errorf("POST %s: decode answer: %w", path, err)
	}
	return &l, nil
}

// HeartbeatRun says the run is alive. The first one marks it started.
func (c *Client) HeartbeatRun(ctx context.Context, runnerID, sessionID string, activity *string) error {
	path := "/v1/runners/" + url.PathEscape(runnerID) + "/runs/" + url.PathEscape(sessionID) + "/heartbeat"
	return c.do(ctx, http.MethodPost, path, nil, map[string]*string{"activity": activity}, nil)
}

// FinishRun ends a run with outcome and, for done, the branch it pushed.
func (c *Client) FinishRun(ctx context.Context, runnerID, sessionID, outcome string, branch *string, skillsVersion string) error {
	path := "/v1/runners/" + url.PathEscape(runnerID) + "/runs/" + url.PathEscape(sessionID) + "/finish"
	body := map[string]any{"outcome": outcome, "branch": branch}
	if skillsVersion != "" {
		body["skills_version"] = skillsVersion
	}
	return c.do(ctx, http.MethodPost, path, nil, body, nil)
}
