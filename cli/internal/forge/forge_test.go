// SPDX-License-Identifier: Apache-2.0

package forge

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

const testToken = "ghp_TESTONLY0000000000000000000000000000"

func noGh(string) (string, error) { return "", exec.ErrNotFound }

func env(vars map[string]string, lookPath func(string) (string, error)) Env {
	return Env{Getenv: func(k string) string { return vars[k] }, LookPath: lookPath}
}

func TestForFindsTheGitHubRepository(t *testing.T) {
	for _, remote := range []string{
		"https://github.com/acme/app.git",
		"https://github.com/acme/app",
		"https://github.com/acme/app/",
		"https://user:secret@github.com/acme/app.git",
		"ssh://git@github.com/acme/app.git",
		"ssh://git@ssh.github.com:443/acme/app.git",
		"git@github.com:acme/app.git",
		"git@GitHub.com:acme/app",
		"github.com:acme/app.git",
	} {
		f, err := For(remote, env(nil, noGh))
		if err != nil {
			t.Fatalf("For(%q): %v", remote, err)
		}
		if got := f.Repo(); got != "acme/app on GitHub" {
			t.Fatalf("For(%q).Repo() = %q", remote, got)
		}
	}
}

func TestForRefusesARemoteNoForgeServes(t *testing.T) {
	for remote, where := range map[string]string{
		"https://gitlab.com/acme/app.git":          "gitlab.com",
		"https://x:hunter2@gitlab.com/acme/app":    "gitlab.com",
		"git@gitlab.com:acme/app.git":              "gitlab.com",
		"https://github.com.evil.example/acme/app": "github.com.evil.example",
		"https://evil.example/github.com/acme/app": "evil.example",
		"https://github.com/acme":                  "github.com",
		"https://github.com/acme/app/extra":        "github.com",
		"https://github.com/-acme/app":             "github.com",
		"https://github.com/acme/..":               "github.com",
		"/srv/git/app.git":                         "a local path",
		"./app":                                    "a local path",
		"file:///srv/git/app.git":                  "a local path",
	} {
		_, err := For(remote, env(nil, noGh))
		if !errors.Is(err, ErrUnknown) || !strings.HasSuffix(err.Error(), "the remote is at "+where) {
			t.Fatalf("For(%q) = %v, want ErrUnknown at %s", remote, err, where)
		}
		if strings.Contains(err.Error(), "hunter2") {
			t.Fatalf("For(%q) printed the remote's password: %v", remote, err)
		}
	}
}

// gitHubAPIStub serves the two REST calls that Open makes and records them.
type gitHubAPIStub struct {
	t      *testing.T
	mu     sync.Mutex
	calls  []string
	bodies []map[string]string
	status int    // what POST answers; 0 means 201
	reply  string // what POST answers with
}

func (s *gitHubAPIStub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, r.Method+" "+r.URL.Path)
	for k, want := range map[string]string{
		"Authorization":        "Bearer " + testToken,
		"Accept":               "application/vnd.github+json",
		"X-Github-Api-Version": "2022-11-28",
	} {
		if got := r.Header.Get(k); got != want {
			s.t.Errorf("%s %s: %s = %q, want %q", r.Method, r.URL.Path, k, got, want)
		}
	}
	switch r.Method + " " + r.URL.Path {
	case "GET /repos/acme/app":
		_, _ = w.Write([]byte(`{"full_name":"acme/app","default_branch":"trunk"}`))
	case "POST /repos/acme/app/pulls":
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			s.t.Errorf("POST body: %v", err)
		}
		s.bodies = append(s.bodies, body)
		if s.status != 0 {
			w.WriteHeader(s.status)
			_, _ = w.Write([]byte(s.reply))
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"number":7,"html_url":"https://github.com/acme/app/pull/7"}`))
	default:
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"Not Found"}`))
	}
}

func apiForge(t *testing.T, vars map[string]string, lookPath func(string) (string, error)) (*GitHub, *gitHubAPIStub, *httptest.Server) {
	t.Helper()
	stub := &gitHubAPIStub{t: t}
	srv := httptest.NewServer(stub)
	t.Cleanup(srv.Close)
	f, err := For("git@github.com:acme/app.git", env(vars, lookPath))
	if err != nil {
		t.Fatal(err)
	}
	g := f.(*GitHub)
	g.api, g.http = srv.URL, srv.Client()
	return g, stub, srv
}

