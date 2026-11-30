// SPDX-License-Identifier: Apache-2.0

package app

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// userFix is a User answer, with no skill_level key when level is nil.
func userFix(id, handle, role string, level any) map[string]any {
	u := map[string]any{"id": id, "org_id": orgID, "handle": handle, "role": role, "display_name": handle, "created_at": "2026-11-01T00:00:00Z"}
	if level != nil {
		u["skill_level"] = level
	}
	return u
}

// serveSkill answers PUT skill-level with the level the request sent.
func serveSkill(h *harness) {
	h.api.handle("PUT /v1/users/{id}/skill-level", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			SkillLevel any `json:"skill_level"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		handle := map[string]string{userID: "alice", bobID: "bob"}[r.PathValue("id")]
		writeReply(w, 200, userFix(r.PathValue("id"), handle, "engineer", in.SkillLevel))
	})
}

// sentLevel returns the one PUT to id's skill level, and fails unless its
// body has the skill_level key.
func sentLevel(t *testing.T, h *harness, id string) any {
	t.Helper()
	puts := h.api.find("PUT", "/v1/users/"+id+"/skill-level")
	if len(puts) != 1 {
		t.Fatalf("PUT calls = %+v, want one", puts)
	}
	v, ok := puts[0].Body["skill_level"]
	if !ok {
		t.Fatalf("body %v has no skill_level; an empty body is refused", puts[0].Body)
	}
	return v
}

// Your own handle resolves through /v1/me, so a user who may not list the
// org still sets their own level.
func TestSetSkillSetsYourOwnLevel(t *testing.T) {
	h := newHarness(t)
	h.login()
	serveSkill(h)
	h.api.handle("GET /v1/users", func(w http.ResponseWriter, _ *http.Request) { apiError(w, 403, "forbidden", "forbidden") })
	out, _, err := h.run("users", "set-skill", "alice", "plain")
	if err != nil {
		t.Fatal(err)
	}
	if got := sentLevel(t, h, userID); got != "plain" {
		t.Fatalf("sent %v, want plain", got)
	}
	if want := "alice now has skill level plain.\n"; out != want {
		t.Fatalf("stdout = %q, want %q", out, want)
	}
}

// default sends null, which clears the level so the role decides.
func TestSetSkillDefaultClearsTheLevel(t *testing.T) {
	h := newHarness(t)
	h.login()
	serveSkill(h)
	out, _, err := h.run("users", "set-skill", "alice", "default")
	if err != nil {
		t.Fatal(err)
	}
	if got := sentLevel(t, h, userID); got != nil {
		t.Fatalf("sent %v, want null", got)
	}
	if !strings.Contains(out, "alice has no skill level set, so their role (engineer) decides.") {
		t.Fatalf("stdout = %q", out)
	}
}

// Another handle resolves through the user list.
func TestSetSkillSetsAnotherUsersLevel(t *testing.T) {
	h := newHarness(t)
	h.login()
	serveSkill(h)
	h.api.handle("GET /v1/users", reply(200, map[string]any{"users": []any{
		userFix(userID, "alice", "admin", nil), userFix(bobID, "bob", "engineer", "technical"),
	}}))
	if _, _, err := h.run("users", "set-skill", "bob", "plain"); err != nil {
		t.Fatal(err)
	}
	if got := sentLevel(t, h, bobID); got != "plain" {
		t.Fatalf("sent %v, want plain", got)
	}
}

// Nothing is sent for a level zt does not know, a handle it cannot find, or
// a caller who may not list other users. A refused PUT says who may set it.
func TestSetSkillRefusals(t *testing.T) {
	for _, c := range []struct {
		name  string
		args  []string
		users http.HandlerFunc
		want  string
	}{
		{"unknown level", []string{"alice", "expert"}, nil, `level "expert" is not one of plain, technical, default`},
		{"unknown handle", []string{"carol", "plain"}, reply(200, map[string]any{"users": []any{userFix(bobID, "bob", "engineer", nil)}}), "no user carol in this org"},
		{"not an admin", []string{"bob", "plain"}, func(w http.ResponseWriter, _ *http.Request) { apiError(w, 403, "forbidden", "forbidden") },
			"bob is not you, and only an admin sets another user's skill level"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			h.login()
			serveSkill(h)
			if c.users != nil {
				h.api.handle("GET /v1/users", c.users)
			}
			_, _, err := h.run(append([]string{"users", "set-skill"}, c.args...)...)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want %q", err, c.want)
			}
			h.api.mu.Lock()
			for _, call := range h.api.calls {
				if call.Method == http.MethodPut {
					t.Errorf("zt sent %s %s", call.Method, call.Path)
				}
			}
			h.api.mu.Unlock()
			if c.users == nil && h.api.count() != 0 {
				t.Fatalf("an unknown level reached the API: %d calls", h.api.count())
			}
		})
	}

	// A lead may list users but not set another user's level.
	h := newHarness(t)
	h.login()
	h.api.handle("GET /v1/users", reply(200, map[string]any{"users": []any{userFix(bobID, "bob", "engineer", nil)}}))
	h.api.handle("PUT /v1/users/{id}/skill-level", func(w http.ResponseWriter, _ *http.Request) { apiError(w, 403, "forbidden", "forbidden") })
	_, _, err := h.run("users", "set-skill", "bob", "plain")
	if err == nil || !strings.Contains(err.Error(), "only an admin, or the user with their own user token, may set it") {
		t.Fatalf("err = %v", err)
	}
}
