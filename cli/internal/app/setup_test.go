// SPDX-License-Identifier: Apache-2.0

package app

import (
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

const bootstrapTokenID = "01900000-0000-7000-8000-0000000000d9"

// Two tokens shaped like real admin tokens, which these are not.
var (
	oldAdminToken  = "zt_a_" + strings.Repeat("FAKE", 10) + "old"
	fakeAdminToken = "zt_a_" + strings.Repeat("FAKE", 10) + "new"
)

func (h *harness) serveInvite() {
	h.api.handle("POST /v1/users/{id}/invites", reply(201, map[string]any{
		"id": "01900000-0000-7000-8000-0000000000c1", "user_id": bobID, "code": fakeInvite, "expires_at": "2026-11-24T10:15:00Z",
	}))
}

func forbidden(w http.ResponseWriter, _ *http.Request) { apiError(w, 403, "forbidden", "forbidden") }

func TestUsersInviteAddsANewUser(t *testing.T) {
	for _, c := range []struct {
		name string
		args []string
		role string
	}{
		{"default role", nil, "engineer"},
		{"named role", []string{"--role", "lead"}, "lead"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			h.login()
			h.shown = fakeInvite
			h.api.handle("GET /v1/users", reply(200, map[string]any{"users": []any{userFix(userID, "alice", "admin", nil)}}))
			h.api.handle("POST /v1/users", reply(201, userFix(bobID, "bob", c.role, nil)))
			h.serveInvite()
			out, _, err := h.run(append([]string{"users", "invite", "bob"}, c.args...)...)
			if err != nil {
				t.Fatal(err)
			}
			made := h.api.find("POST", "/v1/users")
			if len(made) != 1 || made[0].Body["handle"] != "bob" || made[0].Body["role"] != c.role {
				t.Fatalf("POST /v1/users = %+v", made)
			}
			for _, want := range []string{"Added bob (" + c.role + ").", "Invite for bob: " + fakeInvite, "(in 15m)", "zt join --server " + h.api.srv.URL + " --project web", "zt login --server " + h.api.srv.URL + " --invite -"} {
				if !strings.Contains(out, want) {
					t.Errorf("stdout lacks %q:\n%s", want, out)
				}
			}
		})
	}
}

// Inviting a user the org has renews their login and changes nothing else.
func TestUsersInviteRenewsAnExistingUser(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.shown = fakeInvite
	h.serveUsers()
	h.serveInvite()
	out, _, err := h.run("users", "invite", "bob")
	if err != nil {
		t.Fatal(err)
	}
	if len(h.api.find("POST", "/v1/users")) != 0 || len(h.api.find("POST", "/v1/users/"+bobID+"/invites")) != 1 {
		t.Fatalf("calls = %+v", h.api.calls)
	}
	if strings.Contains(out, "Added") {
		t.Fatalf("stdout = %q", out)
	}

	_, _, err = h.run("users", "invite", "bob", "--role", "admin")
	if err == nil || !strings.Contains(err.Error(), "bob is already here as engineer, and an invite does not change a role") {
		t.Fatalf("err = %v", err)
	}
	if n := len(h.api.find("POST", "/v1/users/"+bobID+"/invites")); n != 1 {
		t.Fatalf("%d invites, want the first only", n)
	}
}

func TestSetupCommandsSayWhoMayRunThem(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.api.handle("GET /v1/users", forbidden)
	h.api.handle("POST /v1/projects", forbidden)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"users", "ls"}, "only a lead or an admin may list users"},
		{[]string{"users", "invite", "bob"}, "only an admin may invite users"},
		{[]string{"projects", "create", "site"}, "only a lead or an admin may create a project"},
	} {
		if _, _, err := h.run(c.args...); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("zt %v: err = %v, want %q", c.args, err, c.want)
		}
	}
}

