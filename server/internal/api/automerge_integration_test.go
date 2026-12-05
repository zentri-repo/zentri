// SPDX-License-Identifier: Apache-2.0

//go:build integration

package api_test

import (
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"zentri.dev/zentri/server/internal/auth"
	"zentri.dev/zentri/server/internal/automerge"
	"zentri.dev/zentri/server/internal/claims"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/testdb"
)

// ADR-0022 end to end: a done, low-risk session whose files were claimed
// becomes eligible only once a lead turns the check on and CI reports
// every budget within its limit. The worst report wins, a protected path
// always fails, and every verdict is audited.
func TestAutomergeEligibility(t *testing.T) {
	w := testdb.NewWorld(t)
	ctx := testdb.Ctx(t)
	lead := w.User(t, "lea", domain.RoleLead)
	eng := w.User(t, "ben", domain.RoleEngineer)
	view := w.User(t, "vic", domain.RoleViewer)
	p := w.Project(t, "web")
	s, agent := w.Session(t, eng, p.ID)
	if _, err := w.Claims.Request(ctx, agent.P.Actor(), s.ID, []string{"web/app.ts", ".github/workflows/ci.yml"}, claims.Options{}); err != nil {
		t.Fatal(err)
	}
	for _, to := range []domain.SessionStatus{domain.SessionRunning, domain.SessionDone} {
		if _, err := w.Sessions.Transition(ctx, eng.P.Actor(), s.ID, to); err != nil {
			t.Fatal(err)
		}
	}
	ci := integrationToken(t, w, auth.ScopeBudgetsReport)
	checks := integrationToken(t, w, auth.ScopeChecksRead)
	base := "/v1/projects/" + p.ID.String()
	sha := strings.Repeat("a", 40)
	body := map[string]any{"head_ref": "zentri/web-" + s.ID.String()[28:], "head_sha": sha, "base_ref": "main",
		"pull_request": 7, "files": []string{"web/app.ts"}}
	check := func(token string, files ...string) automerge.Verdict {
		t.Helper()
		b := maps.Clone(body)
		if files != nil {
			b["files"] = files
		}
		r := w.Do(t, http.MethodPost, base+"/automerge-check", token, b)
		if r.Status != http.StatusOK {
			t.Fatalf("check: %d %s", r.Status, r.Body)
		}
		var v automerge.Verdict
		r.JSON(t, &v)
		return v
	}
	expect := func(v automerge.Verdict, rules ...string) {
		t.Helper()
		if rules == nil {
			rules = []string{}
		}
		if got := v.Rules(); !slices.Equal(got, rules) {
			t.Fatalf("rules %v, want %v\n%s", got, rules, v.Summary)
		}
	}

	// Off by default: the verdict is computed, and fails.
	var set automerge.Settings
	r := w.Do(t, http.MethodGet, base+"/automerge", view.Token, nil)
	r.JSON(t, &set)
	if r.Status != http.StatusOK || set.Enabled || len(set.Budgets) != 0 || set.UpdatedBy != nil {
		t.Fatalf("default settings: %d %+v", r.Status, set)
	}
	expect(check(checks), "disabled")

	r = w.Do(t, http.MethodPatch, base+"/automerge", lead.Token, map[string]any{"enabled": true,
		"budgets": []map[string]any{{"metric": "bundle_kb", "max": 250}, {"metric": "coverage_pct", "min": 80}}})
	r.JSON(t, &set)
	if r.Status != http.StatusOK || !set.Enabled || len(set.Budgets) != 2 || *set.UpdatedBy != "lea" {
		t.Fatalf("enable: %d %s", r.Status, r.Body)
	}
	if r := w.Do(t, http.MethodPatch, base+"/automerge", lead.Token, map[string]any{
		"budgets": []map[string]any{{"metric": "x", "max": 1, "min": 0}}}); r.Status != http.StatusBadRequest {
		t.Fatalf("both limits: %d", r.Status)
	}
	expect(check(view.Token), "budget_missing")

	report := func(metrics ...map[string]any) {
		t.Helper()
		if r := w.Do(t, http.MethodPost, base+"/budget-results", ci, map[string]any{"head_sha": sha, "metrics": metrics}); r.Status != http.StatusAccepted {
			t.Fatalf("report: %d %s", r.Status, r.Body)
		}
	}
	report(map[string]any{"name": "bundle_kb", "value": 240}, map[string]any{"name": "coverage_pct", "value": 85})
	v := check(checks)
	expect(v)
	if v.SessionID == nil || *v.SessionID != s.ID || v.Risk != domain.RiskLow {
		t.Fatalf("eligible verdict: %+v", v)
	}

	// A protected path fails even though the session claimed it.
	expect(check(checks, "web/app.ts", ".github/workflows/ci.yml"), "protected_path")

	// A later, better report cannot hide a worse one.
	report(map[string]any{"name": "bundle_kb", "value": 300})
	report(map[string]any{"name": "bundle_kb", "value": 100})
	expect(check(checks), "budget_exceeded")

	// The checks token cannot report, and the CI token cannot check.
	if r := w.Do(t, http.MethodPost, base+"/budget-results", checks, map[string]any{"head_sha": sha,
		"metrics": []map[string]any{{"name": "bundle_kb", "value": 1}}}); r.Status != http.StatusForbidden {
		t.Fatalf("checks token reported: %d", r.Status)
	}
	if r := w.Do(t, http.MethodPost, base+"/automerge-check", ci, body); r.Status != http.StatusForbidden {
		t.Fatalf("budgets token checked: %d", r.Status)
	}

	var n int
	if err := w.Owner.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action = 'automerge.check' AND target_id = '7'`).Scan(&n); err != nil || n != 5 {
		t.Fatalf("audited checks: %d %v", n, err)
	}
	if err := w.Owner.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action = 'budget.report' AND target_id = $1
		AND detail->'metrics' = '["bundle_kb"]'`, sha).Scan(&n); err != nil || n != 2 {
		t.Fatalf("audited reports: %d %v", n, err)
	}
}

