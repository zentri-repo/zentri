// SPDX-License-Identifier: Apache-2.0

package app_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"zentri.dev/zentri/integrations/github-check/app"
)

const (
	testSession = "6f1d2c3b-4a5e-4f60-8a7b-9c0d1e2f3a4b"
	testBranch  = "zentri/rotate-keys-1e2f3a4b"
)

// pullsFake is the pull request half of fakeGitHub.
type pullsFake struct {
	existing     []map[string]any
	createStatus int
	createReply  map[string]any
	created      []map[string]any
	listQueries  []string
	jwtCalls     int
	noInstall    bool
	// commits are the messages of the created pull request's commits.
	commits []string
	edits   []map[string]any
	paths   []string
}

func (f *fakeGitHub) repoInstallation(w http.ResponseWriter, r *http.Request) {
	f.checkHeaders(r)
	jwt, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if _, err := verifyJWT(f.pub, jwt); err != nil {
		http.Error(w, "bad jwt", http.StatusUnauthorized)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prs.jwtCalls++
	if f.prs.noInstall || r.PathValue("owner") != "acme" {
		http.Error(w, "not installed", http.StatusNotFound)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"id": 99})
}

func (f *fakeGitHub) repository(w http.ResponseWriter, r *http.Request) {
	if !f.authorized(w, r) {
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"default_branch": "main"})
}

