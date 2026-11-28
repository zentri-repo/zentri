// SPDX-License-Identifier: Apache-2.0

package mcpshim

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const fakeToken = "zt_s_FAKE-shim-test-token"

// coordinator is an in-process stand-in for the server's /mcp: a go-sdk
// server, stateless with JSON responses, behind a bearer check.
type coordinator struct {
	*httptest.Server
	mu      sync.Mutex
	auth    []string // every Authorization header seen
	args    json.RawMessage
	refuse  int           // when set, every request gets this status
	stall   chan struct{} // when set, every request waits until it closes
	handler http.Handler
}

func newCoordinator(t *testing.T) *coordinator {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "zentri-coordinator", Version: "test"},
		&mcp.ServerOptions{Instructions: "Claim a file before you edit it."})
	c := &coordinator{}
	object := func(props map[string]any) map[string]any {
		return map[string]any{"type": "object", "properties": props}
	}
	srv.AddTool(&mcp.Tool{
		Name:        "zentri_claim_file",
		Description: "Claim files before editing them.",
		InputSchema: object(map[string]any{"paths": map[string]any{"type": "array", "items": map[string]any{"type": "string"}}}),
	}, func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		c.mu.Lock()
		c.args = append(json.RawMessage(nil), req.Params.Arguments...)
		c.mu.Unlock()
		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{Text: "granted: a.go"},
				&mcp.TextContent{Text: "1 new notice: bob released b.go"},
			},
			StructuredContent: map[string]any{"granted": []any{"a.go"}},
		}, nil
	})
	srv.AddTool(&mcp.Tool{
		Name:        "zentri_post_note",
		Description: "Post a note.",
		InputSchema: object(map[string]any{"text": map[string]any{"type": "string"}}),
	}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: "note is empty"}}}, nil
	})
	srv.AddTool(&mcp.Tool{
		Name:        "zentri_context",
		InputSchema: object(nil),
	}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "path escapes the worktree"}
	})
	c.handler = mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	c.Server = httptest.NewServer(http.HandlerFunc(c.serve))
	t.Cleanup(c.Close)
	return c
}

func (c *coordinator) serve(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	c.auth = append(c.auth, r.Header.Get("Authorization"))
	refuse, stall := c.refuse, c.stall
	c.mu.Unlock()
	if stall != nil {
		<-stall
		http.Error(w, "stalled", http.StatusServiceUnavailable)
		return
	}
	if refuse != 0 {
		http.Error(w, `{"error":{"code":"unauthorized","message":"no"}}`, refuse)
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+fakeToken {
		http.Error(w, `{"error":{"code":"unauthorized","message":"bad token"}}`, http.StatusUnauthorized)
		return
	}
	c.handler.ServeHTTP(w, r)
}

func (c *coordinator) options() Options {
	return Options{Endpoint: c.URL + "/mcp", Token: fakeToken, Version: "test", StartTimeout: 5 * time.Second}
}

// startShim runs the shim on one end of an in-memory pipe and returns an
// agent-side client session on the other.
func startShim(t *testing.T, o Options) *mcp.ClientSession {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	down, agentEnd := mcp.NewInMemoryTransports()
	done := make(chan error, 1)
	go func() { done <- Run(ctx, o, down) }()
	agent := mcp.NewClient(&mcp.Implementation{Name: "agent", Version: "test"}, nil)
	cs, err := agent.Connect(ctx, agentEnd, nil)
	if err != nil {
		cancel()
		t.Fatalf("agent connect: %v (shim: %v)", err, <-done)
	}
	t.Cleanup(func() {
		_ = cs.Close()
		cancel()
		if err := <-done; err != nil {
			t.Errorf("shim Run: %v", err)
		}
	})
	return cs
}

func TestShimServesTheCoordinatorsToolsAndInstructions(t *testing.T) {
	c := newCoordinator(t)
	cs := startShim(t, c.options())
	ctx := context.Background()

	var got []*mcp.Tool
	for tool, err := range cs.Tools(ctx, nil) {
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, tool)
	}
	upstream, err := mcp.NewClient(&mcp.Implementation{Name: "direct"}, nil).Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: c.URL + "/mcp", HTTPClient: &http.Client{Transport: &bearer{token: fakeToken, base: http.DefaultTransport}},
		DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer upstream.Close()
	want, err := upstream.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if g, w := mustJSON(t, got), mustJSON(t, want.Tools); g != w {
		t.Errorf("tools differ\n shim: %s\n want: %s", g, w)
	}
	if ins := cs.InitializeResult().Instructions; ins != "Claim a file before you edit it." {
		t.Errorf("instructions = %q", ins)
	}
}

