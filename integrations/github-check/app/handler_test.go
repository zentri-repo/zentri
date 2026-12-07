// SPDX-License-Identifier: Apache-2.0

package app_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"zentri.dev/zentri/integrations/github-check/app"
)

type fixture struct {
	gh   *app.MockGitHub
	co   *app.MockCoordinator
	logs *lockedBuffer
	h    *app.Handler
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{
		gh:   &app.MockGitHub{Files: []string{"auth/login.go", "README.md"}},
		co:   &app.MockCoordinator{Result: app.MergeCheckResult{Conclusion: app.Success, Summary: "No conflicts.", SessionID: "s-1"}},
		logs: &lockedBuffer{},
	}
	f.h = app.NewHandler(app.HandlerConfig{
		WebhookSecret: app.NewSecret(testSecret),
		Repos:         testRepos(t),
		GitHub:        f.gh,
		Coordinator:   f.co,
		Logger:        newLogger(f.logs),
	})
	return f
}

// send delivers a webhook and waits for its background check.
func (f *fixture) send(event string, body []byte) *httptest.ResponseRecorder {
	rec := deliver(f.h, event, testSecret, body)
	f.h.Wait()
	return rec
}

func (f *fixture) onlyRun(t *testing.T) app.CheckRun {
	t.Helper()
	runs := f.gh.CheckRuns()
	if len(runs) != 1 {
		t.Fatalf("check runs = %d, want 1", len(runs))
	}
	return runs[0].Run
}

func (f *fixture) noCalls(t *testing.T) {
	t.Helper()
	if n := len(f.co.Calls()); n != 0 {
		t.Fatalf("coordinator calls = %d, want 0", n)
	}
	if n := len(f.gh.CheckRuns()); n != 0 {
		t.Fatalf("check runs = %d, want 0", n)
	}
}

func TestHandledActionsCreateCheckRun(t *testing.T) {
	for _, action := range []string{"opened", "synchronize", "reopened", "ready_for_review"} {
		t.Run(action, func(t *testing.T) {
			f := newFixture(t)
			rec := f.send("pull_request", prEvent(t, action))
			if rec.Code != http.StatusAccepted {
				t.Fatalf("status = %d, want 202", rec.Code)
			}
			calls := f.co.Calls()
			if len(calls) != 1 {
				t.Fatalf("coordinator calls = %d, want 1", len(calls))
			}
			want := app.MergeCheckRequest{
				HeadRef: testHeadRef, HeadSHA: testHeadSHA, BaseRef: "main", PullRequest: 7,
				Files: []string{"auth/login.go", "README.md"},
			}
			got := calls[0]
			if got.ProjectID != testProject || got.Request.HeadRef != want.HeadRef || got.Request.HeadSHA != want.HeadSHA ||
				got.Request.BaseRef != want.BaseRef || got.Request.PullRequest != want.PullRequest ||
				!slices.Equal(got.Request.Files, want.Files) {
				t.Fatalf("call = %+v, want project %s and %+v", got, testProject, want)
			}
			runs := f.gh.CheckRuns()
			if len(runs) != 1 {
				t.Fatalf("check runs = %d, want 1", len(runs))
			}
			r := runs[0]
			if r.InstallationID != testInstallID || r.Repo != (app.Repo{Owner: "acme", Name: "api"}) {
				t.Fatalf("check run target = %d %v", r.InstallationID, r.Repo)
			}
			if r.Run.HeadSHA != testHeadSHA || r.Run.Conclusion != app.Success || r.Run.Title == "" {
				t.Fatalf("check run = %+v", r.Run)
			}
			if !strings.Contains(r.Run.Summary, "No conflicts") || !strings.Contains(r.Run.Summary, "s\\-1") {
				t.Fatalf("summary = %q", r.Run.Summary)
			}
		})
	}
}

func TestIgnoredActions(t *testing.T) {
	for _, action := range []string{"closed", "edited", "labeled", "assigned", "converted_to_draft", "review_requested", ""} {
		t.Run(action, func(t *testing.T) {
			f := newFixture(t)
			// An ignored action is not validated, so a bad field does not matter.
			rec := f.send("pull_request", prEvent(t, action, func(m map[string]any) { m["number"] = -1 }))
			if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "ignored") {
				t.Fatalf("response = %d %q, want 200 ignored", rec.Code, rec.Body.String())
			}
			f.noCalls(t)
		})
	}
}

func TestIgnoredEvents(t *testing.T) {
	for _, event := range []string{"push", "issues", "check_run", "check_suite", "installation", "pull_request_review", ""} {
		t.Run(event, func(t *testing.T) {
			f := newFixture(t)
			rec := f.send(event, prEvent(t, "opened"))
			if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "ignored") {
				t.Fatalf("response = %d %q, want 200 ignored", rec.Code, rec.Body.String())
			}
			f.noCalls(t)
		})
	}
}

