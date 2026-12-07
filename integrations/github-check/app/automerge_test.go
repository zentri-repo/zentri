// SPDX-License-Identifier: Apache-2.0

package app_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"zentri.dev/zentri/integrations/github-check/app"
)

func ptr[T any](v T) *T { return &v }

// newAutomergeFixture is newFixture with the eligibility check on.
func newAutomergeFixture(t *testing.T, appID int64) *fixture {
	t.Helper()
	f := newFixture(t)
	f.co.Automerge = app.AutomergeResult{Conclusion: app.Success, MergeCheck: app.Success, Risk: "low", SessionID: ptr("s-1")}
	f.h = app.NewHandler(app.HandlerConfig{
		WebhookSecret: app.NewSecret(testSecret),
		Repos:         testRepos(t),
		GitHub:        f.gh,
		Coordinator:   f.co,
		Logger:        newLogger(f.logs),
		Automerge:     true,
		AppID:         appID,
	})
	return f
}

// runsByName maps each created check run by name.
func runsByName(t *testing.T, f *fixture) map[string]app.CheckRun {
	t.Helper()
	out := map[string]app.CheckRun{}
	for _, r := range f.gh.CheckRuns() {
		if _, dup := out[r.Run.Name]; dup {
			t.Fatalf("two check runs named %q", r.Run.Name)
		}
		out[r.Run.Name] = r.Run
	}
	return out
}

