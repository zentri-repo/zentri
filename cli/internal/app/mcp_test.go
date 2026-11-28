// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// serveMCP mounts a go-sdk coordinator at /mcp that wants the session token.
func (f *fakeAPI) serveMCP() {
	srv := mcp.NewServer(&mcp.Implementation{Name: "zentri", Version: "test"}, &mcp.ServerOptions{Instructions: "Claim first."})
	srv.AddTool(&mcp.Tool{Name: "zentri_heartbeat", InputSchema: map[string]any{"type": "object"}},
		func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "ok"}}}, nil
		})
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	f.handle("POST /mcp", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+fakeSessionToken {
			apiError(w, 401, "unauthorized", "bad token")
			return
		}
		h.ServeHTTP(w, r)
	})
}

// sessionEnv gives the harness the environment zt start gives an agent, with
// the session token in a private file.
func (h *harness) sessionEnv() {
	h.t.Helper()
	file := filepath.Join(h.t.TempDir(), "session.token")
	if err := os.WriteFile(file, []byte(fakeSessionToken+"\n"), 0o600); err != nil {
		h.t.Fatal(err)
	}
	h.env["ZENTRI_SERVER"] = h.api.srv.URL
	h.env["ZENTRI_SESSION_ID"] = sessionID
	h.env["ZENTRI_SESSION_TOKEN_FILE"] = file
}

const mcpHandshake = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"agent","version":"1"}}}
{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}
{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}
`

// agentStdio plays the agent's side of stdio: it sends the handshake and
// hangs up once the reply to the last request is out, as an agent would.
func (h *harness) agentStdio() {
	pr, pw := io.Pipe()
	seen := &replyWatch{want: `"id":2`, done: make(chan struct{})}
	h.in, h.tap = pr, seen
	go func() {
		_, _ = io.WriteString(pw, mcpHandshake)
		select {
		case <-seen.done:
		case <-time.After(10 * time.Second):
		}
		_ = pw.Close()
	}()
}

type replyWatch struct {
	mu   sync.Mutex
	buf  strings.Builder
	want string
	done chan struct{}
}

func (w *replyWatch) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	hadIt := strings.Contains(w.buf.String(), w.want)
	w.buf.Write(p)
	if !hadIt && strings.Contains(w.buf.String(), w.want) {
		close(w.done)
	}
	return len(p), nil
}

func TestMCPServesTheCoordinatorsToolsOnStdio(t *testing.T) {
	h := newHarness(t)
	h.api.serveMCP()
	h.sessionEnv()
	h.agentStdio()
	out, _, err := h.run("mcp")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"zentri_heartbeat"`) || !strings.Contains(out, `"instructions":"Claim first."`) {
		t.Errorf("stdout = %s", out)
	}
	calls := h.api.find("POST", "/mcp")
	if len(calls) == 0 || calls[0].Auth != "Bearer "+fakeSessionToken {
		t.Errorf("the coordinator saw %+v", calls)
	}
}

func TestMCPPrefersTheTokenVariableOverTheFile(t *testing.T) {
	h := newHarness(t)
	h.api.serveMCP()
	h.env["ZENTRI_SERVER"] = h.api.srv.URL
	h.env["ZENTRI_SESSION_TOKEN"] = fakeSessionToken
	h.env["ZENTRI_SESSION_TOKEN_FILE"] = filepath.Join(t.TempDir(), "missing")
	h.agentStdio()
	if out, _, err := h.run("mcp"); err != nil || !strings.Contains(out, `"zentri_heartbeat"`) {
		t.Fatalf("out = %s, err = %v", out, err)
	}
}

func TestMCPFailsClearlyWithoutAUsableToken(t *testing.T) {
	h := newHarness(t)
	h.api.serveMCP()
	h.sessionEnv()
	if err := os.Chmod(h.env["ZENTRI_SESSION_TOKEN_FILE"], 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.run("mcp"); err == nil || !strings.Contains(err.Error(), "chmod 600") {
		t.Errorf("group-readable token file: err = %v", err)
	}

	delete(h.env, "ZENTRI_SESSION_TOKEN_FILE")
	if _, _, err := h.run("mcp"); err == nil || !strings.Contains(err.Error(), "no session token") {
		t.Errorf("no token: err = %v", err)
	}

	h.env["ZENTRI_SESSION_TOKEN"] = "zt_s_FAKE-revoked-token-not-real"
	if _, _, err := h.run("mcp"); err == nil || !strings.Contains(err.Error(), "HTTP 401") {
		t.Errorf("rejected token: err = %v", err)
	}

	h.env["ZENTRI_SERVER"] = "http://coordinator.example.com"
	if _, _, err := h.run("mcp"); err == nil {
		t.Error("plain http to a remote host: want an error")
	}
}
