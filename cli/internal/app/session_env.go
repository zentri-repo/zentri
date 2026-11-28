// SPDX-License-Identifier: Apache-2.0

package app

import (
	"errors"

	"zentri.dev/zentri/cli/internal/client"
	"zentri.dev/zentri/cli/internal/local"
)

// agentSession is what `zt start` puts in an agent session's environment.
// The agent's MCP server and hooks inherit it. The token stays unexported so
// no format verb prints it.
type agentSession struct {
	ID       string // ZENTRI_SESSION_ID; empty outside a session
	Server   string // ZENTRI_SERVER, checked: https, or http on loopback
	Worktree string // ZENTRI_WORKTREE
	token    string
}

// errNoSessionToken means neither token variable is set.
var errNoSessionToken = errors.New("no session token: set ZENTRI_SESSION_TOKEN or ZENTRI_SESSION_TOKEN_FILE (zt start sets the file)")

// sessionFromEnv reads the session environment. ZENTRI_SESSION_TOKEN wins
// when set; otherwise the token comes from the private file that
// ZENTRI_SESSION_TOKEN_FILE names, which local.ReadToken refuses when group-
// or other-readable. No error message carries the token.
func (d Deps) sessionFromEnv() (agentSession, error) {
	s := agentSession{
		ID:       d.Getenv("ZENTRI_SESSION_ID"),
		Worktree: d.Getenv("ZENTRI_WORKTREE"),
	}
	raw := d.Getenv("ZENTRI_SERVER")
	if raw == "" {
		return s, errors.New("ZENTRI_SERVER is not set")
	}
	server, err := client.CheckServer(raw)
	if err != nil {
		return s, err
	}
	s.Server = server
	if t := d.Getenv("ZENTRI_SESSION_TOKEN"); t != "" {
		s.token = t
		return s, nil
	}
	path := d.Getenv("ZENTRI_SESSION_TOKEN_FILE")
	if path == "" {
		return s, errNoSessionToken
	}
	t, err := local.ReadToken(path)
	if err != nil {
		return s, err
	}
	s.token = t
	return s, nil
}

// api is a coordinator client that authenticates as the session.
func (s agentSession) api() (*client.Client, error) { return client.New(s.Server, s.token) }
