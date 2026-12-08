// SPDX-License-Identifier: Apache-2.0

//go:build integration

package runners_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"zentri.dev/zentri/server/internal/auth"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/runners"
	"zentri.dev/zentri/server/internal/sessions"
	"zentri.dev/zentri/server/internal/stats"
	"zentri.dev/zentri/server/internal/testdb"
)

const prEvents = "/v1/integrations/github/pull-requests/events"

func (f fixture) prEvent(t *testing.T, tok string, body map[string]any) (int, bool) {
	t.Helper()
	res := f.w.Do(t, "POST", prEvents, tok, body)
	var out struct {
		Applied bool `json:"applied"`
	}
	if res.Status == http.StatusOK {
		res.JSON(t, &out)
	}
	return res.Status, out.Applied
}

func (f fixture) stateEvent(branch string, number int, st map[string]any) map[string]any {
	return map[string]any{"project_id": f.project.ID, "branch": branch, "number": number, "state": st}
}

func (f fixture) reviewEvent(branch string, number int, id int64, state string, at time.Time) map[string]any {
	return map[string]any{"project_id": f.project.ID, "branch": branch, "number": number,
		"review": map[string]any{"id": id, "state": state, "submitted_at": at}}
}

// openPRs leases the pending pull requests and acks each as opened with
// its number from numbers.
func (f fixture) openPRs(t *testing.T, app string, numbers map[uuid.UUID]int) {
	t.Helper()
	prs := f.leasePRs(t, app, 20)
	if len(prs) != len(numbers) {
		t.Fatalf("leased %d pull requests, want %d", len(prs), len(numbers))
	}
	for _, pr := range prs {
		res := f.ackPR(t, app, pr.SessionID, map[string]any{"lease_id": pr.LeaseID, "outcome": "opened",
			"number": numbers[pr.SessionID], "url": "https://github.com/acme/shop/pull/1"})
		if res.Status != http.StatusOK {
			t.Fatalf("ack: %d %s", res.Status, res.Body)
		}
	}
}

func (f fixture) factory(t *testing.T) stats.Factory {
	t.Helper()
	st, err := f.w.Stats.Project(testdb.Ctx(t), f.project.ID, 30)
	if err != nil {
		t.Fatal(err)
	}
	return st.Factory
}

func secs(d *float64) float64 {
	if d == nil {
		return -1
	}
	return *d
}