// A commit holds a bounded number of values.
func TestBudgetResultsAreBounded(t *testing.T) {
	w := testdb.NewWorld(t)
	p := w.Project(t, "web")
	ci := integrationToken(t, w, auth.ScopeBudgetsReport)
	metrics := make([]map[string]any, automerge.MaxMetricsPerReport)
	for i := range metrics {
		metrics[i] = map[string]any{"name": "m", "value": i}
	}
	path := "/v1/projects/" + p.ID.String() + "/budget-results"
	sha := strings.Repeat("b", 64)
	for range automerge.MaxResultsPerCommit / automerge.MaxMetricsPerReport {
		w.Clock.Advance(1e9)
		if r := w.Do(t, http.MethodPost, path, ci, map[string]any{"head_sha": sha, "metrics": metrics}); r.Status != http.StatusAccepted {
			t.Fatalf("report: %d %s", r.Status, r.Body)
		}
	}
	w.Clock.Advance(1e9)
	r := w.Do(t, http.MethodPost, path, ci, map[string]any{"head_sha": sha, "metrics": metrics[:1]})
	if r.Status != http.StatusTooManyRequests || r.ErrorCode() != "budget_results_full" {
		t.Fatalf("past the cap: %d %s", r.Status, r.Body)
	}
	if r := w.Do(t, http.MethodPost, path, ci, map[string]any{"head_sha": "HEAD", "metrics": metrics[:1]}); r.Status != http.StatusBadRequest {
		t.Fatalf("bad sha: %d", r.Status)
	}
}

func integrationToken(t *testing.T, w *testdb.World, scope string) string {
	t.Helper()
	sec, _, err := w.Auth.CreateIntegrationToken(testdb.Ctx(t), w.Admin.P, strings.ReplaceAll(scope, ":", "-"), scope)
	if err != nil {
		t.Fatal(err)
	}
	return sec.Value
}
