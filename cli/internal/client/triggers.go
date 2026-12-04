// SPDX-License-Identifier: Apache-2.0

package client

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

// The trigger kinds (ADR-0021).
const (
	TriggerSchedule = "schedule"
	TriggerWebhook  = "webhook"
	TriggerSlack    = "slack"
)

// Trigger is a lead's standing instruction to register an intent on a
// schedule, a signed webhook, or a Slack channel message. Kind stays a
// string, so a newer coordinator's kinds still decode.
type Trigger struct {
	ID           string     `json:"id"`
	ProjectID    string     `json:"project_id"`
	Kind         string     `json:"kind"`
	Name         string     `json:"name"`
	Prompt       string     `json:"prompt"`
	OwnerID      string     `json:"owner_id"`
	OwnerHandle  string     `json:"owner_handle"`
	Enabled      bool       `json:"enabled"`
	MaxPerHour   int        `json:"max_per_hour"`
	Schedule     *string    `json:"schedule,omitempty"`
	NextRunAt    *time.Time `json:"next_run_at,omitempty"`
	SlackChannel *string    `json:"slack_channel,omitempty"`
	Events       []string   `json:"events"`
	Labels       []string   `json:"labels"`
	WebhookPath  string     `json:"webhook_path,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
	// RecentEvents is set when one trigger is read.
	RecentEvents []TriggerEvent `json:"recent_events,omitempty"`
	// SigningKey is set only when a webhook trigger is created or its key
	// rotated, and is never shown again.
	SigningKey string `json:"signing_key,omitempty"`
}

// TriggerEvent is one firing of a trigger and what came of it.
type TriggerEvent struct {
	ID         string    `json:"id"`
	DeliveryID string    `json:"delivery_id"`
	Outcome    string    `json:"outcome"`
	Reason     *string   `json:"reason,omitempty"`
	IntentID   *string   `json:"intent_id,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
}

// TriggerInput creates a trigger. Fields a kind does not use stay nil.
type TriggerInput struct {
	Kind         string   `json:"kind"`
	Name         string   `json:"name"`
	Prompt       string   `json:"prompt"`
	Schedule     *string  `json:"schedule,omitempty"`
	SlackChannel *string  `json:"slack_channel,omitempty"`
	Events       []string `json:"events,omitempty"`
	Labels       []string `json:"labels,omitempty"`
	MaxPerHour   *int     `json:"max_per_hour,omitempty"`
	Enabled      *bool    `json:"enabled,omitempty"`
}

// TriggerUpdate changes a trigger. A nil field is left as it is.
type TriggerUpdate struct {
	Prompt     *string   `json:"prompt,omitempty"`
	Enabled    *bool     `json:"enabled,omitempty"`
	Schedule   *string   `json:"schedule,omitempty"`
	Events     *[]string `json:"events,omitempty"`
	Labels     *[]string `json:"labels,omitempty"`
	MaxPerHour *int      `json:"max_per_hour,omitempty"`
	RotateKey  bool      `json:"rotate_signing_key,omitempty"`
}

// CreateTrigger defines a trigger in a project. It needs a lead.
func (c *Client) CreateTrigger(ctx context.Context, projectID string, in TriggerInput) (Trigger, error) {
	var out Trigger
	return out, c.do(ctx, http.MethodPost, "/v1/projects/"+url.PathEscape(projectID)+"/triggers", nil, in, &out)
}

// Triggers lists a project's triggers.
func (c *Client) Triggers(ctx context.Context, projectID string) ([]Trigger, error) {
	var out struct {
		Triggers []Trigger `json:"triggers"`
	}
	return out.Triggers, c.do(ctx, http.MethodGet, "/v1/projects/"+url.PathEscape(projectID)+"/triggers", nil, nil, &out)
}

// Trigger reads one trigger with its latest events.
func (c *Client) Trigger(ctx context.Context, id string) (Trigger, error) {
	var out Trigger
	return out, c.do(ctx, http.MethodGet, "/v1/triggers/"+url.PathEscape(id), nil, nil, &out)
}

// UpdateTrigger changes a trigger. It needs a lead, who becomes its owner.
func (c *Client) UpdateTrigger(ctx context.Context, id string, in TriggerUpdate) (Trigger, error) {
	var out Trigger
	return out, c.do(ctx, http.MethodPatch, "/v1/triggers/"+url.PathEscape(id), nil, in, &out)
}

// DeleteTrigger deletes a trigger. It needs a lead.
func (c *Client) DeleteTrigger(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/triggers/"+url.PathEscape(id), nil, nil, nil)
}
