// SPDX-License-Identifier: Apache-2.0

//go:build integration

package api_test

import (
	"net/http"
	"testing"

	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/testdb"
)

// PUT /v1/users/{user_id}/skill-level: an admin sets anyone's level, a user
// sets their own, null clears it, and each change is audited. It runs as
// zentri_app, so it also proves the column grant.
func TestSetSkillLevel(t *testing.T) {
	w := testdb.NewWorld(t)
	ctx := testdb.Ctx(t)
	alice := w.User(t, "alice", domain.RoleEngineer)
	bob := w.User(t, "bob", domain.RoleEngineer)
	lead := w.User(t, "lead", domain.RoleLead)
	path := "/v1/users/" + alice.P.UserID.String() + "/skill-level"
	level := func(res testdb.Response, want int) *string {
		t.Helper()
		if res.Status != want {
			t.Fatalf("%d %s, want %d", res.Status, res.Body, want)
		}
		var u struct {
			Handle     string  `json:"handle"`
			SkillLevel *string `json:"skill_level"`
		}
		res.JSON(t, &u)
		if u.Handle != "alice" {
			t.Fatalf("answer names %q, want alice", u.Handle)
		}
		return u.SkillLevel
	}

	if got := level(w.Do(t, "PUT", path, w.Admin.Token, map[string]any{"skill_level": "plain"}), http.StatusOK); got == nil || *got != "plain" {
		t.Fatalf("admin set = %v, want plain", got)
	}
	if got := level(w.Do(t, "PUT", path, alice.Token, map[string]any{"skill_level": "technical"}), http.StatusOK); got == nil || *got != "technical" {
		t.Fatalf("self set = %v, want technical", got)
	}
	for name, c := range map[string]testdb.Caller{"another engineer": bob, "a lead": lead} {
		if res := w.Do(t, "PUT", path, c.Token, map[string]any{"skill_level": "plain"}); res.Status != http.StatusForbidden {
			t.Errorf("%s: %d %s, want 403", name, res.Status, res.Body)
		}
	}
	if res := w.Do(t, "PUT", path, w.ForeignAdmin(t).Token, map[string]any{"skill_level": "plain"}); res.Status != http.StatusNotFound {
		t.Errorf("foreign admin: %d %s, want 404", res.Status, res.Body)
	}
	for name, body := range map[string]any{"empty": map[string]any{}, "unknown level": map[string]any{"skill_level": "expert"},
		"a number": map[string]any{"skill_level": 1}} {
		if res := w.Do(t, "PUT", path, w.Admin.Token, body); res.Status != http.StatusBadRequest {
			t.Errorf("%s: %d %s, want 400", name, res.Status, res.Body)
		}
	}
	// The refusals changed nothing.
	var stored *string
	if err := w.Owner.QueryRow(ctx, `SELECT skill_level FROM users WHERE id = $1`, alice.P.UserID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored == nil || *stored != "technical" {
		t.Fatalf("stored = %v after refusals, want technical", stored)
	}
	if got := level(w.Do(t, "PUT", path, alice.Token, map[string]any{"skill_level": nil}), http.StatusOK); got != nil {
		t.Fatalf("null left %s, want it cleared", *got)
	}

	// One audit entry per change, naming who made it and the new level.
	rows, err := w.Owner.Query(ctx, `SELECT actor_id::text, detail->>'skill_level' FROM audit_log
		WHERE action = 'user.skill_level.set' AND target_id = $1 ORDER BY seq`, alice.P.UserID.String())
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	type entry struct {
		actor string
		level *string
	}
	var got []entry
	for rows.Next() {
		var e entry
		if err := rows.Scan(&e.actor, &e.level); err != nil {
			t.Fatal(err)
		}
		got = append(got, e)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	want := []struct {
		actor string
		level string
	}{{w.Admin.P.UserID.String(), "plain"}, {alice.P.UserID.String(), "technical"}, {alice.P.UserID.String(), ""}}
	if len(got) != len(want) {
		t.Fatalf("%d audit entries, want %d", len(got), len(want))
	}
	for i, e := range got {
		l := ""
		if e.level != nil {
			l = *e.level
		}
		if e.actor != want[i].actor || l != want[i].level {
			t.Errorf("entry %d = %s %q, want %s %q", i, e.actor, l, want[i].actor, want[i].level)
		}
	}
}
