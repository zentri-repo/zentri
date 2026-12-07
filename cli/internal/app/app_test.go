// SPDX-License-Identifier: Apache-2.0

package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"zentri.dev/zentri/cli/internal/client"
	"zentri.dev/zentri/cli/internal/local"
)

const prompt = "add CSV export to the reports page"

func mode(t *testing.T, path string) os.FileMode {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}

func TestLoginSavesPrivateConfigAndPrintsIdentityNotToken(t *testing.T) {
	h := newHarness(t)
	h.api.handle("POST /v1/auth/redeem", reply(201, map[string]any{
		"token": fakeUserToken,
		"token_info": map[string]any{
			"id": "01900000-0000-7000-8000-0000000000d1", "kind": "user", "display_prefix": fakeUserToken[:9],
			"user_id": userID, "scopes": []string{}, "created_at": "2026-11-24T10:00:00Z",
		},
		"user": map[string]any{"id": userID, "org_id": orgID, "handle": "alice", "role": "member", "display_name": "Alice", "created_at": "2026-11-24T10:00:00Z"},
	}))

	out, _, err := h.run("login", "--server", h.api.srv.URL, "--invite", fakeInvite, "--project", "web")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "@alice") || !strings.Contains(out, "member") {
		t.Fatalf("login output does not name the user:\n%s", out)
	}
	path := h.env["ZENTRI_CONFIG"]
	if m := mode(t, path); m != 0o600 {
		t.Fatalf("config mode %04o, want 0600", m)
	}
	if m := mode(t, filepath.Dir(path)); m != 0o700 {
		t.Fatalf("config dir mode %04o, want 0700", m)
	}
	cfg, err := local.LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.TokenStore != local.TokenInKeychain || cfg.Token != "" || cfg.Handle != "alice" || cfg.Project != "web" || cfg.Server != h.api.srv.URL {
		t.Fatalf("config = %+v", cfg)
	}
	if tok, err := h.keyring.Get(local.KeychainService, "alice@"+h.api.srv.URL); err != nil || tok != fakeUserToken {
		t.Fatalf("the keychain does not hold the token: %v", err)
	}
	if !strings.Contains(out, "Saved your token to the OS keychain (service zentri, account alice@"+h.api.srv.URL+").") {
		t.Fatalf("login output does not say where the token went:\n%s", out)
	}
	redeem := h.api.find("POST", "/v1/auth/redeem")
	if len(redeem) != 1 || redeem[0].Body["code"] != fakeInvite || redeem[0].Auth != "" {
		t.Fatalf("redeem calls = %+v", redeem)
	}
	if me := h.api.find("GET", "/v1/me"); len(me) != 1 || me[0].Auth != "Bearer "+fakeUserToken {
		t.Fatalf("GET /v1/me calls = %+v", me)
	}
}

func TestLoginReadsInviteFromStdin(t *testing.T) {
	h := newHarness(t)
	h.api.handle("POST /v1/auth/redeem", reply(201, map[string]any{
		"token": fakeUserToken, "token_info": map[string]any{"id": "x", "kind": "user"},
		"user": map[string]any{"id": userID, "handle": "alice", "role": "member"},
	}))
	h.stdin = fakeInvite + "\n"
	if _, _, err := h.run("login", "--server", h.api.srv.URL, "--invite", "-"); err != nil {
		t.Fatal(err)
	}
	if c := h.api.find("POST", "/v1/auth/redeem"); len(c) != 1 || c[0].Body["code"] != fakeInvite {
		t.Fatalf("redeem calls = %+v", c)
	}
}

func TestLoginRefusesPlainHTTPToARemoteHost(t *testing.T) {
	h := newHarness(t)
	_, _, err := h.run("login", "--server", "http://zentri.example.com", "--invite", fakeInvite)
	if err == nil || !strings.Contains(err.Error(), "loopback") {
		t.Fatalf("err = %v, want a refusal that names loopback", err)
	}
	if _, err := os.Stat(h.env["ZENTRI_CONFIG"]); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("config exists after a refused login: %v", err)
	}
}

