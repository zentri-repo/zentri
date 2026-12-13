// SPDX-License-Identifier: Apache-2.0

package client

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"
)

// Join statuses, as the coordinator answers a poll (ADR-0028).
const (
	JoinPending  = "pending"
	JoinSlowDown = "slow_down"
	JoinDenied   = "denied"
	JoinExpired  = "expired"
	JoinApproved = "approved"
)

// JoinStart is what zt join says about this computer.
type JoinStart struct {
	Project  string `json:"project"`
	Computer string `json:"computer"`
	System   string `json:"system"`
}

// JoinStarted is an open join request. DeviceCode is a secret: whoever holds
// it collects the token once a person approves.
type JoinStarted struct {
	DeviceCode string `json:"device_code"`
	UserCode   string `json:"user_code"`
	Path       string `json:"path"`
	ExpiresIn  int    `json:"expires_in"` // seconds
	Interval   int    `json:"interval"`   // seconds
}

// JoinPoll is how a join request stands. Redeemed is set with JoinApproved.
type JoinPoll struct {
	Status   string    `json:"status"`
	Interval int       `json:"interval"` // seconds
	Redeemed *Redeemed `json:"redeemed"`
}

// StartJoin asks the coordinator to let this computer join a project.
func (c *Client) StartJoin(ctx context.Context, in JoinStart) (JoinStarted, error) {
	var out JoinStarted
	err := c.do(ctx, http.MethodPost, "/v1/join", nil, in, &out)
	if err == nil && (out.DeviceCode == "" || out.UserCode == "") {
		err = errors.New("POST /v1/join: the answer holds no code")
	}
	return out, err
}

// PollJoin asks whether a person has decided yet.
func (c *Client) PollJoin(ctx context.Context, deviceCode string) (JoinPoll, error) {
	var out JoinPoll
	err := c.do(ctx, http.MethodPost, "/v1/join/poll", nil, map[string]string{"device_code": deviceCode}, &out)
	if err == nil && out.Status == JoinApproved && (out.Redeemed == nil || out.Redeemed.Token == "") {
		err = errors.New("POST /v1/join/poll: the answer holds no token")
	}
	return out, err
}

// Retryable says whether err may pass by itself, and how long the
// coordinator asked to wait: a network failure, a rate limit or a server
// error.
func Retryable(err error) (time.Duration, bool) {
	var e *Error
	if errors.As(err, &e) {
		return e.RetryAfter, e.Status == http.StatusTooManyRequests || e.Status >= http.StatusInternalServerError
	}
	var u *url.Error
	return 0, errors.As(err, &u)
}

// SecureForJoin reports whether server, as CheckServer returns it, uses
// https or is on loopback. It is stricter than CheckServer, which also takes
// the name a sandbox has for its host: a committed file can name the server.
func SecureForJoin(server string) bool {
	u, err := url.Parse(server)
	return err == nil && (u.Scheme == "https" || loopback(u.Hostname()))
}
