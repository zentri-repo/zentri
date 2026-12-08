// SPDX-License-Identifier: Apache-2.0

package app_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"zentri.dev/zentri/integrations/github-check/app"
)

const (
	created = "2026-11-20T10:00:00Z"
	updated = "2026-11-20T11:00:00Z"
	merged  = "2026-11-20T11:00:00Z"
)

func at(s string) *time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return &t
}

func eventsFixture(t *testing.T) (*fixture, *app.MockEvents) {
	t.Helper()
	f := newFixture(t)
	ev := &app.MockEvents{}
	f.h = app.NewHandler(app.HandlerConfig{
		WebhookSecret: app.NewSecret(testSecret),
		Repos:         testRepos(t),
		GitHub:        f.gh,
		Coordinator:   f.co,
		Logger:        newLogger(f.logs),
		Events:        ev,
	})
	return f, ev
}

// prState adds the times and merge fields a pull_request payload carries,
// plus text the App must drop.
func prState(edits map[string]any) func(map[string]any) {
	return func(m map[string]any) {
		pr := m["pull_request"].(map[string]any)
		pr["number"] = 7
		pr["created_at"] = created
		pr["updated_at"] = updated
		pr["title"] = "Secret plans"
		pr["body"] = "Do not store me"
		pr["user"] = map[string]any{"login": "ana", "type": "User"}
		for k, v := range edits {
			pr[k] = v
		}
	}
}

func reviewEvent(t *testing.T, action string, review map[string]any, edits ...func(map[string]any)) []byte {
	t.Helper()
	rv := map[string]any{"id": 501, "state": "approved", "submitted_at": updated,
		"body": "LGTM, secret", "user": map[string]any{"login": "ben", "type": "User"}}
	for k, v := range review {
		rv[k] = v
	}
	return prEvent(t, action, append([]func(map[string]any){prState(nil), func(m map[string]any) {
		m["review"] = rv
		delete(m, "number")
	}}, edits...)...)
}