func (f *fakeGitHub) listPulls(w http.ResponseWriter, r *http.Request) {
	if !f.authorized(w, r) {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prs.listQueries = append(f.prs.listQueries, r.URL.RawQuery)
	out := f.prs.existing
	if out == nil {
		out = []map[string]any{}
	}
	_ = json.NewEncoder(w).Encode(out)
}

func (f *fakeGitHub) createPull(w http.ResponseWriter, r *http.Request) {
	if !f.authorized(w, r) {
		return
	}
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		f.t.Errorf("create pull body: %v", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prs.created = append(f.prs.created, body)
	if f.prs.createStatus != 0 {
		w.Header().Set("X-GitHub-Request-Id", "ABCD:422")
		http.Error(w, "LEAKY-BODY-422", f.prs.createStatus)
		return
	}
	reply := f.prs.createReply
	if reply == nil {
		reply = map[string]any{"number": 12, "html_url": "https://github.com/acme/api/pull/12"}
	}
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(reply)
}

func (f *fakeGitHub) pullCommits(w http.ResponseWriter, r *http.Request) {
	if !f.authorized(w, r) {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prs.paths = append(f.prs.paths, r.Method+" "+r.URL.RequestURI())
	out := []map[string]any{}
	for _, m := range f.prs.commits {
		out = append(out, map[string]any{"commit": map[string]any{"message": m}})
	}
	_ = json.NewEncoder(w).Encode(out)
}

func (f *fakeGitHub) editPull(w http.ResponseWriter, r *http.Request) {
	if !f.authorized(w, r) {
		return
	}
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		f.t.Errorf("edit pull body: %v", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prs.paths = append(f.prs.paths, r.Method+" "+r.URL.RequestURI())
	f.prs.edits = append(f.prs.edits, body)
	_ = json.NewEncoder(w).Encode(map[string]any{"number": 12})
}

var acmeAPI = app.Repo{Owner: "acme", Name: "api"}

func TestOpenPullRequestCreates(t *testing.T) {
	f, srv := newFakeGitHub(t)
	c := newClient(t, srv)
	got, err := c.OpenPullRequest(context.Background(), acmeAPI, app.NewPullRequest{
		Head: testBranch, Title: "Rotate\tthe keys", Body: "## Report\n\nDone.", Draft: true})
	if err != nil || got.Number != 12 || got.URL != "https://github.com/acme/api/pull/12" || got.Existing {
		t.Fatalf("open = %+v, %v", got, err)
	}
	if len(f.prs.listQueries) != 1 || f.prs.listQueries[0] != "head=acme%3A"+strings.ReplaceAll(testBranch, "/", "%2F")+"&per_page=1&state=all" {
		t.Fatalf("list queries = %v", f.prs.listQueries)
	}
	if len(f.prs.created) != 1 {
		t.Fatalf("created %d", len(f.prs.created))
	}
	b := f.prs.created[0]
	if b["head"] != testBranch || b["base"] != "main" || b["draft"] != true || b["maintainer_can_modify"] != false ||
		b["title"] != "Rotate the keys" || b["body"] != "## Report\n\nDone." {
		t.Fatalf("create body = %v", b)
	}
	// The opener's token is its own, with write on pull requests and no
	// more.
	toks := f.tokens()
	if len(toks) != 1 || toks[0].installation != "99" {
		t.Fatalf("token calls = %+v", toks)
	}
	perms, _ := json.Marshal(toks[0].body["permissions"])
	if string(perms) != `{"contents":"read","metadata":"read","pull_requests":"write"}` {
		t.Fatalf("opener token permissions = %s", perms)
	}
}

// A run with no title, for which the coordinator sends the branch, gets its
// pull request titled after its one commit, as GitHub would title it; with
// more commits, the branch stays the title.
func TestOpenPullRequestUntitled(t *testing.T) {
	for name, c := range map[string]struct {
		title   string
		commits []string
		want    any
	}{
		"one commit":  {testBranch, []string{"docs: add\tCONTRIBUTING.md\n\nExplain how.\n\nSigned-off-by: R <r@example.com>"}, "docs: add CONTRIBUTING.md"},
		"blank title": {" \n", []string{"docs: add CONTRIBUTING.md"}, "docs: add CONTRIBUTING.md"},
		"two commits": {testBranch, []string{"one", "two"}, nil},
		"no subject":  {testBranch, []string{"\n\nbody only"}, nil},
		"no commits":  {testBranch, nil, nil},
	} {
		t.Run(name, func(t *testing.T) {
			f, srv := newFakeGitHub(t)
			f.prs.commits = c.commits
			got, err := newClient(t, srv).OpenPullRequest(context.Background(), acmeAPI, app.NewPullRequest{Head: testBranch, Title: c.title})
			if err != nil || got.Number != 12 {
				t.Fatalf("open = %+v, %v", got, err)
			}
			if len(f.prs.created) != 1 || f.prs.created[0]["title"] != testBranch {
				t.Fatalf("created = %v", f.prs.created)
			}
			if f.prs.paths[0] != "GET /repos/acme/api/pulls/12/commits?per_page=2" {
				t.Fatalf("paths = %q", f.prs.paths)
			}
			var title any
			if len(f.prs.edits) == 1 {
				title = f.prs.edits[0]["title"]
				if len(f.prs.edits[0]) != 1 || f.prs.paths[1] != "PATCH /repos/acme/api/pulls/12" {
					t.Fatalf("edit = %v at %q", f.prs.edits[0], f.prs.paths)
				}
			}
			if len(f.prs.edits) > 1 || title != c.want {
				t.Fatalf("edits = %v, want title %v", f.prs.edits, c.want)
			}
		})
	}

	f, srv := newFakeGitHub(t)
	f.prs.commits = []string{"docs: add CONTRIBUTING.md"}
	if _, err := newClient(t, srv).OpenPullRequest(context.Background(), acmeAPI, app.NewPullRequest{Head: testBranch, Title: "Add docs"}); err != nil {
		t.Fatal(err)
	}
	if len(f.prs.paths) != 0 {
		t.Fatalf("a titled pull request was retitled: %q", f.prs.paths)
	}
}

func TestOpenPullRequestFindsExisting(t *testing.T) {
	f, srv := newFakeGitHub(t)
	f.prs.existing = []map[string]any{{"number": 5, "html_url": "https://github.com/acme/api/pull/5", "state": "closed"}}
	got, err := newClient(t, srv).OpenPullRequest(context.Background(), acmeAPI, app.NewPullRequest{Head: testBranch, Title: "x"})
	if err != nil || got.Number != 5 || !got.Existing {
		t.Fatalf("open = %+v, %v", got, err)
	}
	if len(f.prs.created) != 0 {
		t.Fatal("created a second pull request for the branch")
	}
}

func TestOpenPullRequestErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		edit     func(*fakeGitHub)
		rejected bool
	}{
		"422":           {func(f *fakeGitHub) { f.prs.createStatus = 422 }, true},
		"500":           {func(f *fakeGitHub) { f.prs.createStatus = 500 }, false},
		"not installed": {func(f *fakeGitHub) { f.prs.noInstall = true }, false},
		"http url": {func(f *fakeGitHub) {
			f.prs.createReply = map[string]any{"number": 3, "html_url": "http://github.com/a"}
		}, false},
		"no number":    {func(f *fakeGitHub) { f.prs.createReply = map[string]any{"html_url": "https://github.com/a"} }, false},
		"existing bad": {func(f *fakeGitHub) { f.prs.existing = []map[string]any{{"number": 0}} }, false},
	} {
		t.Run(name, func(t *testing.T) {
			f, srv := newFakeGitHub(t)
			tc.edit(f)
			_, err := newClient(t, srv).OpenPullRequest(context.Background(), acmeAPI, app.NewPullRequest{Head: testBranch, Title: "x"})
			if err == nil || errors.Is(err, app.ErrPullRequestRejected) != tc.rejected {
				t.Fatalf("err = %v, want rejected %v", err, tc.rejected)
			}
			if strings.Contains(err.Error(), "LEAKY") || strings.Contains(err.Error(), "ghs_") {
				t.Fatalf("error leaks: %v", err)
			}
		})
	}
}

// fakeQueue is the coordinator's pull request queue.
type fakeQueue struct {
	mu       sync.Mutex
	rows     []app.RunPullRequest
	leaseErr error
	acks     map[string]app.RunPRAck
}

func (q *fakeQueue) LeasePullRequests(_ context.Context, maxRows, leaseSeconds int) ([]app.RunPullRequest, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.leaseErr != nil {
		return nil, q.leaseErr
	}
	if maxRows != 10 || leaseSeconds != 300 {
		return nil, errors.New("unexpected lease shape")
	}
	out := q.rows
	q.rows = nil
	return out, nil
}

func (q *fakeQueue) AckPullRequest(_ context.Context, sessionID string, ack app.RunPRAck) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.acks == nil {
		q.acks = map[string]app.RunPRAck{}
	}
	q.acks[sessionID] = ack
	return nil
}

// fakeOpener records what the opener asked GitHub for.
type fakeOpener struct {
	mu    sync.Mutex
	asked []app.NewPullRequest
	repos []app.Repo
	err   map[string]error
}

func (o *fakeOpener) OpenPullRequest(_ context.Context, repo app.Repo, pr app.NewPullRequest) (app.OpenedPullRequest, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.asked = append(o.asked, pr)
	o.repos = append(o.repos, repo)
	if err := o.err[pr.Head]; err != nil {
		return app.OpenedPullRequest{}, err
	}
	return app.OpenedPullRequest{Number: len(o.asked), URL: "https://github.com/acme/api/pull/1"}, nil
}

func row(session, branch, project string) app.RunPullRequest {
	return app.RunPullRequest{SessionID: session, LeaseID: "lease-" + session[:4], Attempt: 1, ProjectID: project,
		Branch: branch, Outcome: "done", Title: "Rotate the keys", Body: "report"}
}

func TestOpenerAcks(t *testing.T) {
	m, err := app.ParseRepoMap([]byte(`{"repositories":{"Acme/API":"` + testProject + `",
		"acme/one":"11111111-1111-4111-8111-111111111111","acme/two":"11111111-1111-4111-8111-111111111111"}}`))
	if err != nil {
		t.Fatal(err)
	}
	const (
		s1 = "00000000-0000-4000-8000-0000aaaaaaa1"
		s2 = "00000000-0000-4000-8000-0000aaaaaaa2"
		s3 = "00000000-0000-4000-8000-0000aaaaaaa3"
		s4 = "00000000-0000-4000-8000-0000aaaaaaa4"
		s5 = "00000000-0000-4000-8000-0000aaaaaaa5"
		s6 = "00000000-0000-4000-8000-0000aaaaaaa6"
		s7 = "00000000-0000-4000-8000-0000aaaaaaa7"
	)
	noTitle := row(s7, "zentri/x-aaaaaaa7", testProject)
	noTitle.Title, noTitle.Draft = " \n", true
	q := &fakeQueue{rows: []app.RunPullRequest{
		row(s1, "zentri/a-aaaaaaa1", testProject),
		row(s2, "main", testProject),                                         // not a run branch
		row(s3, "zentri/c-bbbbbbbb", testProject),                            // another session's suffix
		row(s4, "zentri/d-aaaaaaa4", "11111111-1111-4111-8111-111111111111"), // two repos
		row(s5, "zentri/e-aaaaaaa5", testProject),
		row(s6, "zentri/f-aaaaaaa6", testProject),
		noTitle,
	}}
	o := &fakeOpener{err: map[string]error{
		"zentri/e-aaaaaaa5": app.ErrPullRequestRejected,
		"zentri/f-aaaaaaa6": errors.New("github: status 502"),
	}}
	var logs lockedBuffer
	n, err := app.NewOpener(app.OpenerConfig{Repos: m, GitHub: o, Coordinator: q, Logger: newLogger(&logs)}).PollOnce(context.Background())
	if err != nil || n != 7 {
		t.Fatalf("poll = %d, %v", n, err)
	}
	want := map[string]string{s1: app.AckOpened, s2: app.AckFailed, s3: app.AckFailed, s4: app.AckRetry,
		s5: app.AckFailed, s6: app.AckRetry, s7: app.AckOpened}
	for sid, outcome := range want {
		if a := q.acks[sid]; a.Outcome != outcome || a.LeaseID != "lease-"+sid[:4] {
			t.Errorf("ack %s = %+v, want %s", sid, a, outcome)
		}
	}
	if a := q.acks[s1]; a.Number != 1 || a.URL != "https://github.com/acme/api/pull/1" {
		t.Errorf("opened ack = %+v", a)
	}
	if a := q.acks[s6]; a.Number != 0 || a.URL != "" {
		t.Errorf("retry ack carries a pull request: %+v", a)
	}
	// GitHub hears only of mapped run branches; the map's spelling of the
	// repository is used, and a blank title is left for the client.
	if len(o.asked) != 4 || o.repos[0] != (app.Repo{Owner: "Acme", Name: "API"}) {
		t.Fatalf("asked GitHub %+v for %+v", o.asked, o.repos)
	}
	if last := o.asked[3]; last.Title != " \n" || !last.Draft || last.Body != "report" {
		t.Fatalf("untitled pull request = %+v", last)
	}
	if strings.Contains(logs.String(), testIntegrationToken) {
		t.Fatal("log holds the token")
	}
}

func TestOpenerRunStops(t *testing.T) {
	q := &fakeQueue{leaseErr: errors.New("coordinator unavailable")}
	var logs lockedBuffer
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		app.NewOpener(app.OpenerConfig{Repos: testRepos(t), GitHub: &fakeOpener{}, Coordinator: q,
			Logger: newLogger(&logs), Interval: time.Millisecond}).Run(ctx)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(logs.String(), "coordinator unavailable") && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop")
	}
	if !strings.Contains(logs.String(), "coordinator unavailable") {
		t.Fatal("lease error not logged")
	}
}