func TestRefusesAGroupReadableConfig(t *testing.T) {
	h := newHarness(t)
	h.login()
	if err := os.Chmod(h.env["ZENTRI_CONFIG"], 0o640); err != nil {
		t.Fatal(err)
	}
	_, _, err := h.run("ls")
	if err == nil || !strings.Contains(err.Error(), "chmod 600") {
		t.Fatalf("err = %v, want a refusal that says chmod 600", err)
	}
	if n := h.api.count(); n != 0 {
		t.Fatalf("zt made %d requests with an unsafe config", n)
	}
}

// serveNewTask answers every registration with new work.
func (h *harness) serveNewTask() {
	h.api.handle("POST /v1/projects/{id}/intents", reply(201, registeredActive("new", checkFix("new", []string{}, nil))))
}

func TestStartNewTaskLaunchesWithTokenOnlyInItsFile(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.serveNewTask()

	out, errOut, err := h.run("start", prompt)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(errOut, fakeWarning) {
		t.Fatalf("stderr lacks the launcher warning:\n%s", errOut)
	}
	if !strings.Contains(out, "zt attach 0000bb01") {
		t.Fatalf("stdout does not say how to attach:\n%s", out)
	}

	reg := h.api.find("POST", "/v1/projects/"+projectID+"/intents")
	if len(reg) != 1 || reg[0].Body["prompt"] != prompt || reg[0].Auth != "Bearer "+fakeUserToken {
		t.Fatalf("registrations = %+v", reg)
	}
	if len(h.launch.specs) != 1 {
		t.Fatalf("launched %d times, want 1", len(h.launch.specs))
	}
	spec := h.launch.specs[0]
	tokenFile := h.store().TokenPath(sessionID)
	if spec.Env["ZENTRI_SESSION_TOKEN_FILE"] != tokenFile {
		t.Fatalf("ZENTRI_SESSION_TOKEN_FILE = %q, want %q", spec.Env["ZENTRI_SESSION_TOKEN_FILE"], tokenFile)
	}
	if h.launch.tokenAtLaunch != fakeSessionToken || h.launch.modeAtLaunch != 0o600 {
		t.Fatalf("at launch the token file held %q with mode %04o", h.launch.tokenAtLaunch, h.launch.modeAtLaunch)
	}
	if m := mode(t, filepath.Dir(tokenFile)); m != 0o700 {
		t.Fatalf("state dir mode %04o, want 0700", m)
	}
	if st, err := local.ReadState(tokenFile, sessionID); err != nil || st.EditsFailOpen || mode(t, local.StatePath(tokenFile)) != 0o600 {
		t.Fatalf("session state = %+v, %v", st, err)
	}
	for k, v := range spec.Env {
		if leak.MatchString(v) {
			t.Fatalf("Env[%s] holds a token", k)
		}
	}
	for _, a := range slices.Concat(spec.AgentCommand, spec.Sidecar, []string{spec.Slug}) {
		if leak.MatchString(a) {
			t.Fatal("the spec's argv holds a token")
		}
	}
	want := map[string]string{
		"ZENTRI_SERVER": h.api.srv.URL, "ZENTRI_PROJECT_ID": projectID,
		"ZENTRI_SESSION_ID": sessionID, "ZENTRI_INTENT_ID": intentID,
	}
	for k, v := range want {
		if spec.Env[k] != v {
			t.Fatalf("Env[%s] = %q, want %q", k, spec.Env[k], v)
		}
	}
	if !slices.Equal(spec.Sidecar, []string{"/usr/local/bin/zt", "heartbeat", "--session", sessionID}) {
		t.Fatalf("Sidecar = %q", spec.Sidecar)
	}
	if !slices.Equal(spec.AgentCommand, []string{"claude"}) || spec.Prompt != prompt || spec.RepoDir != h.repo {
		t.Fatalf("AgentCommand = %q, Prompt = %q, RepoDir = %q", spec.AgentCommand, spec.Prompt, spec.RepoDir)
	}
	if spec.Prepare == nil {
		t.Fatal("the spec does not prepare the worktree")
	}

	st := h.api.find("POST", "/v1/sessions/"+sessionID+"/status")
	if len(st) != 1 || st[0].Body["status"] != "running" {
		t.Fatalf("status calls = %+v, want one running", st)
	}
	recs, err := h.store().List()
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 1 || recs[0].SessionID != sessionID || recs[0].IntentID != intentID ||
		recs[0].State != local.StateLive || recs[0].TokenFile != tokenFile || recs[0].Launcher.Branch == "" {
		t.Fatalf("local records = %+v", recs)
	}
	if b, _ := os.ReadFile(filepath.Join(filepath.Dir(tokenFile), sessionID+".json")); strings.Contains(string(b), fakeSessionToken) {
		t.Fatal("the session record holds the token")
	}
}

