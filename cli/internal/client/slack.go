// SPDX-License-Identifier: Apache-2.0

package client

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

// SlackLinkCode is a freshly minted Slack link code. The coordinator shows
// Code once and keeps only its hash.
type SlackLinkCode struct {
	Code      string    `json:"code"`
	ExpiresAt time.Time `json:"expires_at"`
}

// SlackLink is a user's link to a Slack user.
type SlackLink struct {
	Linked   bool       `json:"linked"`
	TeamID   string     `json:"slack_team_id,omitempty"`
	UserID   string     `json:"slack_user_id,omitempty"`
	LinkedAt *time.Time `json:"linked_at,omitempty"`
}

// CreateSlackLinkCode mints a link code for the caller, or, for an admin,
// for the user userID names.
func (c *Client) CreateSlackLinkCode(ctx context.Context, userID string) (SlackLinkCode, error) {
	path := "/v1/me/slack-link-code"
	if userID != "" {
		path = "/v1/users/" + url.PathEscape(userID) + "/slack-link-code"
	}
	var out SlackLinkCode
	return out, c.do(ctx, http.MethodPost, path, nil, nil, &out)
}

// SlackLink reads the caller's own link.
func (c *Client) SlackLink(ctx context.Context) (SlackLink, error) {
	var out SlackLink
	return out, c.do(ctx, http.MethodGet, "/v1/me/slack-link", nil, nil, &out)
}

// Unlink removes the caller's link, or, for an admin, the link of the user
// userID names. It reports whether there was one.
func (c *Client) Unlink(ctx context.Context, userID string) (bool, error) {
	path := "/v1/me/slack-link"
	if userID != "" {
		path = "/v1/users/" + url.PathEscape(userID) + "/slack-link"
	}
	var out struct {
		Unlinked bool `json:"unlinked"`
	}
	return out.Unlinked, c.do(ctx, http.MethodDelete, path, nil, nil, &out)
}
