// SPDX-License-Identifier: Apache-2.0

package app_test

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"zentri.dev/zentri/integrations/github-check/app"
)

const testAppID = 12345

type fileEntry struct {
	Filename         string `json:"filename"`
	PreviousFilename string `json:"previous_filename,omitempty"`
	Status           string `json:"status"`
}

// fakeGitHub is the slice of the GitHub REST API the App calls.
type fakeGitHub struct {
	t   *testing.T
	pub *rsa.PublicKey

	mu         sync.Mutex
	tokenTTL   time.Duration
	tokenCalls []tokenCall
	pages      []int
	files      []fileEntry
	fullPages  bool
	checkRuns  []map[string]any
	filesError int
	// Pull requests, for the opener (opener_test.go).
	prs pullsFake
}

type tokenCall struct {
	installation string
	body         map[string]any
	claims       map[string]any
}

func newFakeGitHub(t *testing.T) (*fakeGitHub, *httptest.Server) {
	t.Helper()
	f := &fakeGitHub{t: t, pub: &testKey(t).PublicKey, tokenTTL: time.Hour}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /app/installations/{id}/access_tokens", f.accessToken)
	mux.HandleFunc("GET /repos/{owner}/{repo}/pulls/{number}/files", f.listFiles)
	mux.HandleFunc("POST /repos/{owner}/{repo}/check-runs", f.createCheckRun)
	mux.HandleFunc("GET /repos/{owner}/{repo}/installation", f.repoInstallation)
	mux.HandleFunc("GET /repos/{owner}/{repo}", f.repository)
	mux.HandleFunc("GET /repos/{owner}/{repo}/pulls", f.listPulls)
	mux.HandleFunc("POST /repos/{owner}/{repo}/pulls", f.createPull)
	mux.HandleFunc("GET /repos/{owner}/{repo}/pulls/{number}/commits", f.pullCommits)
	mux.HandleFunc("PATCH /repos/{owner}/{repo}/pulls/{number}", f.editPull)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeGitHub) checkHeaders(r *http.Request) {
	if r.Header.Get("Accept") != "application/vnd.github+json" || r.Header.Get("X-GitHub-Api-Version") != "2022-11-28" ||
		!strings.HasPrefix(r.Header.Get("User-Agent"), "zentri-github-check/") {
		f.t.Errorf("%s %s headers = %v", r.Method, r.URL.Path, r.Header)
	}
}

func (f *fakeGitHub) accessToken(w http.ResponseWriter, r *http.Request) {
	f.checkHeaders(r)
	jwt, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		http.Error(w, "no bearer", http.StatusUnauthorized)
		return
	}
	claims, err := verifyJWT(f.pub, jwt)
	if err != nil {
		f.t.Errorf("app JWT: %v", err)
		http.Error(w, "bad jwt", http.StatusUnauthorized)
		return
	}
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		f.t.Errorf("token request body: %v", err)
	}
	f.mu.Lock()
	f.tokenCalls = append(f.tokenCalls, tokenCall{installation: r.PathValue("id"), body: body, claims: claims})
	n, ttl := len(f.tokenCalls), f.tokenTTL
	f.mu.Unlock()
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"token":      fmt.Sprintf("ghs_test%d", n),
		"expires_at": time.Now().Add(ttl).UTC().Format(time.RFC3339),
	})
}

func (f *fakeGitHub) authorized(w http.ResponseWriter, r *http.Request) bool {
	f.checkHeaders(r)
	if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ghs_test") {
		http.Error(w, "bad token", http.StatusUnauthorized)
		return false
	}
	return true
}