func TestStartJSONStripsTheToken(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.serveNewTask()
	out, _, err := h.run("start", "--json", prompt)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, out)
	}
	if got["registered"] != true || got["session"].(map[string]any)["status"] != "running" {
		t.Fatalf("JSON = %v", got)
	}
}

func TestStartOwnDuplicateWithoutTTYExitsTwo(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.api.handle("POST /v1/projects/{id}/intents", reply(409, ownDuplicate()))

	_, errOut, err := h.run("start", prompt)
	if ExitCode(err) != ExitDecision {
		t.Fatalf("exit code %d (err %v), want 2", ExitCode(err), err)
	}
	for _, c := range []string{"merge", "queue", "run_anyway", "fork"} {
		if !strings.Contains(errOut, c) || !strings.Contains(err.Error(), c) {
			t.Fatalf("choice %s missing from stderr or the error:\n%s\n%v", c, errOut, err)
		}
	}
	if !strings.Contains(err.Error(), "--resolution") {
		t.Fatalf("err %v does not point at --resolution", err)
	}
	if len(h.launch.specs) != 0 {
		t.Fatal("a duplicate launched an agent")
	}
}

func TestStartYesWithoutDefaultExitsTwo(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.api.handle("POST /v1/projects/{id}/intents", reply(409, ownDuplicate()))
	_, _, err := h.run("start", "--yes", prompt)
	if ExitCode(err) != ExitDecision || !strings.Contains(err.Error(), "no default") {
		t.Fatalf("err = %v (exit %d), want exit 2 saying there is no default", err, ExitCode(err))
	}
	if c := h.api.find("POST", "/v1/projects/"+projectID+"/intents"); c[0].Body["accept_default"] != true {
		t.Fatalf("--yes did not send accept_default: %+v", c[0].Body)
	}
}

func TestStartOwnDuplicateOnTTYAsksAndRepostsThePick(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.tty = true
	h.stdin = "2\n"
	var n atomic.Int32
	h.api.handle("POST /v1/projects/{id}/intents", func(w http.ResponseWriter, _ *http.Request) {
		if n.Add(1) == 1 {
			writeReply(w, 409, ownDuplicate())
			return
		}
		in := intentFix(intentID, "queued", "active_duplicate")
		in["resolution"], in["matched_intent_id"] = "queue", matchedID
		writeReply(w, 201, map[string]any{
			"registered": true, "check": ownDuplicate()["check"], "intent": in, "session": nil,
		})
	})

	out, errOut, err := h.run("start", prompt)
	if err != nil {
		t.Fatal(err)
	}
	for i, c := range []string{"merge", "queue", "run_anyway", "fork"} {
		if !strings.Contains(errOut, string(rune('1'+i))+") "+c) {
			t.Fatalf("prompt lacks choice %d) %s:\n%s", i+1, c, errOut)
		}
	}
	reg := h.api.find("POST", "/v1/projects/"+projectID+"/intents")
	if len(reg) != 2 || reg[1].Body["resolution"] != "queue" || reg[1].Body["prompt"] != prompt {
		t.Fatalf("registrations = %+v, want a second one with resolution queue", reg)
	}
	if !strings.Contains(out, "Queued") || len(h.launch.specs) != 0 {
		t.Fatalf("stdout %q, launches %d; want a queued task and no agent", out, len(h.launch.specs))
	}
}

