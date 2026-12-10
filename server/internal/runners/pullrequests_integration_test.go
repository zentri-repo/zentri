// SPDX-License-Identifier: Apache-2.0

//go:build integration

package runners_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"zentri.dev/zentri/server/internal/auth"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/runners"
	"zentri.dev/zentri/server/internal/testdb"
)

type leasedPR struct {
	runners.PullRequest
	Title string `json:"title"`
	Body  string `json:"body"`
	Draft bool   `json:"draft"`
}

// appToken is a runs:pr integration token, the GitHub App's.
func (f fixture) appToken(t *testing.T, scope string) string {
	t.Helper()
	sec, _, err := f.w.Auth.CreateIntegrationToken(testdb.Ctx(t), f.w.Admin.P, strings.ReplaceAll(scope, ":", "-"), scope)
	if err != nil {
		t.Fatal(err)
	}
	return sec.Value
}

// run dispatches, leases, and finishes topic i, and returns its session
// and own branch.
func (f fixture) run(t *testing.T, i int, outcome string, push bool) (uuid.UUID, string) {
	t.Helper()
	in := f.queued(t, i)
	f.dispatch(t, in.ID)
	l := f.lease(t, f.tok)
	if l == nil {
		t.Fatal("nothing to lease")
	}
	f.heartbeat(t, l.SessionID)
	branch := "zentri/run-" + l.SessionID.String()[28:]
	body := map[string]any{"outcome": outcome}
	if push {
		body["branch"] = branch
	}
	if res := f.finish(t, l.SessionID, body); res.Status != http.StatusOK {
		t.Fatalf("finish %s: %d %s", outcome, res.Status, res.Body)
	}
	return l.SessionID, branch
}

func (f fixture) leasePRs(t *testing.T, tok string, n int) []leasedPR {
	t.Helper()
	res := f.w.Do(t, "POST", "/v1/integrations/github/pull-requests/lease", tok, map[string]any{"max": n, "lease_seconds": 60})
	if res.Status != http.StatusOK {
		t.Fatalf("lease pull requests: %d %s", res.Status, res.Body)
	}
	var out struct {
		PullRequests []leasedPR `json:"pull_requests"`
	}
	res.JSON(t, &out)
	return out.PullRequests
}

func (f fixture) ackPR(t *testing.T, tok string, sid uuid.UUID, body map[string]any) testdb.Response {
	t.Helper()
	return f.w.Do(t, "POST", fmt.Sprintf("/v1/integrations/github/pull-requests/%s/ack", sid), tok, body)
}