// The App's pull request events reach only pull requests the coordinator
// queued in the token's org, and only with runs:pr (T104, T106).
func TestPullRequestEventsAreBoundToKnownRuns(t *testing.T) {
	f := newFixture(t)
	f.mapOwn(t, "rita-key")
	app := f.appToken(t, auth.ScopeRunsPR)
	sid, branch := f.run(t, 1, "done", true)
	now := f.w.Clock.Now()
	open := map[string]any{"at": now, "ready_at": now, "auto_merge": false}

	for _, tok := range []string{f.appToken(t, auth.ScopeChecksRead), f.w.Admin.Token, f.lead.Token} {
		if code, _ := f.prEvent(t, tok, f.stateEvent(branch, 3, open)); code != http.StatusForbidden {
			t.Fatalf("event without runs:pr: %d", code)
		}
	}
	for _, body := range []map[string]any{
		f.stateEvent("main", 3, open),
		f.stateEvent(branch, 0, open),
		{"project_id": f.project.ID, "branch": branch, "number": 3},
		f.stateEvent(branch, 3, map[string]any{"auto_merge": false}),
		f.stateEvent(branch, 3, map[string]any{"at": now, "merged_at": now, "closed_at": now, "auto_merge": false}),
		f.stateEvent(branch, 3, map[string]any{"at": now, "merged_at": now, "merged_by": "user", "auto_merge": false}),
		f.stateEvent(branch, 3, map[string]any{"at": now.Add(time.Hour), "auto_merge": false}),
		f.stateEvent(branch, 3, map[string]any{"at": now.Add(-time.Hour), "auto_merge": false}),
		f.reviewEvent(branch, 3, 0, "approved", now),
		f.reviewEvent(branch, 3, 5, "pending", now),
		{"project_id": f.project.ID, "branch": branch, "number": 3, "state": open, "extra": 1},
	} {
		if code, _ := f.prEvent(t, app, body); code != http.StatusBadRequest {
			t.Fatalf("event %v: %d", body, code)
		}
	}

	// Unknown branch, another project, another org: missing.
	other := f.w.Project(t, "other")
	foreign := f.w.ForeignAdmin(t)
	sec, _, err := f.w.Auth.CreateIntegrationToken(testdb.Ctx(t), foreign.P, "gh", auth.ScopeRunsPR)
	if err != nil {
		t.Fatal(err)
	}
	moved := f.stateEvent(branch, 3, open)
	moved["project_id"] = other.ID
	for tok, body := range map[string]map[string]any{
		app:       f.stateEvent("zentri/run-deadbeef", 3, open),
		sec.Value: f.stateEvent(branch, 3, open),
	} {
		if code, _ := f.prEvent(t, tok, body); code != http.StatusNotFound {
			t.Fatalf("event %v: %d", body, code)
		}
	}
	if code, _ := f.prEvent(t, app, moved); code != http.StatusNotFound {
		t.Fatalf("event for another project: %d", code)
	}

	// Before the ack any number is taken; after it only the acked one.
	if code, applied := f.prEvent(t, app, f.stateEvent(branch, 9, open)); code != http.StatusOK || !applied {
		t.Fatalf("event before the ack: %d %v", code, applied)
	}
	f.openPRs(t, app, map[uuid.UUID]int{sid: 3})
	if code, _ := f.prEvent(t, app, f.stateEvent(branch, 9, open)); code != http.StatusNotFound {
		t.Fatalf("event with another number: %d", code)
	}
	if code, applied := f.prEvent(t, app, f.stateEvent(branch, 3, open)); code != http.StatusOK || applied {
		t.Fatalf("repeat: %d %v", code, applied)
	}
	verifyChain(t, f.w)
}

// State events apply in GitHub's order, a merge is final, and reviews are
// kept once each, so repeats and late deliveries change nothing (T104).
func TestPullRequestEventsConverge(t *testing.T) {
	f := newFixture(t)
	f.mapOwn(t, "rita-key")
	app := f.appToken(t, auth.ScopeRunsPR)
	sid, branch := f.run(t, 1, "done", true)
	f.openPRs(t, app, map[uuid.UUID]int{sid: 4})
	t0 := f.w.Clock.Now()
	f.w.Clock.Advance(time.Hour)
	at := func(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }
	send := func(body map[string]any, want bool) {
		t.Helper()
		if code, applied := f.prEvent(t, app, body); code != http.StatusOK || applied != want {
			t.Fatalf("event %v: %d applied=%v, want %v", body, code, applied, want)
		}
	}

	send(f.stateEvent(branch, 4, map[string]any{"at": at(1), "ready_at": at(1), "auto_merge": false}), true)
	send(f.stateEvent(branch, 4, map[string]any{"at": at(5), "auto_merge": true}), true)
	// Older than the last applied: ignored.
	send(f.stateEvent(branch, 4, map[string]any{"at": at(3), "auto_merge": false}), false)
	send(f.reviewEvent(branch, 4, 11, "approved", at(10)), true)
	send(f.reviewEvent(branch, 4, 11, "approved", at(10)), false)
	send(f.reviewEvent(branch, 4, 12, "approved", at(20)), true)
	send(f.reviewEvent(branch, 4, 12, "dismissed", at(20)), true)
	send(f.reviewEvent(branch, 4, 12, "approved", at(20)), false)
	// GitHub names the person who turned auto-merge on as the merger; the
	// auto-merge state at the merge decides.
	merged := map[string]any{"at": at(30), "closed_at": at(30), "merged_at": at(30), "merged_by": "user", "auto_merge": false}
	send(f.stateEvent(branch, 4, merged), true)
	send(f.stateEvent(branch, 4, merged), false)
	send(f.stateEvent(branch, 4, map[string]any{"at": at(40), "auto_merge": false}), false)

	var kind string
	var closed, mergedAt, ready time.Time
	if err := f.w.Owner.QueryRow(testdb.Ctx(t), `SELECT merge_kind, closed_at, merged_at, ready_at
		FROM run_pull_requests WHERE session_id = $1`, sid).Scan(&kind, &closed, &mergedAt, &ready); err != nil {
		t.Fatal(err)
	}
	if kind != "auto" || !mergedAt.Equal(at(30)) || !closed.Equal(at(30)) || !ready.Equal(at(1)) {
		t.Fatalf("row: %s merged %v closed %v ready %v", kind, mergedAt, closed, ready)
	}
	fa := f.factory(t)
	if fa.Merges == nil || fa.Merges.Auto != 1 || fa.Merges.Human != 0 {
		t.Fatalf("merges %+v", fa.Merges)
	}
	// The dismissed approval does not count: the last approval is at 10.
	hr := fa.HumanReview
	if hr == nil || hr.MergedWithApproval != 1 || hr.Reviews != 2 || hr.ReadyToApproval.Count != 1 ||
		secs(hr.ReadyToApproval.P50Seconds) != 9*60 {
		t.Fatalf("human review %+v", hr)
	}
	verifyChain(t, f.w)
}