func TestPing(t *testing.T) {
	f := newFixture(t)
	rec := f.send("ping", []byte(`{"zen":"Keep it logically awesome.","hook_id":1}`))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "pong") {
		t.Fatalf("response = %d %q, want 200 pong", rec.Code, rec.Body.String())
	}
	f.noCalls(t)
}

func TestMethodNotAllowed(t *testing.T) {
	f := newFixture(t)
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/webhook", nil))
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != http.MethodPost {
		t.Fatalf("response = %d allow %q", rec.Code, rec.Header().Get("Allow"))
	}
}

func TestSignatureRefused(t *testing.T) {
	const marker = "BODY-MARKER-5f2a"
	body := prEvent(t, "opened", func(m map[string]any) { m["marker"] = marker })
	good := sign(testSecret, body)
	cases := map[string][]string{
		"missing":      nil,
		"empty":        {""},
		"sha1":         {"sha1=" + strings.Repeat("a", 40)},
		"malformed":    {"sha256=nothex"},
		"wrong secret": {sign("another-secret-0123456789", body)},
		"other body":   {sign(testSecret, append(bytes.Clone(body), ' '))},
		"two headers":  {good, good},
		"good and bad": {good, sign("another-secret-0123456789", body)},
	}
	for name, headers := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			req := httptest.NewRequest(http.MethodPost, "/webhook", bytes.NewReader(body))
			req.Header.Set("X-GitHub-Event", "pull_request")
			for _, v := range headers {
				req.Header.Add(app.SignatureHeader, v)
			}
			rec := httptest.NewRecorder()
			f.h.ServeHTTP(rec, req)
			f.h.Wait()
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401", rec.Code)
			}
			f.noCalls(t)
			logs := f.logs.String()
			if strings.Contains(logs, marker) || strings.Contains(logs, testSecret) {
				t.Fatalf("log holds the body or the secret: %s", logs)
			}
			if !strings.Contains(logs, "webhook refused") {
				t.Fatalf("log does not record the refusal: %s", logs)
			}
		})
	}
}

func TestOversizedBody(t *testing.T) {
	f := newFixture(t)
	body := bytes.Repeat([]byte("a"), app.MaxBodyBytes+1)
	rec := f.send("pull_request", body)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413", rec.Code)
	}
	f.noCalls(t)

	// A body at the cap is read and verified.
	body = body[:app.MaxBodyBytes]
	if rec := f.send("push", body); rec.Code != http.StatusOK {
		t.Fatalf("status at the cap = %d, want 200", rec.Code)
	}
}

func TestInvalidFieldsRefused(t *testing.T) {
	set := func(path ...any) func(map[string]any) {
		return func(m map[string]any) {
			cur := m
			for _, k := range path[:len(path)-2] {
				cur = cur[k.(string)].(map[string]any)
			}
			cur[path[len(path)-2].(string)] = path[len(path)-1]
		}
	}
	cases := map[string]func(map[string]any){
		"no owner":          set("repository", "full_name", "api"),
		"owner dash":        set("repository", "full_name", "-acme/api"),
		"name dot dot":      set("repository", "full_name", "acme/.."),
		"extra slash":       set("repository", "full_name", "acme/api/x"),
		"repo id zero":      set("repository", "id", 0),
		"number zero":       set("number", 0),
		"number negative":   set("number", -3),
		"number huge":       set("number", int64(1)<<40),
		"number string":     set("number", "7"),
		"installation none": func(m map[string]any) { delete(m, "installation") },
		"installation zero": set("installation", "id", 0),
		"sha short":         set("pull_request", "head", "sha", testHeadSHA[:39]),
		"sha upper":         set("pull_request", "head", "sha", strings.ToUpper(testHeadSHA)),
		"sha not hex":       set("pull_request", "head", "sha", strings.Repeat("g", 40)),
		"head ref empty":    set("pull_request", "head", "ref", ""),
		"head ref dot dot":  set("pull_request", "head", "ref", "a..b"),
		"head ref space":    set("pull_request", "head", "ref", "a b"),
		"head ref control":  set("pull_request", "head", "ref", "a\x7fb"),
		"head ref newline":  set("pull_request", "head", "ref", "a\nb"),
		"head ref lock":     set("pull_request", "head", "ref", "a/b.lock"),
		"head ref long":     set("pull_request", "head", "ref", strings.Repeat("a", 1025)),
		"head ref at brace": set("pull_request", "head", "ref", "a@{1}"),
		"base ref colon":    set("pull_request", "base", "ref", "main:x"),
		"base ref slash":    set("pull_request", "base", "ref", "/main"),
	}
	for name, edit := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			rec := f.send("pull_request", prEvent(t, "opened", edit))
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400", rec.Code)
			}
			f.noCalls(t)
		})
	}
	t.Run("not json", func(t *testing.T) {
		f := newFixture(t)
		if rec := f.send("pull_request", []byte("payload=%7B%7D")); rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
		f.noCalls(t)
	})
}