func TestUsersAndProjectsLs(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.api.handle("GET /v1/users", reply(200, map[string]any{"users": []any{
		userFix(userID, "alice", "admin", nil), userFix(bobID, "bob", "requester", "plain"),
	}}))
	out, _, err := h.run("users", "ls")
	if err != nil {
		t.Fatal(err)
	}
	if want := "HANDLE  ROLE       SKILL LEVEL\nalice   admin      default\nbob     requester  plain\n"; out != want {
		t.Fatalf("users ls = %q, want %q", out, want)
	}
	out, _, err = h.run("projects", "ls")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"web   " + projectID + "  denied", "allowed"} {
		if !strings.Contains(out, want) {
			t.Errorf("projects ls lacks %q:\n%s", want, out)
		}
	}
}

func TestProjectsCreate(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.api.handle("POST /v1/projects", reply(201, map[string]any{"id": projectID, "name": "site"}))
	out, _, err := h.run("projects", "create", "site", "--edits-fail-open")
	if err != nil {
		t.Fatal(err)
	}
	b := h.api.find("POST", "/v1/projects")[0].Body
	if b["name"] != "site" || b["edits_fail_open"] != true || b["case_insensitive_paths"] != false {
		t.Fatalf("body = %v", b)
	}
	if out != "Created project site.\n" {
		t.Fatalf("stdout = %q", out)
	}
}

// serveBootstrap is a coordinator on its first start. It answers /v1/me for
// the bootstrap token and for the login that alice's invite gives.
func (h *harness) serveBootstrap() {
	h.serveRedeem()
	h.serveInvite()
	h.api.handle("GET /v1/users", reply(200, map[string]any{"users": []any{userFix(bobID, "admin", "admin", nil)}}))
	h.api.handle("POST /v1/users", reply(201, userFix(userID, "alice", "admin", nil)))
	h.api.handle("POST /v1/projects", reply(201, map[string]any{"id": projectID, "name": "site"}))
	h.api.handle("POST /v1/tokens/{id}/revoke", reply(200, map[string]any{"id": bootstrapTokenID, "kind": "admin"}))
}

func TestBootstrapLogsInAndRevokesTheBootstrapToken(t *testing.T) {
	h := newHarness(t)
	h.serveBootstrap()
	h.stdin = "server-1  | " + oldAdminToken + "\nserver-1  | Zentri bootstrap admin token (shown once, store it now):\nserver-1  | " + fakeAdminToken + "\nserver-1  | listening\n"
	out, _, err := h.run("admin", "bootstrap", "--server", h.api.srv.URL, "--handle", "alice", "--project", "site")
	if err != nil {
		t.Fatal(err)
	}
	made := h.api.find("POST", "/v1/users")
	if len(made) != 1 || made[0].Body["handle"] != "alice" || made[0].Body["role"] != "admin" {
		t.Fatalf("POST /v1/users = %+v", made)
	}
	if made[0].Auth != "Bearer "+fakeAdminToken {
		t.Fatal("the user was not added with the last token in the log")
	}
	if p := h.api.find("POST", "/v1/projects"); len(p) != 1 || p[0].Body["name"] != "site" {
		t.Fatalf("POST /v1/projects = %+v", p)
	}
	// The fake /v1/me reports one token ID for every caller.
	revoked := h.api.find("POST", "/v1/tokens/01900000-0000-7000-8000-0000000000d1/revoke")
	if len(revoked) != 1 || revoked[0].Auth != "Bearer "+fakeUserToken {
		t.Fatalf("revoke calls = %+v, want one by the new login", revoked)
	}
	for _, want := range []string{"Logged in to", "Revoked the bootstrap token.", "Invite a second admin"} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
}

