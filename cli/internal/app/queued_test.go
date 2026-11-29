// SPDX-License-Identifier: Apache-2.0

package app

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"zentri.dev/zentri/cli/internal/local"
)

const queuedSummary = "Add CSV export to the reports page"

// serveQueued makes intentID a queued intent of alice's that waited on
// matchedID, and answers its start with a session and a token. waited is
// the status the start reports for matchedID.
func (h *harness) serveQueued(waited string) {
	q := intentFix(intentID, "queued", "active_duplicate")
	q["matched_intent_id"] = matchedID
	h.api.handle("GET /v1/intents/"+intentID, reply(200, q))
	started := registeredActive("active_duplicate", nil)
	delete(started, "check")
	started["waited_on"] = map[string]any{"intent_id": matchedID, "status": waited}
	h.api.handle("POST /v1/intents/{id}/start", reply(201, started))
}

func TestStartQueuedLaunchesTheIntentLikeANewTask(t *testing.T) {
	for _, tc := range []struct {
		name       string
		args       []string
		wantPrompt string
		wantAgent  []string
	}{
		{"with the intent's summary", nil, queuedSummary, []string{"claude"}},
		{"with the prompt given", []string{"export", "the", "CSV"}, "export the CSV", []string{"claude"}},
		{"with another agent", []string{"--agent", "aider --yes"}, queuedSummary, []string{"aider", "--yes"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.login()
			h.serveQueued("done")

			out, errOut, err := h.run(append([]string{"start", "--queued", intentID}, tc.args...)...)
			if err != nil {
				t.Fatalf("%v\n%s", err, errOut)
			}
			starts := h.api.find("POST", "/v1/intents/"+intentID+"/start")
			if len(starts) != 1 || starts[0].Auth != "Bearer "+fakeUserToken {
				t.Fatalf("starts = %+v", starts)
			}
			if reg := h.api.find("POST", "/v1/projects/"+projectID+"/intents"); len(reg) != 0 {
				t.Fatalf("registered a new task: %+v", reg)
			}
			if len(h.launch.specs) != 1 {
				t.Fatalf("launched %d times, want 1", len(h.launch.specs))
			}
			spec := h.launch.specs[0]
			if spec.Prompt != tc.wantPrompt || !slices.Equal(spec.AgentCommand, tc.wantAgent) ||
				spec.Env["ZENTRI_INTENT_ID"] != intentID || spec.Env["ZENTRI_SESSION_ID"] != sessionID || spec.Env["ZENTRI_PROJECT_ID"] != projectID {
				t.Fatalf("spec prompt %q, agent %q, env %v", spec.Prompt, spec.AgentCommand, spec.Env)
			}
			tokenFile := h.store().TokenPath(sessionID)
			if h.launch.tokenAtLaunch != fakeSessionToken || h.launch.modeAtLaunch != 0o600 {
				t.Fatalf("at launch the token file held %q with mode %04o", h.launch.tokenAtLaunch, h.launch.modeAtLaunch)
			}
			if st, err := local.ReadState(tokenFile, sessionID); err != nil || st.EditsFailOpen {
				t.Fatalf("session state = %+v, %v", st, err)
			}
			if st := h.api.find("POST", "/v1/sessions/"+sessionID+"/status"); len(st) != 1 || st[0].Body["status"] != "running" {
				t.Fatalf("status calls = %+v", st)
			}
			if !strings.Contains(out, "zt attach 0000bb01") || strings.Contains(errOut, "waited on") {
				t.Fatalf("stdout:\n%s\nstderr:\n%s", out, errOut)
			}
		})
	}
}

func TestStartQueuedWarnsWhenTheAwaitedWorkHasNotEnded(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.serveQueued("active")
	_, errOut, err := h.run("start", "--queued", intentID)
	if err != nil {
		t.Fatal(err)
	}
	want := "zentri: intent 0000cc01 waited on intent 0000cc02, which is still active; starting it anyway.\n"
	if !strings.Contains(errOut, want) || len(h.launch.specs) != 1 {
		t.Fatalf("stderr = %q, launches = %d", errOut, len(h.launch.specs))
	}
}

func TestStartQueuedJSONNamesTheAwaitedWorkAndNoToken(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.serveQueued("merged")
	out, _, err := h.run("start", "--queued", intentID, "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, out)
	}
	w, _ := got["waited_on"].(map[string]any)
	if w["intent_id"] != matchedID || w["status"] != "merged" || got["token"] != nil || got["token_info"] != nil {
		t.Fatalf("JSON = %v", got)
	}
	if s, _ := got["session"].(map[string]any); s["status"] != "running" {
		t.Fatalf("session = %v", got["session"])
	}
}