func TestUnmappedRepository(t *testing.T) {
	f := newFixture(t)
	rec := f.send("pull_request", prEvent(t, "opened", func(m map[string]any) {
		m["repository"].(map[string]any)["full_name"] = "acme/other"
	}))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "not mapped") {
		t.Fatalf("response = %d %q", rec.Code, rec.Body.String())
	}
	f.noCalls(t)
	if logs := f.logs.String(); !strings.Contains(logs, "acme/other") || !strings.Contains(logs, "not mapped") {
		t.Fatalf("log does not name the unmapped repository: %s", logs)
	}
}

func TestMappedRepositoryIgnoresCase(t *testing.T) {
	f := newFixture(t)
	f.send("pull_request", prEvent(t, "opened", func(m map[string]any) {
		m["repository"].(map[string]any)["full_name"] = "ACME/Api"
	}))
	if calls := f.co.Calls(); len(calls) != 1 || calls[0].ProjectID != testProject {
		t.Fatalf("calls = %+v", calls)
	}
}

func TestFailingVerdictListsFindings(t *testing.T) {
	f := newFixture(t)
	f.co.Result = app.MergeCheckResult{
		Conclusion: app.Failure,
		Summary:    "2 problems [see](https://evil.example)",
		SessionID:  "s-2",
		Findings: []app.Finding{
			{Rule: "held", Path: "auth/login.go", SessionID: "s-1", IntentID: "i-1"},
			{Rule: "unclaimed", Path: "evil```\n# heading.go", SessionID: "s-2", IntentID: "i-2"},
			{Rule: "decision", SessionID: "s-2", IntentID: "i-2", DecisionID: "d-1"},
		},
	}
	f.send("pull_request", prEvent(t, "synchronize"))
	run := f.onlyRun(t)
	if run.Conclusion != app.Failure || !strings.Contains(run.Title, "3 findings") {
		t.Fatalf("run = %+v", run)
	}
	if strings.Contains(run.Summary, "[see](") {
		t.Fatalf("summary renders a link: %q", run.Summary)
	}
	if !strings.Contains(run.Text, "held: auth/login.go (session s-1, intent i-1)") ||
		!strings.Contains(run.Text, "unclaimed: evil```# heading.go (session s-2, intent i-2)") ||
		!strings.Contains(run.Text, "decision: decision d-1 (session s-2, intent i-2)") {
		t.Fatalf("text = %q", run.Text)
	}
	if !strings.HasPrefix(run.Text, "````\n") || !strings.HasSuffix(run.Text, "\n````") {
		t.Fatalf("text fence does not outrun the path's backticks: %q", run.Text)
	}
}

func TestCoordinatorErrorsFailTheCheck(t *testing.T) {
	cases := map[string]struct {
		err  error
		want string
	}{
		"unavailable":  {fmt.Errorf("%w: dial tcp: connection refused", app.ErrCoordinatorUnavailable), "neutral check as passing"},
		"refused":      {fmt.Errorf("%w: status 403: forbidden: token lacks checks:read", app.ErrCoordinatorRefused), "checks:read"},
		"bad response": {fmt.Errorf("%w: bad json", app.ErrCoordinatorBadResponse), "not a merge check result"},
		"other":        {errors.New("boom"), "did not answer"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.co.Err = tc.err
			f.send("pull_request", prEvent(t, "opened"))
			run := f.onlyRun(t)
			if run.Conclusion != app.Failure || run.Title != "Zentri merge check could not run" {
				t.Fatalf("run = %+v, want a failure", run)
			}
			if !strings.Contains(run.Summary, tc.want) || !strings.Contains(run.Summary, "redeliver") {
				t.Fatalf("summary = %q, want %q and a retry hint", run.Summary, tc.want)
			}
		})
	}
}

func TestFilesErrorFailsTheCheck(t *testing.T) {
	f := newFixture(t)
	f.gh.FilesErr = errors.New("github: list pull request files: status 502")
	f.send("pull_request", prEvent(t, "opened"))
	if run := f.onlyRun(t); run.Conclusion != app.Failure || !strings.Contains(run.Summary, "could not list") {
		t.Fatalf("run = %+v", run)
	}
	if n := len(f.co.Calls()); n != 0 {
		t.Fatalf("coordinator calls = %d, want 0", n)
	}
}

