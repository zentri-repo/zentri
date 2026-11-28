// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"unicode/utf8"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/auth"
	"zentri.dev/zentri/server/internal/sessions"
)

// MaxResultBytes bounds the text of one tool result, digest included
// (ADR-0007 section 1.6).
const MaxResultBytes = 32 << 10

// call is one tool call by one principal.
type call struct {
	d    Deps
	p    auth.Principal
	tool string
	// actions are the ones the tool's row names. authorize refuses others.
	actions    []auth.Action
	authorized bool
}

// do runs the tool. It fails closed when the tool returns without asking
// authorize, and it turns a panic into an internal error.
func (c *call) do(run func() (string, error)) (text string, err error) {
	defer func() {
		if v := recover(); v != nil {
			text, err = "", fmt.Errorf("mcp: %s: panic: %v", c.tool, v)
		}
	}()
	text, err = run()
	if err == nil && !c.authorized {
		err = fmt.Errorf("mcp: %s returned without calling authorize", c.tool)
	}
	return text, err
}

// authorize asks the single authorization table whether the caller may do
// a on r.
func (c *call) authorize(a auth.Action, r auth.Resource) (auth.Grant, error) {
	if !slices.Contains(c.actions, a) {
		return auth.Deny, fmt.Errorf("mcp: %s authorizes %s, which its row does not name", c.tool, a)
	}
	c.authorized = true
	if g := auth.Authorize(c.p, a, r); g != auth.Deny {
		return g, nil
	}
	return auth.Deny, apperr.Forbidden()
}

// session loads the caller's own session and authorizes actions on it. A
// tool never names another session to act on.
func (c *call) session(ctx context.Context, actions ...auth.Action) (sessions.Session, error) {
	s, err := c.d.Sessions.Get(ctx, c.p.SessionID)
	if err != nil {
		return sessions.Session{}, err
	}
	for _, a := range actions {
		if _, err := c.authorize(a, s.Resource()); err != nil {
			return sessions.Session{}, err
		}
	}
	return s, nil
}

// result is the tool's answer: the text, then the notice digest as a second
// block when there is one. The text is cut so both fit in MaxResultBytes,
// and the digest is never cut.
func (c *call) result(ctx context.Context, text string, err error) *sdk.CallToolResult {
	if err != nil {
		text = c.errorText(err)
	}
	return &sdk.CallToolResult{IsError: err != nil, Content: content(text, c.digest(ctx))}
}

func content(text, digest string) []sdk.Content {
	out := []sdk.Content{&sdk.TextContent{Text: truncate(text, MaxResultBytes-len(digest))}}
	if digest != "" {
		out = append(out, &sdk.TextContent{Text: digest})
	}
	return out
}

// errorText shows a client error as "code: message". Other errors are
// internal: the agent sees a generic line and the log gets the detail.
func (c *call) errorText(err error) string {
	if e, ok := apperr.As(err); ok {
		return e.Error()
	}
	c.d.Log.Error("mcp tool failed", "tool", c.tool, "session_id", c.p.SessionID, "error", err)
	return "internal: the coordinator failed. Try again later."
}

// digest renders the session's undelivered notices and marks them delivered.
// A failure costs only the digest, so the notices wait for the next result.
func (c *call) digest(ctx context.Context) string {
	d, err := c.d.Notices.Digest(ctx, c.p.SessionID)
	if err != nil {
		c.d.Log.Warn("notice digest failed", "session_id", c.p.SessionID, "error", err)
		return ""
	}
	return d
}

// truncate cuts text to at most limit bytes, at a rune boundary, and says
// how long it was.
func truncate(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	note := fmt.Sprintf("\n[truncated from %d bytes]", len(text))
	cut := max(limit-len(note), 0)
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + note
}

func jsonText(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("mcp: encode result: %w", err)
	}
	return string(b), nil
}