func TestCoordinatorLeaseAndAck(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	c, _ := newCoordinator(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		b, _ := json.Marshal(body)
		mu.Lock()
		seen = append(seen, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization")+" "+string(b))
		mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/lease"):
			_, _ = w.Write([]byte(`{"pull_requests":[{"session_id":"` + testSession + `","lease_id":"l1","attempt":2,
				"branch":"` + testBranch + `","title":"T","body":"B","draft":true}]}`))
		case strings.HasSuffix(r.URL.Path, "/ack"):
			if body["outcome"] == "retry" {
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"error":{"code":"lease_lost","message":"gone"}}`))
				return
			}
			_, _ = w.Write([]byte(`{"status":"opened"}`))
		}
	})
	prs, err := c.LeasePullRequests(context.Background(), 10, 300)
	if err != nil || len(prs) != 1 || prs[0].SessionID != testSession || prs[0].Attempt != 2 || !prs[0].Draft || prs[0].Body != "B" {
		t.Fatalf("lease = %+v, %v", prs, err)
	}
	if err := c.AckPullRequest(context.Background(), testSession, app.RunPRAck{LeaseID: "l1", Outcome: app.AckOpened,
		Number: 4, URL: "https://github.com/acme/api/pull/4"}); err != nil {
		t.Fatal(err)
	}
	var refused *app.RefusedError
	err = c.AckPullRequest(context.Background(), testSession, app.RunPRAck{LeaseID: "l1", Outcome: app.AckRetry})
	if !errors.As(err, &refused) || refused.Code != "lease_lost" || !errors.Is(err, app.ErrCoordinatorRefused) {
		t.Fatalf("lease_lost ack = %v", err)
	}
	if err := c.AckPullRequest(context.Background(), "../lease", app.RunPRAck{}); err == nil {
		t.Fatal("ack of a session ID that is not a UUID was sent")
	}
	bearer := "Bearer " + testIntegrationToken
	want := []string{
		"POST /base/v1/integrations/github/pull-requests/lease " + bearer + ` {"lease_seconds":300,"max":10}`,
		"POST /base/v1/integrations/github/pull-requests/" + testSession + "/ack " + bearer +
			` {"lease_id":"l1","number":4,"outcome":"opened","url":"https://github.com/acme/api/pull/4"}`,
		"POST /base/v1/integrations/github/pull-requests/" + testSession + "/ack " + bearer + ` {"lease_id":"l1","outcome":"retry"}`,
	}
	if strings.Join(seen, "\n") != strings.Join(want, "\n") {
		t.Fatalf("requests:\n%s\nwant:\n%s", strings.Join(seen, "\n"), strings.Join(want, "\n"))
	}
}

func TestRepoMapRepo(t *testing.T) {
	m, err := app.ParseRepoMap([]byte(`{"repositories":{"Acme/API":"` + testProject + `",
		"acme/one":"11111111-1111-4111-8111-111111111111","acme/two":"11111111-1111-4111-8111-111111111111"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if r, ok := m.Repo(strings.ToUpper(testProject)); !ok || r != (app.Repo{Owner: "Acme", Name: "API"}) {
		t.Fatalf("Repo = %v, %v", r, ok)
	}
	for _, id := range []string{"11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222", "x"} {
		if r, ok := m.Repo(id); ok {
			t.Fatalf("Repo(%s) = %v", id, r)
		}
	}
}
