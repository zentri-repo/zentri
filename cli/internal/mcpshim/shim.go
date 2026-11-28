// SPDX-License-Identifier: Apache-2.0

// Package mcpshim is `zentri mcp`: an MCP server on stdio that forwards
// every tool call to the coordinator's /mcp endpoint (ADR-0007, section 2).
// Each side negotiates its own protocol revision, so the agent's MCP client
// version does not matter.
package mcpshim

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// DefaultStartTimeout bounds connecting to the coordinator and listing its
// tools. Past it the shim exits, and the agent shows the server as failed.
const DefaultStartTimeout = 5 * time.Second

// callTimeout bounds one forwarded call, so a hung coordinator cannot hang
// the agent's tool call forever.
const callTimeout = 60 * time.Second

// Options configure the shim. Token is the session token. It goes only in
// the Authorization header and never in a log line or an error.
type Options struct {
	Endpoint     string // the coordinator's /mcp URL
	Token        string
	Version      string // the zentri version, sent as the client version
	StartTimeout time.Duration
	Logger       *slog.Logger // stderr only; stdout carries the protocol
}

// Run connects to the coordinator, then serves its tools on downstream until
// the agent hangs up or ctx ends.
func Run(ctx context.Context, o Options, downstream mcp.Transport) error {
	if o.StartTimeout <= 0 {
		o.StartTimeout = DefaultStartTimeout
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	auth := &bearer{token: o.Token, base: http.DefaultTransport}
	hc := &http.Client{
		Transport: auth,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	up := mcp.NewClient(&mcp.Implementation{Name: "zentri-mcp", Version: o.Version}, &mcp.ClientOptions{Logger: o.Logger})

	start, cancel := context.WithTimeout(ctx, o.StartTimeout)
	defer cancel()
	ready := make(chan started, 1)
	go func() {
		cs, tools, err := connect(start, up, &mcp.StreamableClientTransport{
			Endpoint:             o.Endpoint,
			HTTPClient:           hc,
			DisableStandaloneSSE: true, // the coordinator is stateless and pushes nothing
		})
		ready <- started{cs, tools, err}
	}()
	var s started
	select {
	case s = <-ready:
	case <-start.Done():
		// After a timeout the SDK can linger for seconds delivering a
		// best-effort cancel notice. Do not wait for it.
		go func() {
			if late := <-ready; late.cs != nil {
				_ = late.cs.Close()
			}
		}()
		s.err = start.Err()
	}
	if s.err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return startError(o, auth.status.Load(), start.Err(), s.err)
	}
	cs, tools := s.cs, s.tools
	defer cs.Close()

	info := cs.InitializeResult()
	impl := &mcp.Implementation{Name: "zentri", Version: o.Version}
	var instructions string
	if info != nil {
		instructions = info.Instructions
		if info.ServerInfo != nil {
			impl = info.ServerInfo
		}
	}
	srv := mcp.NewServer(impl, &mcp.ServerOptions{
		Instructions: instructions,
		Logger:       o.Logger,
		// Advertise tools even if the coordinator listed none.
		Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}},
	})
	for _, t := range tools {
		if !objectSchema(t.InputSchema) {
			// Server.AddTool panics on such a tool. The coordinator never sends one.
			o.Logger.Warn("skipping a coordinator tool whose input schema is not an object", "tool", t.Name)
			continue
		}
		srv.AddTool(t, forward(cs, auth, t.Name))
	}
	o.Logger.Info("serving coordinator tools", "count", len(tools))
	err := srv.Run(ctx, downstream)
	if ctx.Err() != nil {
		return nil
	}
	return err
}

type started struct {
	cs    *mcp.ClientSession
	tools []*mcp.Tool
	err   error
}

// connect opens the upstream session and lists every tool.
func connect(ctx context.Context, up *mcp.Client, t mcp.Transport) (*mcp.ClientSession, []*mcp.Tool, error) {
	cs, err := up.Connect(ctx, t, nil)
	if err != nil {
		return nil, nil, err
	}
	var tools []*mcp.Tool
	for tool, err := range cs.Tools(ctx, nil) {
		if err != nil {
			_ = cs.Close()
			return nil, nil, fmt.Errorf("list tools: %w", err)
		}
		tools = append(tools, tool)
	}
	return cs, tools, nil
}

// startError explains why the shim could not start, in one line the agent's
// MCP log shows.
func startError(o Options, status int32, deadline, err error) error {
	switch {
	case status == http.StatusUnauthorized:
		return errors.New("the coordinator rejected the session token (HTTP 401); the session may have ended")
	case status == http.StatusForbidden:
		return errors.New("the coordinator refused this token for MCP (HTTP 403); MCP needs a session token")
	case errors.Is(deadline, context.DeadlineExceeded):
		return fmt.Errorf("the coordinator at %s did not answer within %s", o.Endpoint, o.StartTimeout)
	}
	return fmt.Errorf("connect to the coordinator at %s: %w", o.Endpoint, err)
}

// forward sends one call upstream unchanged and returns the coordinator's
// result unchanged: content blocks, structured content, and isError. A
// protocol error from the coordinator stays a protocol error. A transport
// failure becomes a tool error, so the agent sees it and can retry.
func forward(cs *mcp.ClientSession, auth *bearer, name string) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		p := &mcp.CallToolParams{Name: name}
		if len(req.Params.Arguments) > 0 {
			// A nil RawMessage in an interface would marshal as null.
			p.Arguments = req.Params.Arguments
		}
		ctx, cancel := context.WithTimeout(ctx, callTimeout)
		defer cancel()
		auth.status.Store(0)
		res, err := cs.CallTool(ctx, p)
		var wire *jsonrpc.Error
		switch {
		case err == nil:
			return res, nil
		case errors.As(err, &wire):
			return nil, wire
		}
		msg := "The Zentri coordinator could not be reached; retry the call later."
		switch auth.status.Load() {
		case http.StatusUnauthorized:
			msg = "The Zentri coordinator rejected the session token (HTTP 401). The session may have ended."
		case http.StatusForbidden:
			msg = "The Zentri coordinator refused this call (HTTP 403)."
		}
		return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: msg}}}, nil
	}
}

func objectSchema(s any) bool {
	m, ok := s.(map[string]any)
	return ok && m["type"] == "object"
}

// bearer adds the session token to each request and records the last
// 401 or 403, which the SDK's errors do not expose as a status.
type bearer struct {
	token  string
	base   http.RoundTripper
	status atomic.Int32
}

func (b *bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	resp, err := b.base.RoundTrip(r)
	if err == nil && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) {
		b.status.Store(int32(resp.StatusCode)) //nolint:gosec // G115: an HTTP status fits.
	}
	return resp, err
}
