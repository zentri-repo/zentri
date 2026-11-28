// SPDX-License-Identifier: Apache-2.0

//go:build integration

package api_test

import (
	"net/http"
	"testing"

	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/testdb"
)

type projectView struct {
	ID            string `json:"id"`
	EditsFailOpen *bool  `json:"edits_fail_open"`
}

// projectOf decodes a project answer and checks it carries edits_fail_open.
func projectOf(t *testing.T, res testdb.Response, want int) projectView {
	t.Helper()
	if res.Status != want {
		t.Fatalf("%d %s, want %d", res.Status, res.Body, want)
	}
	var p projectView
	res.JSON(t, &p)
	if p.EditsFailOpen == nil {
		t.Fatalf("edits_fail_open missing from %s", res.Body)
	}
	return p
}

func TestProjectEditsFailOpen(t *testing.T) {
	w := testdb.NewWorld(t)
	ctx := testdb.Ctx(t)
	lead := w.User(t, "lead", domain.RoleLead)
	eng := w.User(t, "eng", domain.RoleEngineer)

	// Off unless asked for at creation.
	plain := projectOf(t, w.Do(t, "POST", "/v1/projects", lead.Token, map[string]any{"name": "plain"}), http.StatusCreated)
	if *plain.EditsFailOpen {
		t.Fatal("a new project fails open by default")
	}
	open := projectOf(t, w.Do(t, "POST", "/v1/projects", lead.Token,
		map[string]any{"name": "open", "edits_fail_open": true}), http.StatusCreated)
	if !*open.EditsFailOpen {
		t.Fatal("edits_fail_open: true at creation was dropped")
	}

	// The list carries it.
	res := w.Do(t, "GET", "/v1/projects", eng.Token, nil)
	var list struct {
		Projects []projectView `json:"projects"`
	}
	res.JSON(t, &list)
	seen := map[string]bool{}
	for _, p := range list.Projects {
		if p.EditsFailOpen == nil {
			t.Fatalf("list entry without edits_fail_open: %s", res.Body)
		}
		seen[p.ID] = *p.EditsFailOpen
	}
	if seen[plain.ID] || !seen[open.ID] {
		t.Fatalf("list = %s", res.Body)
	}

	// Lead and above may change it. An engineer and a session may not.
	path := "/v1/projects/" + plain.ID
	s, sess := w.Session(t, eng, w.Project(t, "core").ID)
	for name, tok := range map[string]string{"engineer": eng.Token, "session": sess.Token} {
		if res := w.Do(t, "PATCH", path, tok, map[string]any{"edits_fail_open": true}); res.Status != http.StatusForbidden {
			t.Errorf("%s PATCH: %d %s, want 403", name, res.Status, res.Body)
		}
	}
	if p := projectOf(t, w.Do(t, "PATCH", path, lead.Token, map[string]any{"edits_fail_open": true}), http.StatusOK); !*p.EditsFailOpen {
		t.Fatal("PATCH true did not turn it on")
	}
	if p := projectOf(t, w.Do(t, "GET", path, eng.Token, nil), http.StatusOK); !*p.EditsFailOpen {
		t.Fatal("GET after PATCH reads it off")
	}
	if p := projectOf(t, w.Do(t, "PATCH", path, w.Admin.Token, map[string]any{"edits_fail_open": false}), http.StatusOK); *p.EditsFailOpen {
		t.Fatal("PATCH false did not turn it off")
	}
	for name, body := range map[string]any{"empty": map[string]any{}, "null": map[string]any{"edits_fail_open": nil},
		"a string": map[string]any{"edits_fail_open": "yes"}, "the name": map[string]any{"name": "renamed"}} {
		if res := w.Do(t, "PATCH", path, lead.Token, body); res.Status != http.StatusBadRequest {
			t.Errorf("PATCH %s: %d %s, want 400", name, res.Status, res.Body)
		}
	}

	// A session token reads its own project with the setting in it.
	open2 := projectOf(t, w.Do(t, "PATCH", "/v1/projects/"+s.ProjectID.String(), lead.Token,
		map[string]any{"edits_fail_open": true}), http.StatusOK)
	if p := projectOf(t, w.Do(t, "GET", "/v1/projects/"+s.ProjectID.String(), sess.Token, nil), http.StatusOK); p.ID != open2.ID || !*p.EditsFailOpen {
		t.Fatalf("session read = %+v, want its project failing open", p)
	}

	// Each change is audited with who made it.
	var n int
	if err := w.Owner.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action = 'project.update' AND target_id = $1`,
		plain.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("project.update entries for plain = %d, want 2", n)
	}
	var actor string
	if err := w.Owner.QueryRow(ctx, `SELECT actor_id::text FROM audit_log WHERE action = 'project.update' AND target_id = $1
		AND detail->>'edits_fail_open' = 'true'`, plain.ID).Scan(&actor); err != nil {
		t.Fatal(err)
	}
	if actor != lead.P.UserID.String() {
		t.Fatalf("audit actor = %s, want the lead %s", actor, lead.P.UserID)
	}
}
