// SPDX-License-Identifier: Apache-2.0

package app

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// fakeLinkCode is shaped like a link code and says it is not real. Link
// codes carry no secret prefix, so the leak check does not apply.
const fakeLinkCode = "ZL-FAKE-TEST-0000"

func (h *harness) serveUsers() {
	h.api.handle("GET /v1/users", reply(200, map[string]any{"users": []any{
		map[string]any{"id": userID, "handle": "alice", "role": "admin"},
		map[string]any{"id": bobID, "handle": "bob", "role": "engineer"},
	}}))
}

func (h *harness) serveLinkCode(path string) {
	h.api.handle("POST "+path, reply(201, map[string]any{
		"code": fakeLinkCode, "expires_at": h.now.Add(10 * time.Minute).Format(time.RFC3339),
	}))
}

func TestSlackLinkPrintsTheCodeOnceWithTheSlackCommand(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.serveLinkCode("/v1/me/slack-link-code")

	out, _, err := h.run("slack", "link")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Link code: " + fakeLinkCode + "\n",
		"Expires: " + stamp(h.now.Add(10*time.Minute)) + " (in 10m)",
		"  /zentri link " + fakeLinkCode + "\n",
		"not shown again",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
	if n := strings.Count(out, fakeLinkCode); n != 2 {
		t.Errorf("the code is printed %d times, want once and once in the command:\n%s", n, out)
	}
	if mints := h.api.find("POST", "/v1/me/slack-link-code"); len(mints) != 1 || mints[0].Auth != "Bearer "+fakeUserToken {
		t.Fatalf("mints = %+v", mints)
	}
	if users := h.api.find("GET", "/v1/users"); len(users) != 0 {
		t.Fatalf("a code for oneself needs no user list: %+v", users)
	}
}

func TestSlackLinkForAnotherUserResolvesTheHandle(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.serveUsers()
	h.serveLinkCode("/v1/users/" + bobID + "/slack-link-code")

	out, _, err := h.run("slack", "link", "--user", "@Bob")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Link code for bob: "+fakeLinkCode) || !strings.Contains(out, "Hand it to bob privately") ||
		!strings.Contains(out, "/zentri link "+fakeLinkCode) {
		t.Fatalf("stdout = %q", out)
	}
	if n := len(h.api.find("POST", "/v1/users/"+bobID+"/slack-link-code")); n != 1 {
		t.Fatalf("%d mints for bob", n)
	}

	before := h.api.count()
	_, _, err = h.run("slack", "link", "--user", "carol")
	if err == nil || !strings.Contains(err.Error(), `no user has the handle "carol"`) {
		t.Fatalf("err = %v, want an unknown handle refused", err)
	}
	if got := h.api.find("POST", "/v1/users/"+bobID+"/slack-link-code"); len(got) != 1 || h.api.count() != before+1 {
		t.Fatal("an unknown handle reached past the user list")
	}
}

func TestSlackUserFlagNeedsAnAdmin(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.api.handle("GET /v1/users", func(w http.ResponseWriter, _ *http.Request) {
		apiError(w, 403, "forbidden", "forbidden")
	})
	for _, args := range [][]string{{"slack", "link", "--user", "bob"}, {"slack", "unlink", "--user", "bob"}} {
		_, _, err := h.run(args...)
		if err == nil || err.Error() != errAdminOnly.Error() {
			t.Errorf("zt %s: err = %v, want %v", strings.Join(args, " "), err, errAdminOnly)
		}
	}
}

func TestSlackUnlinkSaysWhetherThereWasALink(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.serveUsers()
	removed := map[string]bool{"/v1/me/slack-link": true, "/v1/users/" + bobID + "/slack-link": true}
	unlink := func(w http.ResponseWriter, r *http.Request) {
		was := removed[r.URL.Path]
		removed[r.URL.Path] = false
		writeReply(w, 200, map[string]any{"unlinked": was})
	}
	h.api.handle("DELETE /v1/me/slack-link", unlink)
	h.api.handle("DELETE /v1/users/{id}/slack-link", unlink)

	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"slack", "unlink"}, "Unlinked your Slack account.\n"},
		{[]string{"slack", "unlink"}, "You had no Slack link.\n"},
		{[]string{"slack", "unlink", "--user", "bob"}, "Unlinked bob's Slack account.\n"},
		{[]string{"slack", "unlink", "--user", "bob"}, "bob had no Slack link.\n"},
	} {
		out, _, err := h.run(c.args...)
		if err != nil || out != c.want {
			t.Errorf("zt %s = %q, %v; want %q", strings.Join(c.args, " "), out, err, c.want)
		}
	}
	if n := len(h.api.find("DELETE", "/v1/users/"+bobID+"/slack-link")); n != 2 {
		t.Fatalf("%d unlinks of bob, want 2", n)
	}
}

func TestSlackStatusShowsTheLink(t *testing.T) {
	h := newHarness(t)
	h.login()
	linked := false
	h.api.handle("GET /v1/me/slack-link", func(w http.ResponseWriter, _ *http.Request) {
		if !linked {
			writeReply(w, 200, map[string]any{"linked": false})
			return
		}
		writeReply(w, 200, map[string]any{"linked": true, "slack_team_id": "T0ACME", "slack_user_id": "U0ALICE",
			"linked_at": "2026-11-24T09:00:00Z"})
	})

	out, _, err := h.run("slack", "status")
	if err != nil || out != "Not linked to Slack. Run zt slack link for a code.\n" {
		t.Fatalf("unlinked status = %q, %v", out, err)
	}
	linked = true
	out, _, err = h.run("slack", "status")
	want := "Linked to Slack user U0ALICE in workspace T0ACME since " + stamp(time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC)) + ".\n"
	if err != nil || out != want {
		t.Fatalf("linked status = %q, %v; want %q", out, err, want)
	}
}
