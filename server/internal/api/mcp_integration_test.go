// SPDX-License-Identifier: Apache-2.0

//go:build integration

package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"zentri.dev/zentri/server/internal/claims"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/notices"
	"zentri.dev/zentri/server/internal/sessions"
	"zentri.dev/zentri/server/internal/testdb"
)

// bearer adds a token to every request, as the zentri mcp shim does.
type bearer struct{ token string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(r)
}

// agent is one session's MCP client over real HTTP.
type agent struct {
	t  *testing.T
	cs *sdk.ClientSession
}

func connectAgent(t *testing.T, url, token string) agent {
	t.Helper()
	transport := &sdk.StreamableClientTransport{
		Endpoint:             url + "/mcp",
		HTTPClient:           &http.Client{Transport: bearer{token}},
		DisableStandaloneSSE: true,
		MaxRetries:           -1,
	}
	cs, err := sdk.NewClient(&sdk.Implementation{Name: "test-agent", Version: "v0"}, nil).Connect(testdb.Ctx(t), transport, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return agent{t: t, cs: cs}
}

// call runs a tool and returns its text and its digest block, if any.
func (a agent) call(tool string, args map[string]any) (text, digest string) {
	a.t.Helper()
	res, err := a.cs.CallTool(testdb.Ctx(a.t), &sdk.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		a.t.Fatalf("%s: %v", tool, err)
	}
	if res.IsError {
		a.t.Fatalf("%s failed: %s", tool, res.Content[0].(*sdk.TextContent).Text)
	}
	switch len(res.Content) {
	case 1:
	case 2:
		digest = res.Content[1].(*sdk.TextContent).Text
	default:
		a.t.Fatalf("%s returned %d blocks", tool, len(res.Content))
	}
	return res.Content[0].(*sdk.TextContent).Text, digest
}

func decode[T any](t *testing.T, text string) T {
	t.Helper()
	var v T
	if err := json.Unmarshal([]byte(text), &v); err != nil {
		t.Fatalf("decode %q: %v", text, err)
	}
	return v
}

func granted(r claims.Result) []string {
	var out []string
	for _, c := range r.Granted {
		out = append(out, c.Path)
	}
	return out
}

func TestMCPOverHTTP(t *testing.T) {
	w := testdb.NewWorld(t)
	srv := w.Server(t)
	project := w.Project(t, "core").ID
	alice := w.User(t, "alice", domain.RoleEngineer)
	bob := w.User(t, "bob", domain.RoleEngineer)
	a, aTok := w.Session(t, alice, project)
	b, bTok := w.Session(t, bob, project)
	agentA, agentB := connectAgent(t, srv.URL, aTok.Token), connectAgent(t, srv.URL, bTok.Token)

	tools, err := agentA.cs.ListTools(testdb.Ctx(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools.Tools) != 14 {
		t.Errorf("listed %d tools, want 14", len(tools.Tools))
	}

	text, _ := agentA.call("zentri_claim_file", map[string]any{"paths": []string{"app/main.go"}})
	if got := decode[claims.Result](t, text); !slices.Equal(granted(got), []string{"app/main.go"}) {
		t.Fatalf("A's claim = %s", text)
	}

	// B asks for A's file. The denial names A, and B's own conflict notice
	// rides on the same result.
	text, digest := agentB.call("zentri_claim_file", map[string]any{"paths": []string{"app/main.go", "app/other.go"}})
	got := decode[claims.Result](t, text)
	if !slices.Equal(granted(got), []string{"app/other.go"}) || len(got.Denied) != 1 {
		t.Fatalf("B's claim = %s", text)
	}
	if h := got.Denied[0].Holder; h.SessionID != a.ID || h.UserHandle != "alice" {
		t.Errorf("denial names %+v, want alice's session %s", h, a.ID)
	}
	if !strings.HasPrefix(digest, "Zentri notices:") || !strings.Contains(digest, "alice") {
		t.Errorf("B's digest = %q", digest)
	}

	// A hears about it at the end of its next result, whatever the tool.
	text, digest = agentA.call("zentri_heartbeat", map[string]any{"activity": "fixing the router"})
	if hb := decode[struct {
		Session sessions.Session `json:"session"`
	}](t, text); hb.Session.Activity == nil || *hb.Session.Activity != "fixing the router" {
		t.Errorf("heartbeat = %s", text)
	}
	if !strings.Contains(digest, "bob") {
		t.Errorf("A's digest = %q", digest)
	}
	if _, digest = agentA.call("zentri_list_active_sessions", nil); digest != "" {
		t.Errorf("a digest repeated: %q", digest)
	}

	// The inbox returns the notice in full once, and acks it. The client
	// sends "arguments": null, which must not crash the server.
	text, _ = agentA.call("zentri_check_inbox", nil)
	inbox := decode[struct {
		Notices []notices.Notice `json:"notices"`
		More    bool             `json:"more"`
	}](t, text)
	if len(inbox.Notices) != 1 || inbox.Notices[0].Kind != domain.NoticeClaimConflict || inbox.More {
		t.Fatalf("A's inbox = %s", text)
	}
	if text, _ = agentA.call("zentri_check_inbox", map[string]any{"limit": 5}); !strings.Contains(text, `"notices":[]`) {
		t.Errorf("second inbox = %s", text)
	}

	text, _ = agentB.call("zentri_list_active_sessions", nil)
	others := decode[struct {
		Sessions []sessions.Summary `json:"sessions"`
	}](t, text).Sessions
	if len(others) != 1 || others[0].ID != a.ID || others[0].Activity == nil {
		t.Errorf("B sees sessions %s, want only A with its activity", text)
	}

	text, _ = agentB.call("zentri_post_note", map[string]any{"text": "need main.go soon", "session_id": a.ID})
	if to := decode[struct {
		To []uuid.UUID `json:"delivered_to"`
	}](t, text).To; !slices.Equal(to, []uuid.UUID{a.ID}) {
		t.Errorf("note went to %v", to)
	}

	text, digest = agentA.call("zentri_context", nil)
	for _, want := range []string{"Session " + a.ID.String(), "Activity: fixing the router",
		"You hold 1 claim(s): app/main.go.", b.ID.String() + ", bob", "Rules."} {
		if !strings.Contains(text, want) {
			t.Errorf("context does not say %q:\n%s", want, text)
		}
	}
	if !strings.Contains(digest, "need main.go soon") {
		t.Errorf("the note is not in A's digest: %q", digest)
	}

	text, _ = agentA.call("zentri_release_file", map[string]any{"paths": []string{"app/main.go"}})
	if !strings.Contains(text, `"released":["app/main.go"]`) {
		t.Errorf("release = %s", text)
	}
	text, _ = agentB.call("zentri_claim_file", map[string]any{"paths": []string{"app/main.go"}})
	if got := decode[claims.Result](t, text); !slices.Equal(granted(got), []string{"app/main.go"}) {
		t.Errorf("B's second claim = %s", text)
	}
}

func TestMCPRefusesOtherCallers(t *testing.T) {
	w := testdb.NewWorld(t)
	srv := w.Server(t)
	alice := w.User(t, "alice", domain.RoleEngineer)
	_, sTok := w.Session(t, alice, w.Project(t, "core").ID)
	const initialize = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18",` +
		`"capabilities":{},"clientInfo":{"name":"curl","version":"0"}}}`

	send := func(method, token string, header map[string]string) *http.Response {
		t.Helper()
		req, err := http.NewRequestWithContext(context.Background(), method, srv.URL+"/mcp", strings.NewReader(initialize))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		for k, v := range header {
			req.Header.Set(k, v)
		}
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		return res
	}

	if res := send("POST", "", nil); res.StatusCode != http.StatusUnauthorized || res.Header.Get("WWW-Authenticate") == "" {
		t.Errorf("no token: %d, WWW-Authenticate %q", res.StatusCode, res.Header.Get("WWW-Authenticate"))
	}
	if res := send("POST", "zt_not_a_token", nil); res.StatusCode != http.StatusUnauthorized {
		t.Errorf("bad token: %d, want 401", res.StatusCode)
	}
	if res := send("POST", alice.Token, nil); res.StatusCode != http.StatusForbidden {
		t.Errorf("user token: %d, want 403", res.StatusCode)
	}
	for _, m := range []string{"GET", "DELETE"} {
		if res := send(m, sTok.Token, nil); res.StatusCode != http.StatusMethodNotAllowed {
			t.Errorf("%s: %d, want 405", m, res.StatusCode)
		}
	}
	if res := send("POST", sTok.Token, map[string]string{"Origin": "https://evil.example"}); res.StatusCode != http.StatusForbidden {
		t.Errorf("cross-site Origin: %d, want 403", res.StatusCode)
	}
	if res := send("POST", sTok.Token, map[string]string{"Sec-Fetch-Site": "cross-site"}); res.StatusCode != http.StatusForbidden {
		t.Errorf("cross-site fetch: %d, want 403", res.StatusCode)
	}
	if res := send("POST", sTok.Token, nil); res.StatusCode != http.StatusOK {
		t.Errorf("session token with no Origin: %d, want 200", res.StatusCode)
	}
}
