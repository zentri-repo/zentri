// SPDX-License-Identifier: Apache-2.0

package api

import (
	"net/http"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/auth"
	"zentri.dev/zentri/server/internal/slack"
)

// Slack links and the delivery outbox (ADR-0010). People mint link codes
// and unlink. The bot redeems codes and moves the outbox with its
// integration token.

func createMySlackLinkCode(c *call) (int, any, error) {
	if _, err := c.authorize(c.orgResource()); err != nil {
		return 0, nil, err
	}
	out, err := c.s.d.Slack.CreateLinkCode(c.r.Context(), c.p, c.p.UserID)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, out, nil
}

func createSlackLinkCode(c *call) (int, any, error) {
	if _, err := c.authorize(c.orgResource()); err != nil {
		return 0, nil, err
	}
	id, err := c.pathID("user_id")
	if err != nil {
		return 0, nil, err
	}
	out, err := c.s.d.Slack.CreateLinkCode(c.r.Context(), c.p, id)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, out, nil
}

func getMySlackLink(c *call) (int, any, error) {
	if _, err := c.authorize(c.orgResource()); err != nil {
		return 0, nil, err
	}
	out, err := c.s.d.Slack.Status(c.r.Context(), c.p.OrgID, c.p.UserID)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, out, nil
}

// unlinkResult says whether a link was removed. Unlinking a user with no
// link succeeds and removes nothing.
type unlinkResult struct {
	Unlinked bool `json:"unlinked"`
}

func deleteMySlackLink(c *call) (int, any, error) {
	if _, err := c.authorize(c.orgResource()); err != nil {
		return 0, nil, err
	}
	removed, err := c.s.d.Slack.Unlink(c.r.Context(), c.p, c.p.UserID)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, unlinkResult{Unlinked: removed}, nil
}

func deleteSlackLink(c *call) (int, any, error) {
	if _, err := c.authorize(c.orgResource()); err != nil {
		return 0, nil, err
	}
	id, err := c.pathID("user_id")
	if err != nil {
		return 0, nil, err
	}
	removed, err := c.s.d.Slack.Unlink(c.r.Context(), c.p, id)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, unlinkResult{Unlinked: removed}, nil
}

type linkRequest struct {
	Code string `json:"code"`
}

// createSlackLink redeems a link code for the Slack user the header names.
// The bot takes that user from a request Slack signed.
func createSlackLink(c *call) (int, any, error) {
	if _, err := c.authorize(c.orgResource()); err != nil {
		return 0, nil, err
	}
	if len(c.r.Header.Values(slack.HeaderUser)) == 0 {
		return 0, nil, apperr.Invalid(slack.HeaderUser + " is required")
	}
	who, err := slackUser(c.r)
	if err != nil {
		return 0, nil, err
	}
	var in linkRequest
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	out, err := c.s.d.Slack.Link(c.r.Context(), c.p, who, in.Code)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, out, nil
}

type leaseRequest struct {
	Max          int `json:"max"`
	LeaseSeconds int `json:"lease_seconds"`
}

type leaseResponse struct {
	Deliveries []slack.Delivery `json:"deliveries"`
}

func leaseSlackDeliveries(c *call) (int, any, error) {
	if _, err := c.authorize(c.orgResource()); err != nil {
		return 0, nil, err
	}
	var in leaseRequest
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	out, err := c.s.d.Slack.Lease(c.r.Context(), c.p, in.Max, in.LeaseSeconds)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, leaseResponse{Deliveries: out}, nil
}

func ackSlackDelivery(c *call) (int, any, error) {
	id, err := c.pathID("delivery_id")
	if err != nil {
		return 0, nil, err
	}
	org, err := c.s.d.Slack.DeliveryOrg(c.r.Context(), id)
	if err != nil {
		return 0, nil, err
	}
	if _, err := c.authorize(auth.Resource{OrgID: org}); err != nil {
		return 0, nil, err
	}
	var in slack.Ack
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	out, err := c.s.d.Slack.Acknowledge(c.r.Context(), c.p, id, in)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, out, nil
}