// A pull request keeps at most MaxPRReviews reviews (T107).
func TestPullRequestReviewsAreCapped(t *testing.T) {
	f := newFixture(t)
	f.mapOwn(t, "rita-key")
	app := f.appToken(t, auth.ScopeRunsPR)
	sid, branch := f.run(t, 1, "done", true)
	f.openPRs(t, app, map[uuid.UUID]int{sid: 5})
	// Straight to the service: 200 calls would trip the API's rate limit.
	p := auth.Principal{Kind: domain.TokenIntegration, OrgID: f.project.OrgID, Scopes: []string{auth.ScopeRunsPR}}
	review := func(id int64, state domain.ReviewState) bool {
		t.Helper()
		res, err := f.w.Runners.RecordPullRequestEvent(testdb.Ctx(t), p, runners.PREvent{ProjectID: f.project.ID,
			Branch: branch, Number: 5, Review: &runners.PRReviewEvent{ID: id, State: state, SubmittedAt: f.w.Clock.Now()}})
		if err != nil {
			t.Fatal(err)
		}
		return res.Applied
	}
	for i := range runners.MaxPRReviews {
		if !review(int64(1000+i), domain.ReviewCommented) {
			t.Fatalf("review %d not kept", i)
		}
	}
	if review(5000, domain.ReviewApproved) {
		t.Fatal("review past the cap kept")
	}
	if !review(1000, domain.ReviewDismissed) {
		t.Fatal("dismissal at the cap dropped")
	}
}