func TestShimForwardsCallsUnchanged(t *testing.T) {
	c := newCoordinator(t)
	cs := startShim(t, c.options())
	ctx := context.Background()

	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "zentri_claim_file", Arguments: map[string]any{"paths": []string{"a.go"}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Content) != 2 || res.IsError {
		t.Fatalf("result = %s", mustJSON(t, res))
	}
	if a, b := res.Content[0].(*mcp.TextContent), res.Content[1].(*mcp.TextContent); a.Text != "granted: a.go" || b.Text != "1 new notice: bob released b.go" {
		t.Errorf("content = %s", mustJSON(t, res.Content))
	}
	if s := mustJSON(t, res.StructuredContent); s != `{"granted":["a.go"]}` {
		t.Errorf("structuredContent = %s", s)
	}
	c.mu.Lock()
	args := string(c.args)
	c.mu.Unlock()
	if args != `{"paths":["a.go"]}` {
		t.Errorf("coordinator got arguments %s", args)
	}

	res, err = cs.CallTool(ctx, &mcp.CallToolParams{Name: "zentri_post_note", Arguments: map[string]any{"text": ""}})
	if err != nil || !res.IsError || res.Content[0].(*mcp.TextContent).Text != "note is empty" {
		t.Errorf("isError result = %s, %v", mustJSON(t, res), err)
	}

	_, err = cs.CallTool(ctx, &mcp.CallToolParams{Name: "zentri_context"})
	if err == nil || !strings.Contains(err.Error(), "path escapes the worktree") {
		t.Errorf("protocol error = %v", err)
	}
}

func TestShimSendsTheSessionTokenAsABearer(t *testing.T) {
	c := newCoordinator(t)
	cs := startShim(t, c.options())
	if _, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "zentri_context"}); err == nil {
		t.Fatal("want the coordinator's protocol error")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.auth) == 0 {
		t.Fatal("the coordinator saw no request")
	}
	for i, h := range c.auth {
		if h != "Bearer "+fakeToken {
			t.Errorf("request %d Authorization = %q", i, h)
		}
	}
}

func TestShimGivesUpWhenTheCoordinatorDoesNotAnswerInTime(t *testing.T) {
	c := newCoordinator(t)
	c.stall = make(chan struct{})
	t.Cleanup(func() { close(c.stall) }) // runs before the server closes
	o := c.options()
	o.StartTimeout = 150 * time.Millisecond
	down, _ := mcp.NewInMemoryTransports()
	begin := time.Now()
	err := Run(context.Background(), o, down)
	if err == nil || !strings.Contains(err.Error(), "did not answer within 150ms") {
		t.Fatalf("err = %v", err)
	}
	if took := time.Since(begin); took > 2*time.Second {
		t.Errorf("Run took %s", took)
	}
}

func TestShimExplainsARejectedToken(t *testing.T) {
	for _, tc := range []struct {
		status int
		want   string
	}{
		{http.StatusUnauthorized, "HTTP 401"},
		{http.StatusForbidden, "HTTP 403"},
	} {
		c := newCoordinator(t)
		c.refuse = tc.status
		down, _ := mcp.NewInMemoryTransports()
		err := Run(context.Background(), c.options(), down)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("status %d: err = %v", tc.status, err)
		}
		if err != nil && strings.Contains(err.Error(), fakeToken) {
			t.Errorf("status %d: the error leaks the token", tc.status)
		}
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