// checkRunEvent returns a check_run payload for a Re-run of name.
func checkRunEvent(t *testing.T, action, name string, edits ...func(map[string]any)) []byte {
	t.Helper()
	m := map[string]any{
		"action": action,
		"check_run": map[string]any{
			"name":     name,
			"head_sha": testHeadSHA,
			"app":      map[string]any{"id": testAppID},
			"pull_requests": []any{map[string]any{
				"number": 7,
				"head":   map[string]any{"ref": testHeadRef, "sha": testHeadSHA, "repo": map[string]any{"id": testRepoID}},
				"base":   map[string]any{"ref": "main", "repo": map[string]any{"id": testRepoID}},
			}},
		},
		"repository":   map[string]any{"id": testRepoID, "full_name": "acme/api"},
		"installation": map[string]any{"id": testInstallID},
	}
	for _, edit := range edits {
		edit(m)
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func firstPR(m map[string]any) map[string]any {
	return m["check_run"].(map[string]any)["pull_requests"].([]any)[0].(map[string]any)
}

func TestAutomergeOffPostsOneRun(t *testing.T) {
	f := newFixture(t)
	f.send("pull_request", prEvent(t, "opened"))
	if run := f.onlyRun(t); run.Name != app.CheckName {
		t.Fatalf("name = %q", run.Name)
	}
	for _, c := range f.co.Calls() {
		if c.Check != app.CheckName {
			t.Fatalf("call = %+v", c)
		}
	}
}

func TestAutomergeOnPostsBothRuns(t *testing.T) {
	f := newAutomergeFixture(t, 0)
	if rec := f.send("pull_request", prEvent(t, "synchronize")); rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d", rec.Code)
	}
	calls := f.co.Calls()
	if len(calls) != 2 || calls[0].Check != app.CheckName || calls[1].Check != app.AutomergeCheckName {
		t.Fatalf("calls = %+v", calls)
	}
	if strings.Join(calls[1].Request.Files, ",") != "auth/login.go,README.md" || calls[1].Request.HeadSHA != testHeadSHA ||
		calls[1].ProjectID != testProject {
		t.Fatalf("automerge request = %+v", calls[1])
	}
	if n := f.gh.FileListings(); n != 1 {
		t.Fatalf("file listings = %d, want 1", n)
	}
	runs := runsByName(t, f)
	am, ok := runs[app.AutomergeCheckName]
	if !ok || len(runs) != 2 {
		t.Fatalf("runs = %+v", runs)
	}
	if am.Conclusion != app.Success || am.Title != "Eligible for auto-merge" || am.HeadSHA != testHeadSHA || am.Text != "" {
		t.Fatalf("automerge run = %+v", am)
	}
	if !strings.Contains(am.Summary, "Merge check: passed. Risk: low. Session: s\\-1.") {
		t.Fatalf("summary = %q", am.Summary)
	}
}

func TestAutomergeFailureRendering(t *testing.T) {
	f := newAutomergeFixture(t, 0)
	f.co.Automerge = app.AutomergeResult{
		Conclusion: app.Failure, MergeCheck: app.Failure, Risk: "high<script>",
		Reasons: []app.AutomergeReason{
			{Rule: "protected_path", Detail: "matches *[x](http://evil)*", Path: ptr("```\n# hi")},
			{Rule: "budget", Detail: "over", Metric: "p95_ms"},
		},
		ReasonsOmitted: 3,
		Budgets: []app.BudgetResult{
			{Metric: "p95_ms", Max: ptr(250.0), Value: ptr(312.5), Pass: false},
			{Metric: "| injected [x](y)", Min: ptr(0.8), Pass: false},
		},
	}
	f.send("pull_request", prEvent(t, "opened"))
	am := runsByName(t, f)[app.AutomergeCheckName]
	if am.Conclusion != app.Failure || am.Title != "Not eligible for auto-merge: 5 reasons" {
		t.Fatalf("run = %+v", am)
	}
	for _, want := range []string{"Risk: unknown.", "| `p95_ms` | max 250 | 312.5 | fail |", "| (invalid name) | min 0.8 | none | fail |"} {
		if !strings.Contains(am.Summary, want) {
			t.Fatalf("summary lacks %q:\n%s", want, am.Summary)
		}
	}
	if strings.Contains(am.Summary, "injected") || strings.Contains(am.Summary, "script") {
		t.Fatalf("summary carries coordinator text:\n%s", am.Summary)
	}
	if !strings.HasPrefix(am.Text, "````\n") || !strings.HasSuffix(am.Text, "\n````") {
		t.Fatalf("text not fenced past the path's backticks:\n%s", am.Text)
	}
	for _, want := range []string{"protected_path ```# hi: matches", "budget metric p95_ms: over", "3 more reasons not listed."} {
		if !strings.Contains(am.Text, want) {
			t.Fatalf("text lacks %q:\n%s", want, am.Text)
		}
	}
}

func TestAutomergeOneReasonTitle(t *testing.T) {
	f := newAutomergeFixture(t, 0)
	f.co.Automerge = app.AutomergeResult{Conclusion: app.Failure, Reasons: []app.AutomergeReason{{Rule: "disabled", Detail: "off"}}}
	f.send("pull_request", prEvent(t, "opened"))
	if am := runsByName(t, f)[app.AutomergeCheckName]; am.Title != "Not eligible for auto-merge: 1 reason" ||
		!strings.Contains(am.Summary, "Risk: none, no session.") || !strings.Contains(am.Summary, "Merge check: unknown.") {
		t.Fatalf("run = %+v", am)
	}
}

func TestAutomergeCoordinatorErrorFailsOnlyItsRun(t *testing.T) {
	f := newAutomergeFixture(t, 0)
	f.co.AutomergeErr = app.ErrCoordinatorUnavailable
	f.send("pull_request", prEvent(t, "opened"))
	runs := runsByName(t, f)
	if runs[app.CheckName].Conclusion != app.Success {
		t.Fatalf("merge run = %+v", runs[app.CheckName])
	}
	am := runs[app.AutomergeCheckName]
	if am.Conclusion != app.Failure || am.Title != "Zentri auto-merge eligibility could not run" || !strings.Contains(am.Summary, "Re-run") {
		t.Fatalf("automerge run = %+v", am)
	}
}

func TestAutomergeBlockedPullRequestFailsBoth(t *testing.T) {
	t.Run("fork with session branch", func(t *testing.T) {
		f := newAutomergeFixture(t, 0)
		f.send("pull_request", prEvent(t, "opened", func(m map[string]any) { head(m)["repo"] = map[string]any{"id": 77} }))
		runs := runsByName(t, f)
		if len(runs) != 2 || runs[app.CheckName].Conclusion != app.Failure || runs[app.AutomergeCheckName].Conclusion != app.Failure {
			t.Fatalf("runs = %+v", runs)
		}
		if len(f.co.Calls()) != 0 {
			t.Fatalf("coordinator called")
		}
	})
	t.Run("files error", func(t *testing.T) {
		f := newAutomergeFixture(t, 0)
		f.gh.FilesErr = errors.New("boom")
		f.send("pull_request", prEvent(t, "opened"))
		runs := runsByName(t, f)
		if runs[app.AutomergeCheckName].Title != "Zentri auto-merge eligibility could not run" ||
			runs[app.CheckName].Title != "Zentri merge check could not run" {
			t.Fatalf("runs = %+v", runs)
		}
	})
	t.Run("too many files", func(t *testing.T) {
		f := newAutomergeFixture(t, 0)
		f.gh.FilesErr = app.ErrTooManyFiles
		f.send("pull_request", prEvent(t, "opened"))
		runs := runsByName(t, f)
		if !strings.Contains(runs[app.AutomergeCheckName].Summary, "auto-merge eligibility cannot see") ||
			runs[app.AutomergeCheckName].Conclusion != app.Failure {
			t.Fatalf("runs = %+v", runs)
		}
	})
}

func TestRerunEachCheck(t *testing.T) {
	for _, name := range []string{app.CheckName, app.AutomergeCheckName} {
		t.Run(name, func(t *testing.T) {
			f := newAutomergeFixture(t, testAppID)
			if rec := f.send("check_run", checkRunEvent(t, "rerequested", name)); rec.Code != http.StatusAccepted {
				t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
			}
			calls := f.co.Calls()
			if len(calls) != 1 || calls[0].Check != name || calls[0].Request.PullRequest != 7 ||
				calls[0].Request.HeadRef != testHeadRef || calls[0].Request.BaseRef != "main" {
				t.Fatalf("calls = %+v", calls)
			}
			runs := runsByName(t, f)
			if len(runs) != 1 || runs[name].HeadSHA != testHeadSHA {
				t.Fatalf("runs = %+v", runs)
			}
			if r := f.gh.CheckRuns()[0]; r.InstallationID != testInstallID || r.Repo != (app.Repo{Owner: "acme", Name: "api"}) {
				t.Fatalf("target = %+v", r)
			}
		})
	}
}

func TestRerunIgnored(t *testing.T) {
	cases := map[string]struct {
		automerge bool
		body      func(t *testing.T) []byte
	}{
		"other action":  {true, func(t *testing.T) []byte { return checkRunEvent(t, "completed", app.CheckName) }},
		"unknown name":  {true, func(t *testing.T) []byte { return checkRunEvent(t, "rerequested", "ci/build") }},
		"automerge off": {false, func(t *testing.T) []byte { return checkRunEvent(t, "rerequested", app.AutomergeCheckName) }},
		"another app": {true, func(t *testing.T) []byte {
			return checkRunEvent(t, "rerequested", app.CheckName, func(m map[string]any) {
				m["check_run"].(map[string]any)["app"] = map[string]any{"id": 999}
			})
		}},
		"no pull requests": {true, func(t *testing.T) []byte {
			return checkRunEvent(t, "rerequested", app.CheckName, func(m map[string]any) {
				m["check_run"].(map[string]any)["pull_requests"] = []any{}
			})
		}},
		"newer head": {true, func(t *testing.T) []byte {
			return checkRunEvent(t, "rerequested", app.CheckName, func(m map[string]any) {
				firstPR(m)["head"].(map[string]any)["sha"] = strings.Repeat("a", 40)
			})
		}},
		"other base repo": {true, func(t *testing.T) []byte {
			return checkRunEvent(t, "rerequested", app.CheckName, func(m map[string]any) {
				firstPR(m)["base"].(map[string]any)["repo"] = map[string]any{"id": 77}
			})
		}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newAutomergeFixture(t, testAppID)
			if !tc.automerge {
				f = newFixture(t)
			}
			if rec := f.send("check_run", tc.body(t)); rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", rec.Code)
			}
			f.noCalls(t)
		})
	}
}

