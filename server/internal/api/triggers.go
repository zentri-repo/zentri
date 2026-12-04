// SPDX-License-Identifier: Apache-2.0

package api

import (
	"errors"
	"io"
	"net/http"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/triggers"
)

// Triggers (ADR-0021). A lead defines them per project; the webhook route is
// public and checks the trigger's own HMAC key instead of a token.

func createTrigger(c *call) (int, any, error) {
	p, _, err := c.fullProject()
	if err != nil {
		return 0, nil, err
	}
	var in triggers.CreateInput
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	out, err := c.s.d.Triggers.Create(c.r.Context(), c.p, p, in)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, out, nil
}

func listTriggers(c *call) (int, any, error) {
	id, _, err := c.project()
	if err != nil {
		return 0, nil, err
	}
	list, err := c.s.d.Triggers.List(c.r.Context(), id)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, map[string]any{"triggers": list}, nil
}

// trigger loads the {trigger_id} trigger and authorizes the route on it.
func (c *call) trigger() (triggers.Trigger, error) {
	id, err := c.pathID("trigger_id")
	if err != nil {
		return triggers.Trigger{}, err
	}
	t, err := c.s.d.Triggers.Get(c.r.Context(), id)
	if err != nil {
		return triggers.Trigger{}, err
	}
	_, err = c.authorize(t.Resource())
	return t, err
}

func getTrigger(c *call) (int, any, error) {
	t, err := c.trigger()
	if err != nil {
		return 0, nil, err
	}
	events, err := c.s.d.Triggers.Events(c.r.Context(), t.ID)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, struct {
		triggers.Trigger
		RecentEvents []triggers.Event `json:"recent_events"`
	}{t, events}, nil
}

func updateTrigger(c *call) (int, any, error) {
	t, err := c.trigger()
	if err != nil {
		return 0, nil, err
	}
	var in triggers.UpdateInput
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	out, err := c.s.d.Triggers.Update(c.r.Context(), c.p, t, in)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, out, nil
}

func deleteTrigger(c *call) (int, any, error) {
	t, err := c.trigger()
	if err != nil {
		return 0, nil, err
	}
	if err := c.s.d.Triggers.Delete(c.r.Context(), c.p, t); err != nil {
		return 0, nil, err
	}
	return http.StatusNoContent, nil, nil
}

// deliverWebhook takes one signed delivery. It is public: the signature
// under the trigger's key is what authenticates the sender.
func deliverWebhook(c *call) (int, any, error) {
	id, err := c.pathID("trigger_id")
	if err != nil {
		return 0, nil, err
	}
	body, err := io.ReadAll(c.r.Body)
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return 0, nil, apperr.TooLarge()
		}
		return 0, nil, apperr.Invalid("request body could not be read")
	}
	out, err := c.s.d.Triggers.Webhook(c.r.Context(), id, c.r.Header, body)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusAccepted, out, nil
}

// postSlackTriggerMessage is the bot passing on a channel message. It fires
// the Slack triggers of the bot's org on that channel.
func postSlackTriggerMessage(c *call) (int, any, error) {
	if _, err := c.authorize(c.orgResource()); err != nil {
		return 0, nil, err
	}
	var in triggers.SlackMessage
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	out, err := c.s.d.Triggers.Slack(c.r.Context(), c.p.OrgID, in)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusAccepted, map[string]any{"fired": out}, nil
}