// The bootstrap token is the only way in until the new login works, so
// nothing revokes it when the login fails, or when the person keeps it.
func TestBootstrapKeepsTheTokenUntilTheLoginWorks(t *testing.T) {
	revokes := func(h *harness) bool {
		return slices.ContainsFunc(h.api.calls, func(c call) bool { return strings.HasSuffix(c.Path, "/revoke") })
	}

	h := newHarness(t)
	h.stdin = fakeAdminToken
	h.serveInvite()
	h.serveUsers()
	h.api.handle("POST /v1/auth/redeem", func(w http.ResponseWriter, _ *http.Request) { apiError(w, 500, "internal", "boom") })
	if _, _, err := h.run("admin", "bootstrap", "--server", h.api.srv.URL, "--handle", "alice"); err == nil {
		t.Fatal("a failed login passed")
	}
	if revokes(h) {
		t.Fatal("zt revoked the only admin credential")
	}

	h = newHarness(t)
	h.stdin = fakeAdminToken
	h.serveBootstrap()
	out, _, err := h.run("admin", "bootstrap", "--server", h.api.srv.URL, "--handle", "alice", "--keep-token")
	if err != nil {
		t.Fatal(err)
	}
	if revokes(h) || !strings.Contains(out, "Kept the bootstrap token.") {
		t.Fatalf("--keep-token: revoked %v, stdout %q", revokes(h), out)
	}
}

func TestBootstrapRefusesBadInputBeforeAnyCall(t *testing.T) {
	for _, c := range []struct {
		name, stdin, want string
		tty               bool
	}{
		{name: "no token", stdin: "server-1  | listening\n", want: "stdin holds no bootstrap token"},
		{name: "a token cut short", stdin: fakeAdminToken[:20], want: "stdin holds no bootstrap token"},
		{name: "a terminal", tty: true, want: "pipe the coordinator's log to this command"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			h.stdin, h.tty = c.stdin, c.tty
			_, _, err := h.run("admin", "bootstrap", "--server", h.api.srv.URL, "--handle", "alice")
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want %q", err, c.want)
			}
			if n := h.api.count(); n != 0 {
				t.Fatalf("%d API calls", n)
			}
		})
	}
}

// A spent token names the cause.
func TestBootstrapWithARevokedToken(t *testing.T) {
	h := newHarness(t)
	h.stdin = fakeAdminToken
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { apiError(w, 401, "unauthorized", "unauthorized") }))
	defer srv.Close()
	_, _, err := h.run("admin", "bootstrap", "--server", srv.URL, "--handle", "alice")
	if err == nil || !strings.Contains(err.Error(), "does not accept this bootstrap token") {
		t.Fatalf("err = %v", err)
	}
}

func TestIntegrationTokenGoesToANewPrivateFile(t *testing.T) {
	fake := "zt_i_" + strings.Repeat("FAKE", 10) + "new"
	out := filepath.Join(t.TempDir(), "check-token")
	args := []string{"admin", "integration-token", "merge-check", "--scope", "checks:read", "--out", out}

	// A refusal leaves no file behind.
	h := newHarness(t)
	h.login()
	h.api.handle("POST /v1/integration-tokens", forbidden)
	if _, _, err := h.run(args...); err == nil || !strings.Contains(err.Error(), "only an admin may issue an integration token") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(out); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("stat after a refusal: %v", err)
	}

	h = newHarness(t)
	h.login()
	h.api.handle("POST /v1/integration-tokens", reply(201, map[string]any{"token": fake}))
	if _, _, err := h.run(args...); err != nil {
		t.Fatal(err)
	}
	b := h.api.find("POST", "/v1/integration-tokens")[0].Body
	if b["label"] != "merge-check" || b["scope"] != "checks:read" {
		t.Fatalf("body = %v", b)
	}
	got, err := os.ReadFile(out)
	if err != nil || string(got) != fake+"\n" {
		t.Fatalf("file = %q, %v", got, err)
	}
	if fi, _ := os.Stat(out); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", fi.Mode())
	}

	// An existing file is neither replaced nor removed, and no token is issued.
	if _, _, err := h.run(args...); err == nil {
		t.Fatal("zt replaced a token file")
	}
	if n := len(h.api.find("POST", "/v1/integration-tokens")); n != 1 {
		t.Fatalf("%d tokens issued, want 1", n)
	}
	if again, _ := os.ReadFile(out); string(again) != fake+"\n" {
		t.Fatal("the first token is gone")
	}
}
