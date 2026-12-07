// SPDX-License-Identifier: Apache-2.0

//go:build integration

package api_test

import (
	"strings"
	"testing"

	"zentri.dev/zentri/server/internal/testdb"
)

// TestSkillsVersionOverHTTP: register, queued start and runner finish
// refuse a skills_version that is not 24 lowercase hex digits with 400,
// and register records a good one on the session it starts.
func TestSkillsVersionOverHTTP(t *testing.T) {
	c := newCast(t)
	register := "/v1/projects/" + c.project.String() + "/intents"
	start := "/v1/intents/" + c.intent.String() + "/start"
	finish := "/v1/runners/" + c.runner.String() + "/runs/" + c.session.String() + "/finish"
	for _, bad := range []any{"ABCDEF012345678901234567", "abcdef01234567890123456", "abcdef0123456789012345678",
		"abcdef01234567890123456g", "", " abcdef012345678901234567", 42} {
		for _, req := range []struct {
			path  string
			token string
			body  map[string]any
		}{
			{register, c.owner.Token, map[string]any{"prompt": "Add a dark mode toggle to settings", "skills_version": bad}},
			{start, c.owner.Token, map[string]any{"skills_version": bad}},
			{finish, c.runnerTok.Token, map[string]any{"outcome": "done", "skills_version": bad}},
		} {
			res := c.w.Do(t, "POST", req.path, req.token, req.body)
			if res.Status != 400 || !strings.Contains(string(res.Body), "invalid_request") {
				t.Errorf("POST %s with skills_version %#v = %d %s, want 400 invalid_request", req.path, bad, res.Status, res.Body)
			}
		}
	}

	const version = "0123456789abcdef01234567"
	res := c.w.Do(t, "POST", register, c.owner.Token, map[string]any{
		"prompt": "Add a dark mode toggle to settings", "skills_version": version})
	var out struct {
		Session *struct {
			ID string `json:"id"`
		} `json:"session"`
	}
	res.JSON(t, &out)
	if res.Status/100 != 2 || out.Session == nil {
		t.Fatalf("register: %d %s", res.Status, res.Body)
	}
	var got *string
	if err := c.w.Owner.QueryRow(testdb.Ctx(t), `SELECT skills_version FROM sessions WHERE id = $1`, out.Session.ID).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got == nil || *got != version {
		t.Errorf("sessions.skills_version = %v, want %s", got, version)
	}
	// The table refuses a bad value even past the coordinator.
	if _, err := c.w.Owner.Exec(testdb.Ctx(t), `UPDATE sessions SET skills_version = 'nope' WHERE id = $1`, out.Session.ID); err == nil {
		t.Error("the sessions_skills_version_format check let 'nope' in")
	}
}