func (f *fakeGitHub) listFiles(w http.ResponseWriter, r *http.Request) {
	if !f.authorized(w, r) {
		return
	}
	if r.PathValue("owner") != "acme" || r.PathValue("repo") != "api" || r.PathValue("number") != "7" {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.filesError != 0 {
		w.Header().Set("X-GitHub-Request-Id", "ABCD:1234")
		http.Error(w, "LEAKY-BODY-9c1e", f.filesError)
		return
	}
	perPage, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if perPage != 100 || page < 1 {
		f.t.Errorf("query = %s", r.URL.RawQuery)
	}
	f.pages = append(f.pages, page)
	out := []fileEntry{}
	switch {
	case f.fullPages:
		for i := range perPage {
			out = append(out, fileEntry{Filename: fmt.Sprintf("p%d/f%d.go", page, i), Status: "modified"})
		}
	case (page-1)*perPage < len(f.files):
		out = f.files[(page-1)*perPage : min(page*perPage, len(f.files))]
	}
	_ = json.NewEncoder(w).Encode(out)
}

func (f *fakeGitHub) createCheckRun(w http.ResponseWriter, r *http.Request) {
	if !f.authorized(w, r) {
		return
	}
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		f.t.Errorf("check run body: %v", err)
	}
	f.mu.Lock()
	f.checkRuns = append(f.checkRuns, body)
	f.mu.Unlock()
	w.WriteHeader(http.StatusCreated)
	_, _ = w.Write([]byte(`{"id":1}`))
}

func (f *fakeGitHub) pagesSeen() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return fmt.Sprint(f.pages)
}

func (f *fakeGitHub) runs() []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]map[string]any(nil), f.checkRuns...)
}

func (f *fakeGitHub) tokens() []tokenCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]tokenCall(nil), f.tokenCalls...)
}

// verifyJWT checks an RS256 JWT against pub and returns its claims.
func verifyJWT(pub *rsa.PublicKey, jwt string) (map[string]any, error) {
	parts := strings.Split(jwt, ".")
	if len(parts) != 3 {
		return nil, errors.New("not three parts")
	}
	enc := base64.RawURLEncoding
	hdr, err := enc.DecodeString(parts[0])
	if err != nil {
		return nil, err
	}
	var h map[string]any
	if err := json.Unmarshal(hdr, &h); err != nil || h["alg"] != "RS256" || h["typ"] != "JWT" {
		return nil, fmt.Errorf("header = %s", hdr)
	}
	sig, err := enc.DecodeString(parts[2])
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, digest[:], sig); err != nil {
		return nil, fmt.Errorf("signature: %w", err)
	}
	raw, err := enc.DecodeString(parts[1])
	if err != nil {
		return nil, err
	}
	var claims map[string]any
	if err := json.Unmarshal(raw, &claims); err != nil {
		return nil, err
	}
	return claims, nil
}

func newClient(t *testing.T, srv *httptest.Server) *app.GitHubClient {
	t.Helper()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return app.NewGitHubClient(u, testAppID, testKey(t))
}

var acme = app.Repo{Owner: "acme", Name: "api"}

func TestAppJWTAndTokenRequest(t *testing.T) {
	fake, srv := newFakeGitHub(t)
	fake.files = []fileEntry{{Filename: "a.go"}}
	before := time.Now()
	if _, err := newClient(t, srv).PullRequestFiles(context.Background(), testInstallID, acme, 7); err != nil {
		t.Fatal(err)
	}
	calls := fake.tokens()
	if len(calls) != 1 {
		t.Fatalf("token calls = %d, want 1", len(calls))
	}
	c := calls[0]
	if c.installation != strconv.Itoa(testInstallID) {
		t.Fatalf("installation = %s", c.installation)
	}
	iat, exp := int64(c.claims["iat"].(float64)), int64(c.claims["exp"].(float64))
	if c.claims["iss"] != strconv.Itoa(testAppID) {
		t.Fatalf("iss = %#v, want the App ID as a string", c.claims["iss"])
	}
	if d := before.Unix() - 60 - iat; d < -2 || d > 2 {
		t.Fatalf("iat is %d s off a 60 s backdate", d)
	}
	if exp-iat > 600 || exp <= time.Now().Unix() {
		t.Fatalf("exp - iat = %d, want at most 600 and exp in the future", exp-iat)
	}
	repos, _ := json.Marshal(c.body["repositories"])
	perms, _ := json.Marshal(c.body["permissions"])
	if string(repos) != `["api"]` || string(perms) != `{"checks":"write","metadata":"read","pull_requests":"read"}` {
		t.Fatalf("token request = %s %s", repos, perms)
	}
}