func TestOpenWithTheRESTAPI(t *testing.T) {
	for _, name := range []string{"GH_TOKEN", "GITHUB_TOKEN"} {
		t.Run(name, func(t *testing.T) {
			g, stub, _ := apiForge(t, map[string]string{name: testToken}, noGh)
			got, err := g.Open(context.Background(), PR{Head: "zentri/task-0000bb01", Base: "main", Title: "Fix login", Body: "Session 1."})
			if err != nil {
				t.Fatal(err)
			}
			if got != "https://github.com/acme/app/pull/7" {
				t.Fatalf("Open = %q", got)
			}
			want := map[string]string{"title": "Fix login", "head": "zentri/task-0000bb01", "base": "main", "body": "Session 1."}
			if !slices.Equal(stub.calls, []string{"POST /repos/acme/app/pulls"}) || len(stub.bodies) != 1 || !mapsEqual(stub.bodies[0], want) {
				t.Fatalf("calls = %q, bodies = %v", stub.calls, stub.bodies)
			}
		})
	}
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func TestOpenWithTheRESTAPIFindsTheDefaultBranch(t *testing.T) {
	g, stub, _ := apiForge(t, map[string]string{"GH_TOKEN": testToken}, noGh)
	if _, err := g.Open(context.Background(), PR{Head: "zentri/task", Title: "t", Body: "b"}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(stub.calls, []string{"GET /repos/acme/app", "POST /repos/acme/app/pulls"}) || stub.bodies[0]["base"] != "trunk" {
		t.Fatalf("calls = %q, bodies = %v", stub.calls, stub.bodies)
	}
}

func TestOpenWithTheRESTAPINeverPrintsTheToken(t *testing.T) {
	t.Run("an error answer that quotes it", func(t *testing.T) {
		g, stub, _ := apiForge(t, map[string]string{"GH_TOKEN": testToken}, noGh)
		stub.status = http.StatusUnprocessableEntity
		stub.reply = `{"message":"Validation Failed for ` + testToken + `","errors":[{"message":"A pull request already exists for acme:zentri/task."}]}`
		_, err := g.Open(context.Background(), PR{Head: "zentri/task", Base: "main", Title: "t", Body: "b"})
		if err == nil || !strings.Contains(err.Error(), "already exists") || !strings.Contains(err.Error(), "422") {
			t.Fatalf("err = %v", err)
		}
		if strings.Contains(err.Error(), testToken) {
			t.Fatalf("err holds the token: %v", err)
		}
	})
	t.Run("a server that is gone", func(t *testing.T) {
		g, _, srv := apiForge(t, map[string]string{"GH_TOKEN": testToken}, noGh)
		srv.Close()
		_, err := g.Open(context.Background(), PR{Head: "zentri/task", Base: "main", Title: "t", Body: "b"})
		if err == nil || strings.Contains(err.Error(), testToken) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("an answer that is not JSON", func(t *testing.T) {
		g, stub, _ := apiForge(t, map[string]string{"GH_TOKEN": testToken}, noGh)
		stub.status = http.StatusBadGateway
		stub.reply = "<html>" + testToken + "\x1b[2J</html>"
		_, err := g.Open(context.Background(), PR{Head: "zentri/task", Base: "main", Title: "t", Body: "b"})
		if err == nil || strings.Contains(err.Error(), testToken) || strings.Contains(err.Error(), "\x1b") {
			t.Fatalf("err = %q", err)
		}
	})
}

func TestOpenWithoutALogin(t *testing.T) {
	g, stub, _ := apiForge(t, nil, noGh)
	_, err := g.Open(context.Background(), PR{Head: "zentri/task", Title: "t", Body: "b"})
	if err == nil || !strings.Contains(err.Error(), "gh auth login") || !strings.Contains(err.Error(), "GH_TOKEN") {
		t.Fatalf("err = %v", err)
	}
	if len(stub.calls) != 0 {
		t.Fatalf("calls = %q", stub.calls)
	}
}

// fakeGh logs each call's argv, one argument per line and then "--", and
// the GH_PROMPT_DISABLED it got. auth status succeeds when logged-in
// exists, and pr create fails with fail's text when fail exists.
const fakeGh = `#!/bin/sh
dir=$(dirname "$0")
printf '%s\n' "$@" -- >>"$dir/gh.log"
echo "$GH_PROMPT_DISABLED" >"$dir/gh.prompt"
case "$1" in
auth) [ -f "$dir/logged-in" ] && exit 0; echo "You are not logged into any GitHub hosts." >&2; exit 1 ;;
pr) if [ -f "$dir/fail" ]; then cat "$dir/fail" >&2; exit 1; fi
    echo "Creating pull request for zentri/task into main in acme/app" >&2
    echo; echo "https://github.com/acme/app/pull/8" ;;
*) exit 2 ;;
esac
`

func installGh(t *testing.T, loggedIn bool) (dir string, lookPath func(string) (string, error)) {
	t.Helper()
	dir = t.TempDir()
	gh := filepath.Join(dir, "gh")
	if err := os.WriteFile(gh, []byte(fakeGh), 0o700); err != nil {
		t.Fatal(err)
	}
	if loggedIn {
		if err := os.WriteFile(filepath.Join(dir, "logged-in"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir, func(name string) (string, error) {
		if name != "gh" {
			return "", exec.ErrNotFound
		}
		return gh, nil
	}
}

// ghCalls returns the argv of each gh call.
func ghCalls(t *testing.T, dir string) [][]string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "gh.log"))
	if err != nil {
		t.Fatal(err)
	}
	var calls [][]string
	var cur []string
	for _, line := range strings.Split(strings.TrimSuffix(string(b), "\n"), "\n") {
		if line == "--" {
			calls, cur = append(calls, cur), nil
			continue
		}
		cur = append(cur, line)
	}
	return calls
}

func TestOpenWithGh(t *testing.T) {
	dir, lookPath := installGh(t, true)
	// gh wins over a token, and the token goes nowhere.
	g, stub, _ := apiForge(t, map[string]string{"GH_TOKEN": testToken}, lookPath)
	got, err := g.Open(context.Background(), PR{Head: "zentri/task", Base: "main", Title: "-n starts with a dash", Body: "Session 1."})
	if err != nil {
		t.Fatal(err)
	}
	if got != "https://github.com/acme/app/pull/8" {
		t.Fatalf("Open = %q", got)
	}
	want := [][]string{
		{"auth", "status", "--active", "--hostname", "github.com"},
		{"pr", "create", "--repo=acme/app", "--head=zentri/task", "--title=-n starts with a dash", "--body=Session 1.", "--base=main"},
	}
	if calls := ghCalls(t, dir); !slices.EqualFunc(calls, want, slices.Equal) {
		t.Fatalf("gh calls = %q, want %q", calls, want)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "gh.log")); strings.Contains(string(b), testToken) {
		t.Fatal("gh got the token in argv")
	}
	if got := strings.TrimSpace(string(mustRead(t, filepath.Join(dir, "gh.prompt")))); got != "1" {
		t.Fatalf("GH_PROMPT_DISABLED = %q", got)
	}
	if len(stub.calls) != 0 {
		t.Fatalf("zt called the REST API too: %q", stub.calls)
	}
}

func mustRead(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestOpenWithGhLeavesTheBaseToGh(t *testing.T) {
	dir, lookPath := installGh(t, true)
	g, _, _ := apiForge(t, nil, lookPath)
	if _, err := g.Open(context.Background(), PR{Head: "zentri/task", Title: "t", Body: "b"}); err != nil {
		t.Fatal(err)
	}
	if calls := ghCalls(t, dir); len(calls) != 2 || slices.ContainsFunc(calls[1], func(a string) bool { return strings.HasPrefix(a, "--base") }) {
		t.Fatalf("gh calls = %q", calls)
	}
}

func TestOpenWithGhFailing(t *testing.T) {
	dir, lookPath := installGh(t, true)
	if err := os.WriteFile(filepath.Join(dir, "fail"), []byte("a pull request for branch \"zentri/task\" into branch \"main\" already exists:\nhttps://github.com/acme/app/pull/3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	g, stub, _ := apiForge(t, map[string]string{"GH_TOKEN": testToken}, lookPath)
	_, err := g.Open(context.Background(), PR{Head: "zentri/task", Base: "main", Title: "t", Body: "b"})
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("err = %v", err)
	}
	if len(stub.calls) != 0 {
		t.Fatalf("zt fell back to the REST API after gh failed: %q", stub.calls)
	}
}

func TestOpenFallsBackToTheTokenWhenGhIsLoggedOut(t *testing.T) {
	dir, lookPath := installGh(t, false)
	g, stub, _ := apiForge(t, map[string]string{"GITHUB_TOKEN": testToken}, lookPath)
	if _, err := g.Open(context.Background(), PR{Head: "zentri/task", Base: "main", Title: "t", Body: "b"}); err != nil {
		t.Fatal(err)
	}
	if calls := ghCalls(t, dir); len(calls) != 1 || calls[0][0] != "auth" {
		t.Fatalf("gh calls = %q", calls)
	}
	if !slices.Equal(stub.calls, []string{"POST /repos/acme/app/pulls"}) {
		t.Fatalf("calls = %q", stub.calls)
	}
}