// zt stats counts runs, outcomes, pull requests and lead times from the
// coordinator's own rows, and leaves the GitHub sections unavailable until
// the App reports (ADR-0025).
func TestFactoryStats(t *testing.T) {
	f := newFixture(t)
	f.mapOwn(t, "rita-key")
	app := f.appToken(t, auth.ScopeRunsPR)

	fa := f.factory(t)
	if fa.Runs.Total != 0 || fa.LeadTime.RequestToPR.Count != 0 || fa.LeadTime.RequestToPR.P50Seconds != nil ||
		fa.Merges != nil || fa.HumanReview != nil || fa.LeadTime.PRToMerge != nil || fa.LeadTime.RequestToMerge != nil {
		t.Fatalf("empty factory %+v", fa)
	}

	done, doneBranch := f.run(t, 1, "done", true)
	human, humanBranch := f.run(t, 2, "needs_human", true)
	f.run(t, 3, "failed", false)
	// A lost run: leased, then silent.
	lost := f.queued(t, 4)
	f.dispatch(t, lost.ID)
	l := f.lease(t, f.tok)
	f.heartbeat(t, l.SessionID)
	f.w.Clock.Advance(sessions.RunnerAbandonAfter + time.Second)
	if _, err := f.w.Sessions.SweepOnce(testdb.Ctx(t)); err != nil {
		t.Fatal(err)
	}
	// The needs_human intent runs again and is still running.
	f.dispatch(t, l.IntentID)
	again := f.lease(t, f.tok)
	if again == nil {
		t.Fatal("no second run")
	}

	f.w.Clock.Advance(10 * time.Minute)
	f.openPRs(t, app, map[uuid.UUID]int{done: 21, human: 22})

	fa = f.factory(t)
	o := fa.Runs.Outcomes
	if fa.Runs.Total != 5 || fa.Runs.Requests != 4 || fa.Runs.MaxPerRequest != 2 ||
		o.Done != 1 || o.NeedsHuman != 1 || o.Failed != 1 || o.Lost != 1 || o.Running != 1 || o.Unknown != 0 ||
		fa.Runs.ProviderKinds.User != 5 || fa.Runs.ProviderKinds.Service != 0 {
		t.Fatalf("runs %+v", fa.Runs)
	}
	if fa.PullRequests.Opened != 2 || fa.PullRequests.Pending != 0 || fa.PullRequests.Dead != 0 {
		t.Fatalf("pull requests %+v", fa.PullRequests)
	}
	if fa.LeadTime.RequestToPR.Count != 2 || fa.LeadTime.RequestToPR.P50Seconds == nil {
		t.Fatalf("request to pr %+v", fa.LeadTime.RequestToPR)
	}
	if fa.Merges != nil || fa.HumanReview != nil {
		t.Fatalf("GitHub sections before any event: %+v %+v", fa.Merges, fa.HumanReview)
	}

	// done merges by hand, human closes unmerged.
	now := f.w.Clock.Now()
	f.w.Clock.Advance(time.Hour)
	merged := now.Add(30 * time.Minute)
	for _, body := range []map[string]any{
		f.stateEvent(doneBranch, 21, map[string]any{"at": merged, "closed_at": merged, "merged_at": merged,
			"merged_by": "user", "auto_merge": false}),
		f.stateEvent(humanBranch, 22, map[string]any{"at": merged, "closed_at": merged, "auto_merge": false}),
	} {
		if code, applied := f.prEvent(t, app, body); code != http.StatusOK || !applied {
			t.Fatalf("event: %d %v", code, applied)
		}
	}
	fa = f.factory(t)
	if fa.Merges == nil || fa.Merges.Human != 1 || fa.Merges.Auto != 0 || fa.Merges.ClosedUnmerged != 1 {
		t.Fatalf("merges %+v", fa.Merges)
	}
	if p := fa.LeadTime.PRToMerge; p == nil || p.Count != 1 || secs(p.P50Seconds) != 30*60 {
		t.Fatalf("pr to merge %+v", p)
	}
	if p := fa.LeadTime.RequestToMerge; p == nil || p.Count != 1 || secs(p.P50Seconds) <= 30*60 {
		t.Fatalf("request to merge %+v", p)
	}
	if fa.HumanReview != nil {
		t.Fatalf("human review before any review event: %+v", fa.HumanReview)
	}

	// Another project in the org sees none of it (T108).
	other := f.w.Project(t, "other")
	st, err := f.w.Stats.Project(testdb.Ctx(t), other.ID, 30)
	if err != nil {
		t.Fatal(err)
	}
	if st.Factory.Runs.Total != 0 || st.Factory.PullRequests.Opened != 0 || st.Factory.Merges != nil {
		t.Fatalf("other project's factory %+v", st.Factory)
	}
}

// Finish keeps the run's outcome on its session.
func TestFinishKeepsTheRunOutcome(t *testing.T) {
	f := newFixture(t)
	f.mapOwn(t, "rita-key")
	for i, outcome := range []string{"done", "failed", "needs_human"} {
		sid, _ := f.run(t, i+1, outcome, false)
		var got string
		if err := f.w.Owner.QueryRow(testdb.Ctx(t), `SELECT run_outcome FROM sessions WHERE id = $1`, sid).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != outcome {
			t.Fatalf("run_outcome %q, want %q", got, outcome)
		}
	}
}