// The App reports the state of a run pull request after every
// pull_request action, and the reviews people submit or dismiss. It sends
// numbers, times and kinds only (ADR-0025, T104).
func TestRunPullRequestEventsAreReported(t *testing.T) {
	for _, tc := range []struct {
		name   string
		event  string
		body   func(t *testing.T) []byte
		want   app.RunPREvent
		checks int
	}{
		{"opened ready", "pull_request", func(t *testing.T) []byte {
			return prEvent(t, "opened", prState(map[string]any{"draft": false}))
		}, app.RunPREvent{State: &app.RunPRState{At: *at(updated), ReadyAt: at(created)}}, 1},
		{"opened draft", "pull_request", func(t *testing.T) []byte {
			return prEvent(t, "opened", prState(map[string]any{"draft": true}))
		}, app.RunPREvent{State: &app.RunPRState{At: *at(updated)}}, 1},
		{"ready for review", "pull_request", func(t *testing.T) []byte {
			return prEvent(t, "ready_for_review", prState(nil))
		}, app.RunPREvent{State: &app.RunPRState{At: *at(updated), ReadyAt: at(updated)}}, 1},
		{"auto-merge enabled", "pull_request", func(t *testing.T) []byte {
			return prEvent(t, "auto_merge_enabled", prState(map[string]any{"auto_merge": map[string]any{"merge_method": "squash", "commit_title": "text"}}))
		}, app.RunPREvent{State: &app.RunPRState{At: *at(updated), AutoMerge: true}}, 0},
		{"merged by a person", "pull_request", func(t *testing.T) []byte {
			return prEvent(t, "closed", prState(map[string]any{"merged": true, "closed_at": merged, "merged_at": merged,
				"merged_by": map[string]any{"login": "ana", "type": "User"}, "auto_merge": nil}))
		}, app.RunPREvent{State: &app.RunPRState{At: *at(updated), ClosedAt: at(merged), MergedAt: at(merged), MergedBy: "user"}}, 0},
		{"auto-merged", "pull_request", func(t *testing.T) []byte {
			return prEvent(t, "closed", prState(map[string]any{"merged": true, "closed_at": merged, "merged_at": merged,
				"merged_by": map[string]any{"login": "ana", "type": "User"}, "auto_merge": map[string]any{"merge_method": "merge"}}))
		}, app.RunPREvent{State: &app.RunPRState{At: *at(updated), ClosedAt: at(merged), MergedAt: at(merged), MergedBy: "user", AutoMerge: true}}, 0},
		{"merged by a bot", "pull_request", func(t *testing.T) []byte {
			return prEvent(t, "closed", prState(map[string]any{"closed_at": merged, "merged_at": merged,
				"merged_by": map[string]any{"login": "merge-queue[bot]", "type": "Bot"}}))
		}, app.RunPREvent{State: &app.RunPRState{At: *at(updated), ClosedAt: at(merged), MergedAt: at(merged), MergedBy: "bot"}}, 0},
		{"closed unmerged", "pull_request", func(t *testing.T) []byte {
			return prEvent(t, "closed", prState(map[string]any{"closed_at": merged, "merged_at": nil}))
		}, app.RunPREvent{State: &app.RunPRState{At: *at(updated), ClosedAt: at(merged)}}, 0},
		{"approved", "pull_request_review", func(t *testing.T) []byte {
			return reviewEvent(t, "submitted", nil)
		}, app.RunPREvent{Review: &app.RunPRReview{ID: 501, State: "approved", SubmittedAt: *at(updated)}}, 0},
		{"dismissed", "pull_request_review", func(t *testing.T) []byte {
			return reviewEvent(t, "dismissed", map[string]any{"state": "dismissed"})
		}, app.RunPREvent{Review: &app.RunPRReview{ID: 501, State: "dismissed", SubmittedAt: *at(updated)}}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, ev := eventsFixture(t)
			rec := f.send(tc.event, tc.body(t))
			if rec.Code != http.StatusAccepted {
				t.Fatalf("status = %d, want 202: %s", rec.Code, rec.Body)
			}
			got := ev.Events()
			tc.want.ProjectID, tc.want.Branch, tc.want.Number = testProject, testHeadRef, 7
			if len(got) != 1 || !reflect.DeepEqual(got[0], tc.want) {
				t.Fatalf("events = %+v, want %+v", got, tc.want)
			}
			if n := len(f.gh.CheckRuns()); n != tc.checks {
				t.Fatalf("check runs = %d, want %d", n, tc.checks)
			}
			b, err := json.Marshal(got[0])
			if err != nil {
				t.Fatal(err)
			}
			for _, text := range []string{"ana", "ben", "Secret", "secret", "store me", "squash", "text"} {
				if strings.Contains(string(b), text) {
					t.Fatalf("event %s carries GitHub text %q", b, text)
				}
			}
		})
	}
}