func TestStartOtherUsersDuplicateWithYesWatches(t *testing.T) {
	h := newHarness(t)
	h.login()
	check := checkFix("active_duplicate", []string{"join_as_watcher", "escalate"}, "join_as_watcher", candFix(matchedID, "bob", false, otherSessionID))
	h.api.handle("POST /v1/projects/{id}/intents", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["accept_default"] != true {
			writeReply(w, 409, map[string]any{"registered": false, "reason": "resolution_required", "check": check, "intent": nil, "session": nil})
			return
		}
		in := intentFix(intentID, "watching", "active_duplicate")
		in["resolution"], in["matched_intent_id"] = "join_as_watcher", matchedID
		writeReply(w, 201, map[string]any{"registered": true, "check": check, "intent": in, "session": nil})
	})

	out, _, err := h.run("start", "--yes", prompt)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "@bob") || !strings.Contains(out, "notified") {
		t.Fatalf("stdout does not say whose work is watched:\n%s", out)
	}
	if len(h.launch.specs) != 0 {
		t.Fatal("watching launched an agent")
	}
}

func TestStartForkOfASessionSendsItsIntent(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.api.handle("GET /v1/sessions/"+otherSessionID, reply(200, sessionFix(otherSessionID, "running", matchedID)))
	h.api.handle("POST /v1/projects/{id}/intents", reply(201, registeredActive("new", checkFix("new", []string{}, nil))))

	if _, _, err := h.run("start", "--fork", otherSessionID, prompt); err != nil {
		t.Fatal(err)
	}
	if c := h.api.find("GET", "/v1/intents/"+otherSessionID); len(c) != 1 {
		t.Fatalf("zt did not try the ID as an intent first: %+v", c)
	}
	reg := h.api.find("POST", "/v1/projects/"+projectID+"/intents")
	if len(reg) != 1 || reg[0].Body["fork_of"] != matchedID {
		t.Fatalf("registrations = %+v, want fork_of %s", reg, matchedID)
	}
	if len(h.launch.specs) != 1 {
		t.Fatal("a fork did not launch an agent")
	}
}

func TestStartLaunchFailureMarksFailedAndRemovesToken(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.serveNewTask()
	h.launch.launchErr = errors.New("tmux is not installed")

	_, _, err := h.run("start", prompt)
	if err == nil || !strings.Contains(err.Error(), "tmux is not installed") {
		t.Fatalf("err = %v, want the launch failure", err)
	}
	if h.launch.tokenAtLaunch != fakeSessionToken {
		t.Fatal("the token file was not in place at launch")
	}
	st := h.api.find("POST", "/v1/sessions/"+sessionID+"/status")
	if len(st) != 1 || st[0].Body["status"] != "failed" {
		t.Fatalf("status calls = %+v, want one failed", st)
	}
	for _, p := range []string{h.store().TokenPath(sessionID), local.StatePath(h.store().TokenPath(sessionID))} {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s still exists: %v", p, err)
		}
	}
	if recs, _ := h.store().List(); len(recs) != 0 {
		t.Fatalf("a failed launch left records: %+v", recs)
	}
}

func TestHeartbeatBeatsRefreshesAndExitsOnConflict(t *testing.T) {
	h := newHarness(t)
	tokenFile, err := h.store().WriteToken(sessionID, fakeSessionToken)
	if err != nil {
		t.Fatal(err)
	}
	h.env["ZENTRI_SERVER"] = h.api.srv.URL
	h.env["ZENTRI_SESSION_TOKEN_FILE"] = tokenFile
	var beats atomic.Int32
	h.api.handle("POST /v1/sessions/{id}/heartbeat", func(w http.ResponseWriter, r *http.Request) {
		if beats.Add(1) == 3 {
			apiError(w, 409, "session_ended", "session has ended")
			return
		}
		writeReply(w, 200, map[string]any{"session": sessionFix(r.PathValue("id"), "running", intentID), "claims_extended": 0})
	})
	h.api.handle("POST /v1/session/refresh", reply(200, map[string]any{
		"id": "01900000-0000-7000-8000-0000000000d2", "kind": "session", "display_prefix": fakeSessionToken[:9],
		"session_id": sessionID, "expires_at": h.now.Add(8 * time.Hour).Format(time.RFC3339),
	}))

	if _, _, err := h.run("heartbeat", "--session", sessionID); err != nil {
		t.Fatal(err)
	}
	hb := h.api.find("POST", "/v1/sessions/"+sessionID+"/heartbeat")
	if len(hb) != 3 {
		t.Fatalf("%d heartbeats, want 3 (the third answered 409)", len(hb))
	}
	for _, c := range hb {
		if c.Auth != "Bearer "+fakeSessionToken {
			t.Fatal("a heartbeat did not use the session token")
		}
	}
	// One refresh buys 8 hours; the next two beats are far from expiry.
	if r := h.api.find("POST", "/v1/session/refresh"); len(r) != 1 || r[0].Auth != "Bearer "+fakeSessionToken {
		t.Fatalf("refresh calls = %+v, want one with the session token", r)
	}
}

