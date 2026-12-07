// SPDX-License-Identifier: Apache-2.0

//go:build integration

package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/kb"
	"zentri.dev/zentri/server/internal/testdb"
)

// An agent searches over MCP until its budget is spent and is told so in a
// normal result. A REST search with its session token is charged to the
// same budget, and a person's search is not. The usage the session's owner
// reads names what went in.
func TestContextBudgetOverMCPAndREST(t *testing.T) {
	w := testdb.NewWorld(t)
	srv := w.Server(t)
	web := w.Project(t, "web").ID
	ben := w.User(t, "ben", domain.RoleEngineer)
	lead := w.User(t, "lea", domain.RoleLead)
	webPath := "/v1/projects/" + web.String()
	for i := range 5 {
		if res := w.Do(t, http.MethodPost, webPath+"/context", ben.Token, map[string]any{
			"title": fmt.Sprintf("Cache runbook %d", i), "body": "Flush the edge cache. " + strings.Repeat("Steps. ", 30)}); res.Status != http.StatusCreated {
			t.Fatalf("add: %d %s", res.Status, res.Body)
		}
	}
	if res := w.Do(t, http.MethodPatch, webPath, lead.Token, map[string]any{"context_budget_bytes": 1500}); res.Status != http.StatusOK ||
		!strings.Contains(string(res.Body), `"context_budget_bytes":1500`) {
		t.Fatalf("set budget: %d %s", res.Status, res.Body)
	}

	s, tok := w.Session(t, ben, web)
	agent := connectAgent(t, srv.URL, tok.Token)
	var got []kb.SessionResults
	for range 4 {
		text, _ := agent.call("zentri_search_context", map[string]any{"query": "flush the edge cache", "kinds": []string{"document"}})
		got = append(got, decode[kb.SessionResults](t, text))
	}
	last := got[len(got)-1]
	if len(got[0].Results) == 0 || len(last.Results) != 0 || !strings.Contains(last.Note, "budget is spent") ||
		last.Budget.LimitBytes != 1500 || last.Budget.UsedBytes > 1500 {
		t.Fatalf("first = %+v\nlast = %+v", got[0], last)
	}

	// The session's REST search is charged, and refused the same way.
	res := w.Do(t, http.MethodGet, webPath+"/context/search?q=edge+cache", tok.Token, nil)
	var rest kb.SessionResults
	if err := json.Unmarshal(res.Body, &rest); res.Status != http.StatusOK || err != nil || len(rest.Results) != 0 || rest.Note == "" {
		t.Fatalf("session REST search: %d %s", res.Status, res.Body)
	}
	// A person's search is not.
	res = w.Do(t, http.MethodGet, webPath+"/context/search?q=edge+cache", ben.Token, nil)
	if res.Status != http.StatusOK || strings.Contains(string(res.Body), `"budget"`) || !strings.Contains(string(res.Body), "Cache runbook") {
		t.Fatalf("person's search: %d %s", res.Status, res.Body)
	}

	usagePath := "/v1/sessions/" + s.ID.String() + "/context-usage"
	for name, token := range map[string]string{"owner": ben.Token, "lead": lead.Token, "session": tok.Token} {
		res := w.Do(t, http.MethodGet, usagePath, token, nil)
		var u kb.Usage
		if err := json.Unmarshal(res.Body, &u); res.Status != http.StatusOK || err != nil {
			t.Fatalf("%s usage: %d %s", name, res.Status, res.Body)
		}
		if u.UsedBytes != last.Budget.UsedBytes || len(u.Items) == 0 || !strings.HasPrefix(u.Items[0].Title, "Cache runbook") {
			t.Fatalf("%s usage = %s, want %d bytes used", name, res.Body, last.Budget.UsedBytes)
		}
	}
	other := w.ForeignAdmin(t)
	if res := w.Do(t, http.MethodGet, usagePath, other.Token, nil); res.Status != http.StatusNotFound && res.Status != http.StatusForbidden {
		t.Fatalf("another org's admin read the usage: %d %s", res.Status, res.Body)
	}
}

// Only a lead or admin sets the budget, within its bounds, and the change
// is audited.
func TestContextBudgetSetting(t *testing.T) {
	w := testdb.NewWorld(t)
	p := w.Project(t, "web")
	path := "/v1/projects/" + p.ID.String()
	eng := w.User(t, "ben", domain.RoleEngineer)
	lead := w.User(t, "lea", domain.RoleLead)

	res := w.Do(t, http.MethodGet, path, eng.Token, nil)
	if res.Status != http.StatusOK || !strings.Contains(string(res.Body), `"context_budget_bytes":65536`) {
		t.Fatalf("default: %d %s", res.Status, res.Body)
	}
	if res := w.Do(t, http.MethodPatch, path, eng.Token, map[string]any{"context_budget_bytes": 1}); res.Status != http.StatusForbidden {
		t.Fatalf("engineer sets: %d %s", res.Status, res.Body)
	}
	for _, bad := range []any{-1, 1<<20 + 1, "64KiB", 1.5} {
		if res := w.Do(t, http.MethodPatch, path, lead.Token, map[string]any{"context_budget_bytes": bad}); res.Status != http.StatusBadRequest {
			t.Errorf("budget %v: %d %s, want 400", bad, res.Status, res.Body)
		}
	}
	for _, good := range []int{0, 1 << 20} {
		res := w.Do(t, http.MethodPatch, path, lead.Token, map[string]any{"context_budget_bytes": good})
		if res.Status != http.StatusOK || !strings.Contains(string(res.Body), fmt.Sprintf(`"context_budget_bytes":%d`, good)) {
			t.Fatalf("budget %d: %d %s", good, res.Status, res.Body)
		}
	}
	// Setting one field keeps the other.
	if res := w.Do(t, http.MethodPatch, path, lead.Token, map[string]any{"edits_fail_open": true}); res.Status != http.StatusOK ||
		!strings.Contains(string(res.Body), `"context_budget_bytes":1048576`) {
		t.Fatalf("edits_fail_open alone: %d %s", res.Status, res.Body)
	}
	var n int
	if err := w.Owner.QueryRow(testdb.Ctx(t), `SELECT count(*) FROM audit_log WHERE action = 'project.update' AND target_id = $1
		AND detail ? 'context_budget_bytes'`, p.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("budget changes audited = %d, want 2", n)
	}
}