// A run that ends done or needs_human with its branch waits for the
// GitHub App, which leases it with the report as the body and acks it; the
// owner hears of the opened pull request (ADR-0019, D3).
func TestRunPullRequests(t *testing.T) {
	f := newFixture(t)
	f.mapOwn(t, "rita-key")
	app := f.appToken(t, auth.ScopeRunsPR)

	done, doneBranch := f.run(t, 6, "done", true)
	f.w.Clock.Advance(time.Second)
	human, _ := f.run(t, 7, "needs_human", true)
	f.run(t, 8, "done", false)
	f.run(t, 9, "failed", true)
	// The title is the intent's summary on one line, redacted, with its
	// ticket in front. A summary stored before the extractor redacted it is
	// redacted here. Without a summary (no extractor here) it is the first
	// line of the session's latest plan, and with neither, the branch.
	if _, err := f.w.Owner.Exec(testdb.Ctx(t), `UPDATE intents SET summary = $2, ticket_ref = 'OPS-12'
		WHERE id = (SELECT intent_id FROM sessions WHERE id = $1)`, done, "Rotate the\nwebhook keys token="+strings.Repeat("Q7", 8)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.w.Owner.Exec(testdb.Ctx(t), `INSERT INTO plans
		(id, session_id, project_id, summary, steps, files, symbols, redacted, created_at)
		SELECT $2, id, project_id, $3, '[]', '{}', '[]', false, now() FROM sessions WHERE id = $1`,
		human, uuid.New(), "Fix the retry loop\nthen the docs"); err != nil {
		t.Fatal(err)
	}

	// Only the App's scope leases.
	for _, tok := range []string{f.appToken(t, auth.ScopeChecksRead), f.w.Admin.Token, f.lead.Token} {
		res := f.w.Do(t, "POST", "/v1/integrations/github/pull-requests/lease", tok, map[string]any{"max": 5, "lease_seconds": 60})
		if res.Status != http.StatusForbidden {
			t.Fatalf("lease without runs:pr: %d %s", res.Status, res.Body)
		}
	}
	for _, body := range []map[string]any{{"max": 0, "lease_seconds": 60}, {"max": 21, "lease_seconds": 60},
		{"max": 1, "lease_seconds": 10}, {"max": 1, "lease_seconds": 60, "extra": true}} {
		if res := f.w.Do(t, "POST", "/v1/integrations/github/pull-requests/lease", app, body); res.Status != http.StatusBadRequest {
			t.Fatalf("lease %v: %d", body, res.Status)
		}
	}

	prs := f.leasePRs(t, app, 5)
	if len(prs) != 2 || prs[0].SessionID != done || prs[1].SessionID != human {
		t.Fatalf("leased %+v", prs)
	}
	d, h := prs[0], prs[1]
	if d.Branch != doneBranch || d.Outcome != runners.OutcomeDone || d.Attempt != 1 || d.Draft ||
		d.Title != "OPS-12: Rotate the webhook keys token=[REDACTED:assignment]" || !strings.Contains(d.Body, "<!-- zentri:report v1 session="+done.String()) {
		t.Fatalf("done pull request %+v", d)
	}
	if h.Outcome != runners.OutcomeNeedsHuman || !h.Draft || h.Title != "Fix the retry loop" {
		t.Fatalf("needs_human pull request %+v", h)
	}
	if again := f.leasePRs(t, app, 5); len(again) != 0 {
		t.Fatalf("leased held rows again: %+v", again)
	}

	// Ack checks.
	for _, body := range []map[string]any{
		{"lease_id": d.LeaseID, "outcome": "opened"},
		{"lease_id": d.LeaseID, "outcome": "opened", "number": 7, "url": "http://github.com/acme/shop/pull/7"},
		{"lease_id": d.LeaseID, "outcome": "opened", "number": 7, "url": "https://x@github.com/acme/shop/pull/7"},
		{"lease_id": d.LeaseID, "outcome": "opened", "number": 0, "url": "https://github.com/acme/shop/pull/7"},
		{"lease_id": d.LeaseID, "outcome": "retry", "number": 7},
		{"lease_id": d.LeaseID, "outcome": "merged"},
		{"outcome": "retry"},
	} {
		if res := f.ackPR(t, app, d.SessionID, body); res.Status != http.StatusBadRequest {
			t.Fatalf("ack %v: %d %s", body, res.Status, res.Body)
		}
	}
	if res := f.ackPR(t, app, d.SessionID, map[string]any{"lease_id": h.LeaseID, "outcome": "retry"}); res.ErrorCode() != "lease_lost" {
		t.Fatalf("ack with another row's lease: %d %s", res.Status, res.Body)
	}
	if res := f.ackPR(t, app, uuid.New(), map[string]any{"lease_id": d.LeaseID, "outcome": "retry"}); res.Status != http.StatusNotFound {
		t.Fatalf("ack of no row: %d", res.Status)
	}
	foreign := f.w.ForeignAdmin(t)
	sec, _, err := f.w.Auth.CreateIntegrationToken(testdb.Ctx(t), foreign.P, "gh", auth.ScopeRunsPR)
	if err != nil {
		t.Fatal(err)
	}
	if res := f.ackPR(t, sec.Value, d.SessionID, map[string]any{"lease_id": d.LeaseID, "outcome": "failed"}); res.Status != http.StatusNotFound {
		t.Fatalf("ack from another org: %d %s", res.Status, res.Body)
	}
	if n := len(f.leasePRs(t, sec.Value, 5)); n != 0 {
		t.Fatalf("another org leased %d rows", n)
	}

	opened := map[string]any{"lease_id": d.LeaseID, "outcome": "opened", "number": 7, "url": "https://github.com/acme/shop/pull/7"}
	for range 2 {
		var st runners.PRState
		res := f.ackPR(t, app, d.SessionID, opened)
		res.JSON(t, &st)
		if res.Status != http.StatusOK || st.Status != domain.RunPROpened {
			t.Fatalf("opened ack: %d %s", res.Status, res.Body)
		}
	}
	if n := f.notices(t, domain.NoticeRunPROpened); len(n) != 1 || n[0]["url"] != opened["url"] || n[0]["number"] != float64(7) ||
		n[0]["session_id"] != done.String() {
		t.Fatalf("run_pr_opened notices %v", n)
	}

	// A retry waits out its backoff; a lease that runs out comes back.
	var st runners.PRState
	res := f.ackPR(t, app, h.SessionID, map[string]any{"lease_id": h.LeaseID, "outcome": "retry"})
	res.JSON(t, &st)
	if st.Status != domain.RunPRPending || st.NextAttemptAt == nil || !st.NextAttemptAt.Equal(f.w.Clock.Now().Add(time.Minute)) {
		t.Fatalf("retry ack: %d %s", res.Status, res.Body)
	}
	if n := len(f.leasePRs(t, app, 5)); n != 0 {
		t.Fatalf("leased %d rows inside the backoff", n)
	}
	f.w.Clock.Advance(time.Minute)
	prs = f.leasePRs(t, app, 5)
	if len(prs) != 1 || prs[0].Attempt != 2 {
		t.Fatalf("after the backoff: %+v", prs)
	}
	if res := f.ackPR(t, app, h.SessionID, map[string]any{"lease_id": h.LeaseID, "outcome": "failed"}); res.ErrorCode() != "lease_lost" {
		t.Fatalf("ack with the old lease: %d %s", res.Status, res.Body)
	}
	f.w.Clock.Advance(time.Minute)
	prs = f.leasePRs(t, app, 5)
	if len(prs) != 1 || prs[0].Attempt != 3 {
		t.Fatalf("after the lease ran out: %+v", prs)
	}
	res = f.ackPR(t, app, h.SessionID, map[string]any{"lease_id": prs[0].LeaseID, "outcome": "failed"})
	res.JSON(t, &st)
	if st.Status != domain.RunPRDead {
		t.Fatalf("failed ack: %d %s", res.Status, res.Body)
	}
	if n := len(f.leasePRs(t, app, 5)); n != 0 {
		t.Fatalf("leased %d dead rows", n)
	}
	verifyChain(t, f.w)
}

// A row the App leases MaxPRAttempts times without opening dies.
func TestRunPullRequestAttemptCap(t *testing.T) {
	f := newFixture(t)
	f.mapOwn(t, "rita-key")
	app := f.appToken(t, auth.ScopeRunsPR)
	sid, _ := f.run(t, 10, "done", true)
	for i := 1; i <= runners.MaxPRAttempts; i++ {
		prs := f.leasePRs(t, app, 1)
		if len(prs) != 1 || prs[0].Attempt != i {
			t.Fatalf("lease %d: %+v", i, prs)
		}
		f.w.Clock.Advance(time.Minute)
	}
	if n := len(f.leasePRs(t, app, 1)); n != 0 {
		t.Fatalf("leased past the cap: %d", n)
	}
	var status string
	if err := f.w.Owner.QueryRow(testdb.Ctx(t), `SELECT status FROM run_pull_requests WHERE session_id = $1`, sid).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != string(domain.RunPRDead) {
		t.Fatalf("status after the cap: %s", status)
	}
}