func TestRerunAnyAppWhenAppIDUnset(t *testing.T) {
	f := newAutomergeFixture(t, 0)
	f.send("check_run", checkRunEvent(t, "rerequested", app.CheckName, func(m map[string]any) {
		m["check_run"].(map[string]any)["app"] = map[string]any{"id": 999}
	}))
	if len(f.co.Calls()) != 1 {
		t.Fatalf("calls = %+v", f.co.Calls())
	}
}

func TestRerunRefusesInvalidFields(t *testing.T) {
	cases := map[string]func(map[string]any){
		"bad head sha":    func(m map[string]any) { m["check_run"].(map[string]any)["head_sha"] = "nope" },
		"no app":          func(m map[string]any) { delete(m["check_run"].(map[string]any), "app") },
		"no installation": func(m map[string]any) { delete(m, "installation") },
		"bad repo name":   func(m map[string]any) { m["repository"].(map[string]any)["full_name"] = "acme" },
		"bad head ref":    func(m map[string]any) { firstPR(m)["head"].(map[string]any)["ref"] = "a\nb" },
		"bad number":      func(m map[string]any) { firstPR(m)["number"] = 0 },
	}
	for name, edit := range cases {
		t.Run(name, func(t *testing.T) {
			f := newAutomergeFixture(t, testAppID)
			if rec := f.send("check_run", checkRunEvent(t, "rerequested", app.CheckName, edit)); rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400", rec.Code)
			}
			f.noCalls(t)
		})
	}
}

