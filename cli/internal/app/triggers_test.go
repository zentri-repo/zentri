// SPDX-License-Identifier: Apache-2.0

package app

import (
	"net/http"
	"reflect"
	"strings"
	"testing"
)

const triggerID = "01900000-0000-7000-8000-0000000000c1"

// triggerFix is a Trigger answer; extra fields are merged in.
func triggerFix(extra map[string]any) map[string]any {
	t := map[string]any{
		"id": triggerID, "project_id": projectID, "kind": "schedule", "name": "nightly",
		"prompt": "Sweep flaky tests", "owner_id": userID, "owner_handle": "alice",
		"enabled": true, "max_per_hour": 6, "schedule": "0 3 * * *", "next_run_at": "2026-11-25T03:00:00Z",
		"events": []string{}, "labels": []string{},
		"created_at": "2026-11-24T10:00:00Z", "updated_at": "2026-11-24T10:00:00Z",
	}
	for k, v := range extra {
		if v == nil {
			delete(t, k)
		} else {
			t[k] = v
		}
	}
	return t
}

func (h *harness) serveTriggerList() {
	h.api.handle("GET /v1/projects/{id}/triggers", reply(200, map[string]any{"triggers": []any{triggerFix(nil)}}))
}

func TestTriggerCreateSendsOneKind(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want map[string]any
	}{
		{"schedule", []string{"--schedule", "0 3 * * *"},
			map[string]any{"kind": "schedule", "schedule": "0 3 * * *"}},
		{"webhook", []string{"--webhook", "--event", "issues.labeled", "--label", "zentri", "--max-per-hour", "2"},
			map[string]any{"kind": "webhook", "events": []any{"issues.labeled"}, "labels": []any{"zentri"}, "max_per_hour": float64(2)}},
		{"slack", []string{"--slack-channel", "C0123", "--disabled"},
			map[string]any{"kind": "slack", "slack_channel": "C0123", "enabled": false}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.login()
			h.api.handle("POST /v1/projects/{id}/triggers", reply(201, triggerFix(nil)))
			args := append([]string{"trigger", "create", "nightly", "--prompt", "Sweep flaky tests"}, tc.args...)
			if _, _, err := h.run(args...); err != nil {
				t.Fatal(err)
			}
			posts := h.api.find("POST", "/v1/projects/"+projectID+"/triggers")
			if len(posts) != 1 {
				t.Fatalf("posts = %+v", posts)
			}
			want := map[string]any{"name": "nightly", "prompt": "Sweep flaky tests"}
			for k, v := range tc.want {
				want[k] = v
			}
			if !reflect.DeepEqual(posts[0].Body, want) {
				t.Fatalf("body = %v, want %v", posts[0].Body, want)
			}
		})
	}
}

func TestTriggerCreateRefusesBadFlags(t *testing.T) {
	for name, args := range map[string][]string{
		"no kind":        {},
		"two kinds":      {"--webhook", "--schedule", "* * * * *"},
		"filter on cron": {"--schedule", "* * * * *", "--event", "issues"},
	} {
		h := newHarness(t)
		h.login()
		_, _, err := h.run(append([]string{"trigger", "create", "x", "--prompt", "p"}, args...)...)
		if err == nil || h.api.count() != 0 {
			t.Errorf("%s: err %v, %d calls; want a refusal before any call", name, err, h.api.count())
		}
	}
}