// Only a run pull request of a mapped repository, from this repository and
// with a person as reviewer, is reported. Nothing is reported when the App
// has no runs:pr token.
func TestRunPullRequestEventsAreNarrow(t *testing.T) {
	closed := func(edits ...func(map[string]any)) func(*testing.T) []byte {
		return func(t *testing.T) []byte {
			return prEvent(t, "closed", append([]func(map[string]any){prState(map[string]any{"closed_at": merged})}, edits...)...)
		}
	}
	for _, tc := range []struct {
		name  string
		event string
		body  func(*testing.T) []byte
	}{
		{"not a run branch", "pull_request", closed(func(m map[string]any) { head(m)["ref"] = "feature/login" })},
		{"session branch of a person", "pull_request", closed(func(m map[string]any) { head(m)["ref"] = "zentri/Login-abcdef12" })},
		{"from a fork", "pull_request", closed(func(m map[string]any) { head(m)["repo"] = map[string]any{"id": 7} })},
		{"deleted fork", "pull_request", closed(func(m map[string]any) { head(m)["repo"] = nil })},
		{"unmapped repository", "pull_request", closed(func(m map[string]any) {
			m["repository"] = map[string]any{"id": testRepoID, "full_name": "acme/other"}
		})},
		{"review by a bot", "pull_request_review", func(t *testing.T) []byte {
			return reviewEvent(t, "submitted", map[string]any{"user": map[string]any{"login": "x[bot]", "type": "Bot"}})
		}},
		{"pending review", "pull_request_review", func(t *testing.T) []byte {
			return reviewEvent(t, "submitted", map[string]any{"state": "pending"})
		}},
		{"edited review", "pull_request_review", func(t *testing.T) []byte { return reviewEvent(t, "edited", nil) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, ev := eventsFixture(t)
			if rec := f.send(tc.event, tc.body(t)); rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body)
			}
			if got := ev.Events(); len(got) != 0 {
				t.Fatalf("events = %+v, want none", got)
			}
		})
	}

	// Off without the token: a closed run pull request is ignored.
	f := newFixture(t)
	if rec := f.send("pull_request", closed()(t)); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "ignored") {
		t.Fatalf("status = %d %q, want 200 ignored", rec.Code, rec.Body)
	}
	if rec := f.send("pull_request_review", reviewEvent(t, "submitted", nil)); rec.Code != http.StatusOK {
		t.Fatalf("review status = %d, want 200", rec.Code)
	}
}

// A forged or malformed event is refused before anything is reported.
func TestRunPullRequestEventsRefuseBadInput(t *testing.T) {
	f, ev := eventsFixture(t)
	body := reviewEvent(t, "submitted", nil)
	if rec := deliver(f.h, "pull_request_review", "wrong-secret", body); rec.Code != http.StatusUnauthorized {
		t.Fatalf("forged status = %d, want 401", rec.Code)
	}
	for name, body := range map[string][]byte{
		"review without id":   reviewEvent(t, "submitted", map[string]any{"id": 0}),
		"review without time": reviewEvent(t, "submitted", map[string]any{"submitted_at": nil}),
		"bad repository":      reviewEvent(t, "submitted", nil, func(m map[string]any) { m["repository"].(map[string]any)["full_name"] = "acme/../x" }),
		"not json":            []byte("{"),
	} {
		if rec := f.send("pull_request_review", body); rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: status = %d, want 400", name, rec.Code)
		}
	}
	// A state with no times is dropped, and the check still runs.
	rec := f.send("pull_request", prEvent(t, "opened"))
	if rec.Code != http.StatusAccepted || len(f.gh.CheckRuns()) != 1 {
		t.Fatalf("status = %d, check runs = %d, want 202 and a check", rec.Code, len(f.gh.CheckRuns()))
	}
	f.h.Wait()
	if got := ev.Events(); len(got) != 0 {
		t.Fatalf("events = %+v, want none", got)
	}
}

// A pull request the coordinator did not queue is logged, not retried.
func TestRunPullRequestEventUnknownToTheCoordinator(t *testing.T) {
	f, ev := eventsFixture(t)
	ev.Err = &app.RefusedError{Status: http.StatusNotFound, Code: "not_found", Message: "pull request not found"}
	if rec := f.send("pull_request", prEvent(t, "closed", prState(map[string]any{"closed_at": merged}))); rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", rec.Code)
	}
	if !strings.Contains(f.logs.String(), "the coordinator did not queue this pull request") {
		t.Fatalf("logs lack the 404 line:\n%s", f.logs)
	}
	ev.Err = errors.New("boom")
	f.send("pull_request", prEvent(t, "closed", prState(map[string]any{"closed_at": merged})))
	if !strings.Contains(f.logs.String(), `"error":"boom"`) {
		t.Fatalf("logs lack the error line:\n%s", f.logs)
	}
	if n := len(ev.Events()); n != 2 {
		t.Fatalf("events = %d, want 2 attempts", n)
	}
	if slices.ContainsFunc(strings.Split(f.logs.String(), "\n"), func(l string) bool { return strings.Contains(l, "Secret") }) {
		t.Fatal("logs carry pull request text")
	}
}