func TestHeartbeatStopsWhenTheTokenFileIsGone(t *testing.T) {
	h := newHarness(t)
	h.env["ZENTRI_SERVER"] = h.api.srv.URL
	h.env["ZENTRI_SESSION_TOKEN_FILE"] = h.store().TokenPath(sessionID)
	if _, _, err := h.run("heartbeat", "--session", sessionID); err != nil {
		t.Fatal(err)
	}
	if n := h.api.count(); n != 0 {
		t.Fatalf("%d requests without a token file", n)
	}
}

func TestLsJSONAndTable(t *testing.T) {
	h := newHarness(t)
	h.login()
	a := intentFix(intentID, "active", "new")
	a["session_id"] = sessionID
	b := intentFix(matchedID, "queued", "active_duplicate")
	b["user_handle"], b["summary"] = "bob", nil
	h.api.handle("GET /v1/projects/{id}/intents", reply(200, map[string]any{"intents": []any{a, b}}))

	out, _, err := h.run("ls", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Intents []map[string]any `json:"intents"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, out)
	}
	if len(got.Intents) != 2 || got.Intents[0]["id"] != intentID {
		t.Fatalf("intents = %v", got.Intents)
	}
	if q := h.api.find("GET", "/v1/projects/"+projectID+"/intents")[0].Query; q != "status=active%2Cqueued%2Cwatching" {
		t.Fatalf("default query %q, want active, queued and watching", q)
	}

	out, _, err = h.run("ls", "--all", "--mine")
	if err != nil {
		t.Fatal(err)
	}
	if q := h.api.find("GET", "/v1/projects/"+projectID+"/intents")[1].Query; q != "mine=true" {
		t.Fatalf("--all --mine query %q, want only mine=true", q)
	}
	for _, s := range []string{"ID", "STATUS", "0000cc01", "0000cc02", "@bob", "add csv export to reports"} {
		if !strings.Contains(out, s) {
			t.Fatalf("table lacks %q:\n%s", s, out)
		}
	}
}

// zt status shows what the agent has not read yet, so the human can see a
// conflict without asking the agent. Reading does not ack the notices.
func TestStatusShowsTheSessionsUnreadNotices(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.serveNewTask()
	if _, _, err := h.run("start", prompt); err != nil {
		t.Fatal(err)
	}
	h.api.sessionNotices = []map[string]any{{
		"id": "01900000-0000-7000-8000-0000000000b1", "session_id": sessionID, "kind": "claim_released",
		"text": "@bob's session released reports.py\x1b[2J, which you were refused.", "count": 2,
		"created_at": "2026-11-24T10:05:00Z", "payload": map[string]any{},
	}}

	out, _, err := h.run("status")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "    ! @bob's session released reports.py") || !strings.Contains(out, "you were refused. (x2)") {
		t.Fatalf("status output lacks the session notice:\n%s", out)
	}
	if strings.Contains(out, "\x1b") {
		t.Fatalf("status printed a control sequence:\n%q", out)
	}
	if q := h.api.find("GET", "/v1/sessions/"+sessionID+"/notices"); len(q) != 1 || q[0].Query != "unacked=true" {
		t.Fatalf("session notices calls = %+v", q)
	}
	if acks := h.api.find("POST", "/v1/sessions/"+sessionID+"/notices/ack"); len(acks) != 0 {
		t.Fatalf("status acked notices: %+v", acks)
	}
	if !strings.Contains(out, "    context: 0 of 65536 bytes used, 0 items") {
		t.Fatalf("status output lacks the context usage:\n%s", out)
	}

	out, _, err = h.run("status", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Sessions []struct {
			Notices []map[string]any `json:"notices"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil || len(got.Sessions) != 1 || len(got.Sessions[0].Notices) != 1 {
		t.Fatalf("status JSON = %s (%v)", out, err)
	}
}

func TestStatusShowsWhatWentIntoTheSession(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.serveNewTask()
	if _, _, err := h.run("start", prompt); err != nil {
		t.Fatal(err)
	}
	items := []any{}
	for i := range 7 {
		items = append(items, map[string]any{
			"kind": "document", "id": fmt.Sprintf("01900000-0000-7000-8000-0000000001%02d", i),
			"title": fmt.Sprintf("Runbook %d\x1b[2J %s", i, strings.Repeat("x", 100)), "bytes": 900, "times": 1,
			"first_served_at": "2026-11-24T10:00:00Z", "last_served_at": "2026-11-24T10:00:00Z",
		})
	}
	h.api.contextUsage = map[string]any{
		"session_id": sessionID, "limit_bytes": 4096, "used_bytes": 6300, "items": items, "unlisted_serves": 3,
	}

	out, _, err := h.run("status")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"context: 6300 of 4096 bytes used, 7 items and 3 more serves not listed",
		"context budget spent; a lead raises it with zt context budget set",
		"document 00000100     900 B  Runbook 0",
		"and 2 more; zt status SESSION lists them all",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("status lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "\x1b") || strings.Contains(out, strings.Repeat("x", 61)) || strings.Contains(out, "Runbook 5") {
		t.Fatalf("status printed a control sequence, a long title, or more than 5 items:\n%q", out)
	}

	out, _, err = h.run("status", sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Runbook 6") || strings.Contains(out, "and 2 more") {
		t.Fatalf("status SESSION did not list every item:\n%s", out)
	}

	out, _, err = h.run("status", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Sessions []struct {
			Context client.ContextUsage `json:"context"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil || len(got.Sessions) != 1 || len(got.Sessions[0].Context.Items) != 7 || got.Sessions[0].Context.UsedBytes != 6300 {
		t.Fatalf("status JSON = %s (%v)", out, err)
	}
}

func TestStatusJSONIsOneObject(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.serveNewTask()
	if _, _, err := h.run("start", prompt); err != nil {
		t.Fatal(err)
	}
	h.api.notices = []map[string]any{{
		"id": "01900000-0000-7000-8000-0000000000a9", "kind": "intent_watcher", "created_at": "2026-11-24T10:05:00Z",
		"payload": map[string]any{"intent_id": "01900000-0000-7000-8000-00000000cc09", "matched_intent_id": intentID, "project_id": projectID, "by": "bob", "class": "active_duplicate"},
	}}

	out, _, err := h.run("status", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Server   string           `json:"server"`
		Me       map[string]any   `json:"me"`
		Sessions []map[string]any `json:"sessions"`
		Notices  []map[string]any `json:"notices"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("stdout is not one JSON object: %v\n%s", err, out)
	}
	if got.Server != h.api.srv.URL || got.Me["handle"] != "alice" || len(got.Sessions) != 1 || got.Sessions[0]["alive"] != true || len(got.Notices) != 1 {
		t.Fatalf("status JSON = %s", out)
	}
	if q := h.api.find("GET", "/v1/me/notices")[0].Query; q != "unacked=true" {
		t.Fatalf("notices query %q", q)
	}

	out, _, err = h.run("status")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "@bob is now watching your intent 0000cc01") || !strings.Contains(out, "agent running") {
		t.Fatalf("status output:\n%s", out)
	}
}

func TestDoneStopsKeepsBranchAndRemovesToken(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.serveNewTask()
	if _, _, err := h.run("start", prompt); err != nil {
		t.Fatal(err)
	}

	out, _, err := h.run("done")
	if err != nil {
		t.Fatal(err)
	}
	st := h.api.find("POST", "/v1/sessions/"+sessionID+"/status")
	if len(st) != 2 || st[1].Body["status"] != "done" || st[1].Auth != "Bearer "+fakeUserToken {
		t.Fatalf("status calls = %+v, want running then done", st)
	}
	if len(h.launch.stopped) != 1 || h.launch.stopped[0].Name != "zentri-0000bb01" {
		t.Fatalf("stopped = %+v", h.launch.stopped)
	}
	for _, p := range []string{h.store().TokenPath(sessionID), local.StatePath(h.store().TokenPath(sessionID))} {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s still exists: %v", p, err)
		}
	}
	wantOut := "Session 0000bb01 is done and its agent is stopped.\n" +
		"zt kept the branch and the worktree:\n" +
		"  branch    zentri/task-0000bb01\n" +
		"  worktree  /work/trees/repo/task-0000bb01\n" +
		"zt pushed nothing. zt done --push 0000bb01 pushes the branch to origin, and --pr also opens a pull request.\n"
	if out != wantOut {
		t.Fatalf("done output =\n%s\nwant\n%s", out, wantOut)
	}
	recs, _ := h.store().List()
	if len(recs) != 1 || recs[0].State != local.StateDone {
		t.Fatalf("records = %+v", recs)
	}
	if _, _, err := h.run("done"); err == nil {
		t.Fatal("a second zt done found a live session")
	}
}