func TestRerunFromForkPullRequest(t *testing.T) {
	f := newAutomergeFixture(t, testAppID)
	f.send("check_run", checkRunEvent(t, "rerequested", app.AutomergeCheckName, func(m map[string]any) {
		firstPR(m)["head"].(map[string]any)["repo"] = map[string]any{"id": 77}
	}))
	if run := f.onlyRun(t); run.Conclusion != app.Failure || run.Name != app.AutomergeCheckName {
		t.Fatalf("run = %+v", run)
	}
}

func TestAutomergeCheckClient(t *testing.T) {
	c, _ := newCoordinator(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/base/v1/projects/"+testProject+"/automerge-check" {
			t.Errorf("path = %s", r.URL.Path)
		}
		b, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(b), `"files":[]`) {
			t.Errorf("body = %s", b)
		}
		_, _ = io.WriteString(w, `{"conclusion":"failure","summary":"ignored","session_id":null,"merge_check":"success","risk":"high",
			"reasons":[{"rule":"risk","detail":"high","path":null,"metric":""}],"reasons_omitted":0,
			"budgets":[{"metric":"p95_ms","max":250,"min":null,"value":null,"pass":false}]}`)
	})
	res, err := c.AutomergeCheck(context.Background(), testProject, app.MergeCheckRequest{HeadRef: testHeadRef, HeadSHA: testHeadSHA, BaseRef: "main", PullRequest: 7})
	if err != nil {
		t.Fatal(err)
	}
	if res.Conclusion != app.Failure || res.SessionID != nil || res.Risk != "high" || len(res.Reasons) != 1 ||
		len(res.Budgets) != 1 || *res.Budgets[0].Max != 250 || res.Budgets[0].Value != nil {
		t.Fatalf("result = %+v", res)
	}
}

func TestAutomergeCheckClientRefusesBadVerdicts(t *testing.T) {
	for name, body := range map[string]string{
		"neutral":           `{"conclusion":"neutral"}`,
		"pass with reasons": `{"conclusion":"success","reasons":[{"rule":"risk","detail":"x"}]}`,
		"pass with omitted": `{"conclusion":"success","reasons_omitted":2}`,
	} {
		t.Run(name, func(t *testing.T) {
			c, _ := newCoordinator(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, body) })
			_, err := c.AutomergeCheck(context.Background(), testProject, app.MergeCheckRequest{})
			if !errors.Is(err, app.ErrCoordinatorBadResponse) {
				t.Fatalf("err = %v", err)
			}
		})
	}
}