func TestInstallationTokenCached(t *testing.T) {
	fake, srv := newFakeGitHub(t)
	fake.files = []fileEntry{{Filename: "a.go"}}
	c := newClient(t, srv)
	ctx := context.Background()
	for range 3 {
		if _, err := c.PullRequestFiles(ctx, testInstallID, acme, 7); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.CreateCheckRun(ctx, testInstallID, app.Repo{Owner: "ACME", Name: "API"}, app.CheckRun{HeadSHA: testHeadSHA, Conclusion: app.Success}); err != nil {
		t.Fatal(err)
	}
	if n := len(fake.tokens()); n != 1 {
		t.Fatalf("token calls = %d, want 1 for one installation and repository", n)
	}
	if _, err := c.PullRequestFiles(ctx, testInstallID+1, acme, 7); err != nil {
		t.Fatal(err)
	}
	if n := len(fake.tokens()); n != 2 {
		t.Fatalf("token calls = %d, want 2 after a second installation", n)
	}
}

func TestInstallationTokenNearExpiryRefetched(t *testing.T) {
	fake, srv := newFakeGitHub(t)
	fake.files = []fileEntry{{Filename: "a.go"}}
	fake.tokenTTL = 4 * time.Minute
	c := newClient(t, srv)
	for range 2 {
		if _, err := c.PullRequestFiles(context.Background(), testInstallID, acme, 7); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(fake.tokens()); n != 2 {
		t.Fatalf("token calls = %d, want 2 for a token inside the refresh margin", n)
	}
}

func TestPullRequestFilesPaginates(t *testing.T) {
	fake, srv := newFakeGitHub(t)
	var want []string
	for i := range 250 {
		e := fileEntry{Filename: fmt.Sprintf("f%03d.go", i), Status: "modified"}
		want = append(want, e.Filename)
		if i%10 == 0 {
			e.PreviousFilename = fmt.Sprintf("old/f%03d.go", i)
			e.Status = "renamed"
			want = append(want, e.PreviousFilename)
		}
		fake.files = append(fake.files, e)
	}
	// A file renamed onto a path the PR also lists counts once.
	fake.files = append(fake.files, fileEntry{Filename: "g.go", PreviousFilename: "f001.go", Status: "renamed"})
	want = append(want, "g.go")

	got, err := newClient(t, srv).PullRequestFiles(context.Background(), testInstallID, acme, 7)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("files = %d paths, want %d in order", len(got), len(want))
	}
	if p := fake.pagesSeen(); p != "[1 2 3]" {
		t.Fatalf("pages = %s, want [1 2 3]", p)
	}
}

func TestPullRequestFilesFullLastPage(t *testing.T) {
	fake, srv := newFakeGitHub(t)
	for i := range 100 {
		fake.files = append(fake.files, fileEntry{Filename: fmt.Sprintf("f%d.go", i)})
	}
	got, err := newClient(t, srv).PullRequestFiles(context.Background(), testInstallID, acme, 7)
	if err != nil || len(got) != 100 {
		t.Fatalf("files = %d, %v", len(got), err)
	}
	if p := fake.pagesSeen(); p != "[1 2]" {
		t.Fatalf("pages = %s, want [1 2]", p)
	}
}

func TestPullRequestFilesCap(t *testing.T) {
	fake, srv := newFakeGitHub(t)
	fake.fullPages = true
	_, err := newClient(t, srv).PullRequestFiles(context.Background(), testInstallID, acme, 7)
	if !errors.Is(err, app.ErrTooManyFiles) {
		t.Fatalf("err = %v, want ErrTooManyFiles", err)
	}
	if p := fake.pagesSeen(); !strings.HasPrefix(p, "[1 2 3 ") || !strings.HasSuffix(p, " 29 30]") || strings.Count(p, " ") != 29 {
		t.Fatalf("pages = %s, want 1 through 30", p)
	}
}

func TestCreateCheckRunBody(t *testing.T) {
	fake, srv := newFakeGitHub(t)
	run := app.CheckRun{HeadSHA: testHeadSHA, Conclusion: app.Failure, Title: "T", Summary: "S", Text: "X"}
	if err := newClient(t, srv).CreateCheckRun(context.Background(), testInstallID, acme, run); err != nil {
		t.Fatal(err)
	}
	runs := fake.runs()
	if len(runs) != 1 {
		t.Fatalf("check runs = %d", len(runs))
	}
	b := runs[0]
	if b["name"] != "zentri/merge-check" || b["head_sha"] != testHeadSHA || b["status"] != "completed" || b["conclusion"] != "failure" {
		t.Fatalf("body = %v", b)
	}
	if _, err := time.Parse(time.RFC3339, b["completed_at"].(string)); err != nil {
		t.Fatalf("completed_at: %v", err)
	}
	out := b["output"].(map[string]any)
	if out["title"] != "T" || out["summary"] != "S" || out["text"] != "X" {
		t.Fatalf("output = %v", out)
	}
}

func TestGitHubErrorsHoldNoBodyOrToken(t *testing.T) {
	fake, srv := newFakeGitHub(t)
	fake.filesError = http.StatusBadGateway
	_, err := newClient(t, srv).PullRequestFiles(context.Background(), testInstallID, acme, 7)
	if err == nil {
		t.Fatal("err = nil")
	}
	msg := err.Error()
	if !strings.Contains(msg, "status 502") || !strings.Contains(msg, "ABCD:1234") {
		t.Fatalf("err = %q, want the status and request ID", msg)
	}
	if strings.Contains(msg, "LEAKY-BODY") || strings.Contains(msg, "ghs_") {
		t.Fatalf("err = %q holds the body or the token", msg)
	}
}

func TestTokenRequestRefused(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"message":"Bad credentials"}`, http.StatusUnauthorized)
	}))
	defer srv.Close()
	_, err := newClient(t, srv).PullRequestFiles(context.Background(), testInstallID, acme, 7)
	if err == nil || !strings.Contains(err.Error(), "installation token") || !strings.Contains(err.Error(), "status 401") {
		t.Fatalf("err = %v", err)
	}
}

func TestUnusableTokenRefused(t *testing.T) {
	for name, token := range map[string]string{"empty": "", "space": "ghs_a b", "newline": "ghs_a\nb"} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusCreated)
				_ = json.NewEncoder(w).Encode(map[string]any{"token": token, "expires_at": time.Now().Add(time.Hour)})
			}))
			defer srv.Close()
			_, err := newClient(t, srv).PullRequestFiles(context.Background(), testInstallID, acme, 7)
			if err == nil || !strings.Contains(err.Error(), "no usable token") {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

func TestGitHubRedirectNotFollowed(t *testing.T) {
	var leaked sync.Mutex
	hits := 0
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		leaked.Lock()
		hits++
		leaked.Unlock()
	}))
	defer other.Close()
	_, srv := newFakeGitHub(t)
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/access_tokens") {
			srv.Config.Handler.ServeHTTP(w, r)
			return
		}
		http.Redirect(w, r, other.URL+r.URL.Path, http.StatusFound)
	}))
	defer redirect.Close()
	_, err := newClient(t, redirect).PullRequestFiles(context.Background(), testInstallID, acme, 7)
	if err == nil || !strings.Contains(err.Error(), "status 302") {
		t.Fatalf("err = %v, want status 302", err)
	}
	leaked.Lock()
	defer leaked.Unlock()
	if hits != 0 {
		t.Fatalf("redirect target got %d requests", hits)
	}
}