func TestTooManyFilesFailsTheCheck(t *testing.T) {
	many := make([]string, app.MaxFiles+1)
	for i := range many {
		many[i] = fmt.Sprintf("f%d.go", i)
	}
	cases := map[string]func(*app.MockGitHub){
		"cap reached":          func(g *app.MockGitHub) { g.FilesErr = app.ErrTooManyFiles },
		"renames past the cap": func(g *app.MockGitHub) { g.Files = many },
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			setup(f.gh)
			f.send("pull_request", prEvent(t, "opened"))
			if run := f.onlyRun(t); run.Conclusion != app.Failure || !strings.Contains(run.Title, "too large") {
				t.Fatalf("run = %+v", run)
			}
			if n := len(f.co.Calls()); n != 0 {
				t.Fatalf("coordinator calls = %d, want 0", n)
			}
		})
	}
}

func TestForkWithSessionBranchFails(t *testing.T) {
	cases := map[string]func(map[string]any){
		"other repo":   func(m map[string]any) { head(m)["repo"] = map[string]any{"id": 77} },
		"deleted fork": func(m map[string]any) { head(m)["repo"] = nil },
	}
	for name, edit := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.send("pull_request", prEvent(t, "opened", edit))
			if run := f.onlyRun(t); run.Conclusion != app.Failure || !strings.Contains(run.Title, "Fork") {
				t.Fatalf("run = %+v", run)
			}
			if n := len(f.co.Calls()); n != 0 {
				t.Fatalf("coordinator calls = %d, want 0", n)
			}
		})
	}
	t.Run("ordinary fork branch is checked", func(t *testing.T) {
		f := newFixture(t)
		f.send("pull_request", prEvent(t, "opened", func(m map[string]any) {
			head(m)["repo"] = map[string]any{"id": 77}
			head(m)["ref"] = "feature/login"
		}))
		if calls := f.co.Calls(); len(calls) != 1 || calls[0].Request.HeadRef != "feature/login" {
			t.Fatalf("calls = %+v", calls)
		}
	})
}

type blockingCoordinator struct {
	started chan struct{}
	release chan struct{}
}

func (b *blockingCoordinator) MergeCheck(context.Context, string, app.MergeCheckRequest) (app.MergeCheckResult, error) {
	b.started <- struct{}{}
	<-b.release
	return app.MergeCheckResult{Conclusion: app.Success}, nil
}

func (b *blockingCoordinator) AutomergeCheck(context.Context, string, app.MergeCheckRequest) (app.AutomergeResult, error) {
	return app.AutomergeResult{Conclusion: app.Failure}, nil
}

func TestBusyRefusesPastTheCap(t *testing.T) {
	co := &blockingCoordinator{started: make(chan struct{}, 1), release: make(chan struct{})}
	gh := &app.MockGitHub{Files: []string{"a.go"}}
	h := app.NewHandler(app.HandlerConfig{
		WebhookSecret: app.NewSecret(testSecret),
		Repos:         testRepos(t),
		GitHub:        gh,
		Coordinator:   co,
		MaxInFlight:   1,
	})
	if rec := deliver(h, "pull_request", testSecret, prEvent(t, "opened")); rec.Code != http.StatusAccepted {
		t.Fatalf("first status = %d, want 202", rec.Code)
	}
	<-co.started
	if rec := deliver(h, "pull_request", testSecret, prEvent(t, "opened")); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("second status = %d, want 503", rec.Code)
	}
	close(co.release)
	h.Wait()
	if n := len(gh.CheckRuns()); n != 1 {
		t.Fatalf("check runs = %d, want 1", n)
	}
	if rec := deliver(h, "pull_request", testSecret, prEvent(t, "opened")); rec.Code != http.StatusAccepted {
		t.Fatalf("status after release = %d, want 202", rec.Code)
	}
	<-co.started
	h.Wait()
}

func TestOutputStaysUnderGitHubCaps(t *testing.T) {
	f := newFixture(t)
	findings := make([]app.Finding, 5000)
	for i := range findings {
		findings[i] = app.Finding{Rule: "held", Path: strings.Repeat("d/", 20) + fmt.Sprintf("f%d.go", i), SessionID: "s", IntentID: "i"}
	}
	f.co.Result = app.MergeCheckResult{Conclusion: app.Failure, Summary: strings.Repeat("é", 70000), Findings: findings}
	f.send("pull_request", prEvent(t, "opened"))
	run := f.onlyRun(t)
	if len(run.Summary) > 65535 || !strings.HasSuffix(run.Summary, "[truncated]") {
		t.Fatalf("summary is %d bytes, suffix %q", len(run.Summary), run.Summary[len(run.Summary)-20:])
	}
	if len(run.Text) > 65535 || !strings.HasPrefix(run.Text, "```\n") || !strings.HasSuffix(run.Text, "[truncated]\n```") {
		t.Fatalf("text is %d bytes, ends %q", len(run.Text), run.Text[len(run.Text)-30:])
	}
}