// The signing key is printed once, with the full webhook URL.
func TestTriggerCreateWebhookPrintsKeyOnce(t *testing.T) {
	h := newHarness(t)
	h.login()
	key := strings.Repeat("ab", 32)
	h.api.handle("POST /v1/projects/{id}/triggers", reply(201, triggerFix(map[string]any{
		"kind": "webhook", "schedule": nil, "next_run_at": nil,
		"webhook_path": "/v1/hooks/" + triggerID, "signing_key": key})))
	out, _, err := h.run("trigger", "create", "nightly", "--prompt", "p", "--webhook")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"  url       " + h.api.srv.URL + "/v1/hooks/" + triggerID + "\n",
		"  signing key  " + key + "\n",
		"it is not shown again",
		"every webhook delivery",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestTriggerLsAndShow(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.serveTriggerList()
	h.api.handle("GET /v1/triggers/{id}", reply(200, triggerFix(map[string]any{"recent_events": []any{
		map[string]any{"id": "e1", "delivery_id": "schedule:x", "outcome": "skipped", "reason": "rate_limited", "created_at": "2026-11-24T03:00:00Z"},
		map[string]any{"id": "e2", "delivery_id": "schedule:y", "outcome": "registered", "intent_id": intentID, "created_at": "2026-11-23T03:00:00Z"},
	}})))
	out, _, err := h.run("trigger", "ls")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "nightly") || !strings.Contains(out, "cron 0 3 * * * UTC") {
		t.Fatalf("ls:\n%s", out)
	}
	out, _, err = h.run("trigger", "show", "nightly")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"next run  2026-11-25 03:00:00 UTC", "skipped (rate_limited)", "registered intent " + short(intentID)} {
		if !strings.Contains(out, want) {
			t.Fatalf("show lacks %q:\n%s", want, out)
		}
	}
	if len(h.api.find("GET", "/v1/triggers/"+triggerID)) != 1 {
		t.Fatal("show did not read the trigger by the ID its name resolved to")
	}
	if _, _, err := h.run("trigger", "show", "nope"); err == nil || !strings.Contains(err.Error(), `no trigger "nope"`) {
		t.Fatalf("unknown name: %v", err)
	}
}

func TestTriggerSetSendsOnlyWhatChanged(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.serveTriggerList()
	h.api.handle("PATCH /v1/triggers/{id}", reply(200, triggerFix(nil)))
	for _, tc := range []struct {
		args []string
		want map[string]any
	}{
		{[]string{"set", "nightly", "--schedule", "0 4 * * *"}, map[string]any{"schedule": "0 4 * * *"}},
		{[]string{"set", "nightly", "--label="}, map[string]any{"labels": []any{}}},
		{[]string{"disable", triggerID}, map[string]any{"enabled": false}},
		{[]string{"enable", "nightly"}, map[string]any{"enabled": true}},
		{[]string{"rotate-key", "nightly"}, map[string]any{"rotate_signing_key": true}},
	} {
		before := len(h.api.find("PATCH", "/v1/triggers/"+triggerID))
		if _, _, err := h.run(append([]string{"trigger"}, tc.args...)...); err != nil {
			t.Fatalf("%v: %v", tc.args, err)
		}
		patches := h.api.find("PATCH", "/v1/triggers/"+triggerID)
		if len(patches) != before+1 || !reflect.DeepEqual(patches[before].Body, tc.want) {
			t.Fatalf("%v: body %v, want %v", tc.args, patches[len(patches)-1].Body, tc.want)
		}
	}
	if _, _, err := h.run("trigger", "set", "nightly"); err == nil {
		t.Fatal("set with no change was sent")
	}
}

func TestTriggerForbiddenSaysLeadsOnly(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.serveTriggerList()
	forbid := func(w http.ResponseWriter, _ *http.Request) { apiError(w, 403, "forbidden", "forbidden") }
	h.api.handle("POST /v1/projects/{id}/triggers", forbid)
	h.api.handle("DELETE /v1/triggers/{id}", forbid)
	if _, _, err := h.run("trigger", "create", "x", "--prompt", "p", "--schedule", "* * * * *"); err == nil || !strings.Contains(err.Error(), "only a lead") {
		t.Fatalf("create: %v", err)
	}
	if _, _, err := h.run("trigger", "rm", "nightly"); err == nil || !strings.Contains(err.Error(), "only a lead") {
		t.Fatalf("rm: %v", err)
	}
}

func TestTriggerRm(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.serveTriggerList()
	h.api.handle("DELETE /v1/triggers/{id}", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
	out, _, err := h.run("trigger", "rm", "nightly")
	if err != nil || !strings.Contains(out, "Deleted trigger nightly.") {
		t.Fatalf("%q %v", out, err)
	}
}