func TestStartQueuedRefusesBeforeAnySessionExists(t *testing.T) {
	for _, tc := range []struct {
		name   string
		args   []string
		serve  func(h *harness)
		want   string
		starts int
	}{
		{name: "a short ID", args: []string{"--queued", "0000cc01"}, want: "is not a full intent ID"},
		{name: "with --fork", args: []string{"--queued", intentID, "--fork", matchedID}, want: "do not apply"},
		{name: "with --resolution", args: []string{"--queued", intentID, "--resolution", "queue"}, want: "do not apply"},
		{name: "with --project", args: []string{"--queued", intentID, "--project", "web"}, want: "do not apply"},
		{name: "an unknown intent", args: []string{"--queued", otherSessionID}, want: "names no intent"},
		{
			name: "an intent that is not queued", args: []string{"--queued", intentID}, want: "intent 0000cc01 is active, not queued",
			serve: func(h *harness) {
				h.api.handle("GET /v1/intents/"+intentID, reply(200, intentFix(intentID, "active", "new")))
			},
		},
		{
			name: "an intent started meanwhile", args: []string{"--queued", intentID}, want: "intent 0000cc01 is no longer queued", starts: 1,
			serve: func(h *harness) {
				h.api.handle("GET /v1/intents/"+intentID, reply(200, intentFix(intentID, "queued", "active_duplicate")))
				h.api.handle("POST /v1/intents/{id}/start", func(w http.ResponseWriter, _ *http.Request) {
					apiError(w, 409, "intent_not_queued", "intent is not queued")
				})
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.login()
			if tc.serve != nil {
				tc.serve(h)
			}
			_, _, err := h.run(append([]string{"start"}, tc.args...)...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			if n := len(h.api.find("POST", "/v1/intents/"+intentID+"/start")); n != tc.starts {
				t.Fatalf("%d starts, want %d", n, tc.starts)
			}
			if len(h.launch.specs) != 0 {
				t.Fatal("launched an agent")
			}
			if recs, err := h.store().List(); err != nil || len(recs) != 0 {
				t.Fatalf("local records = %+v, %v", recs, err)
			}
		})
	}
}

func unblockedNotice(id, intent, summary string) map[string]any {
	return map[string]any{
		"id": id, "kind": "intent_unblocked", "created_at": "2026-11-24T10:05:00Z",
		"payload": map[string]any{"intent_id": intent, "summary": summary, "waited_on": matchedID, "waited_on_status": "done"},
	}
}

func TestLsNamesQueuedWorkThatCanStartWithItsCommand(t *testing.T) {
	const startedID = "01900000-0000-7000-8000-00000000cc03"
	for _, tc := range []struct {
		name    string
		intents []any
	}{
		{"under the list", []any{intentFix(intentID, "queued", "active_duplicate"), intentFix(startedID, "active", "new")}},
		{"with no intents listed", []any{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.login()
			h.api.handle("GET /v1/projects/{id}/intents", reply(200, map[string]any{"intents": tc.intents}))
			h.api.notices = []map[string]any{
				unblockedNotice("01900000-0000-7000-8000-0000000000a1", intentID, queuedSummary),
				unblockedNotice("01900000-0000-7000-8000-0000000000a2", intentID, queuedSummary),
				unblockedNotice("01900000-0000-7000-8000-0000000000a3", "not-an-id; rm -rf ~", "spoofed"),
				{"id": "01900000-0000-7000-8000-0000000000a4", "kind": "intent_watcher", "created_at": "2026-11-24T10:05:00Z", "payload": map[string]any{}},
			}
			if len(tc.intents) > 0 {
				h.api.notices = append(h.api.notices, unblockedNotice("01900000-0000-7000-8000-0000000000a5", startedID, "already started"))
			}

			out, _, err := h.run("ls")
			if err != nil {
				t.Fatal(err)
			}
			want := "Queued work you can start now:\n" +
				"  intent 0000cc01  " + queuedSummary + "  (waited on 0000cc02, now done)\n" +
				"    zt start --queued " + intentID + "\n"
			if !strings.HasSuffix(out, want) || strings.Count(out, "zt start --queued") != 1 {
				t.Fatalf("stdout:\n%s\nwant it to end with:\n%s", out, want)
			}
			if q := h.api.find("GET", "/v1/me/notices"); len(q) != 1 || q[0].Query != "unacked=true" {
				t.Fatalf("notice reads = %+v", q)
			}
		})
	}
}

func TestLsListsIntentsWhenTheNoticesCannotBeRead(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.api.handle("GET /v1/projects/{id}/intents", reply(200, map[string]any{"intents": []any{intentFix(intentID, "queued", "new")}}))
	// A notice the client cannot decode makes the read fail.
	h.api.notices = []map[string]any{{"id": "01900000-0000-7000-8000-0000000000a1", "kind": "intent_unblocked", "created_at": "yesterday"}}
	out, errOut, err := h.run("ls")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "0000cc01") || !strings.Contains(errOut, "zentri: could not read your notices") {
		t.Fatalf("stdout:\n%s\nstderr:\n%s", out, errOut)
	}
}

func TestStatusSaysHowToStartUnblockedWork(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.api.notices = []map[string]any{unblockedNotice("01900000-0000-7000-8000-0000000000a1", intentID, queuedSummary)}
	out, _, err := h.run("status")
	if err != nil {
		t.Fatal(err)
	}
	want := "Your queued intent 0000cc01 can start: intent 0000cc02 is done. Run: zt start --queued " + intentID
	if !strings.Contains(out, want) {
		t.Fatalf("stdout:\n%s\nwant %q", out, want)
	}
}