func TestAttachPicksTheOnlyLiveSession(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.serveNewTask()
	if _, _, err := h.run("start", prompt); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.run("attach"); err != nil {
		t.Fatal(err)
	}
	if len(h.launch.attached) != 1 || h.launch.attached[0].Name != "zentri-0000bb01" {
		t.Fatalf("attached = %+v", h.launch.attached)
	}
}

func TestSplitWords(t *testing.T) {
	cases := map[string][]string{
		"claude":                          {"claude"},
		`claude --model "opus 5"`:         {"claude", "--model", "opus 5"},
		`aider --msg 'a "b"' c\ d`:        {"aider", "--msg", `a "b"`, "c d"},
		"  codex   exec  ":                {"codex", "exec"},
		`run "" x`:                        {"run", "", "x"},
		`say "quote \" inside" and\\more`: {"say", `quote " inside`, `and\more`},
	}
	for in, want := range cases {
		got, err := splitWords(in)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("splitWords(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "   ", `claude "open`, `x\`} {
		if _, err := splitWords(bad); err == nil {
			t.Errorf("splitWords(%q) did not fail", bad)
		}
	}
}

// /dev/null is a character device, so a mode-bit check would take it for a
// terminal and prompt where no one can answer.
func TestSystemDepsDoesNotTakeDevNullForATerminal(t *testing.T) {
	devnull, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer devnull.Close()
	saved := os.Stdin
	os.Stdin = devnull
	defer func() { os.Stdin = saved }()
	if SystemDeps().IsTTY() {
		t.Fatal("IsTTY is true for stdin from /dev/null")
	}
}

// Another user's summary, handle and ticket reach this terminal. An escape
// sequence in them must not.
func TestMatchTextFromTheServerCannotDriveTheTerminal(t *testing.T) {
	h := newHarness(t)
	h.login()
	cand := candFix(matchedID, "bob\x1b[2J", false, otherSessionID)
	cand["summary"] = "export\x1b]0;owned\x07 the reports\r\n"
	cand["ticket_ref"] = "ENG-12\x1b[31m"
	cand["reasons"] = []string{"touches reports.py\x1b[2J (area overlap 1.00)"}
	check := checkFix("active_duplicate", []string{"join_as_watcher", "escalate"}, "join_as_watcher", cand)
	h.api.handle("POST /v1/projects/{id}/intents", reply(409, map[string]any{
		"registered": false, "reason": "resolution_required", "check": check, "intent": nil, "session": nil,
	}))

	out, errOut, err := h.run("start", prompt)
	if ExitCode(err) != ExitDecision {
		t.Fatalf("exit %d (err %v), want 2", ExitCode(err), err)
	}
	if !strings.Contains(errOut, "export ]0;owned the reports") {
		t.Fatalf("the summary is not shown, cleaned:\n%q", errOut)
	}
	// The score alone can be file overlap; the reason says so.
	if !strings.Contains(errOut, "- touches reports.py") || !strings.Contains(errOut, "(area overlap 1.00)") {
		t.Fatalf("the match reason is not shown:\n%q", errOut)
	}
	if strings.ContainsAny(out+errOut+err.Error(), "\x1b\x07\r") {
		t.Fatalf("a control character reached the terminal:\n%q\n%q", errOut, err)
	}
}
