// SPDX-License-Identifier: Apache-2.0

package launcher

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// testToken looks like a session token, so tokenPattern matches it.
const testToken = "zt_s_0123456789abcdefghij"

type osEnv struct {
	o      *OpenShell
	fake   string // the fake openshell's directory
	repo   string
	root   string
	token  string // host token file
	stderr *bytes.Buffer
}

// setupOpenShell configures NewOpenShell through the environment, with the
// test binary as the openshell CLI.
func setupOpenShell(t *testing.T) osEnv {
	t.Helper()
	isolateGit(t)
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	e := osEnv{fake: t.TempDir(), repo: newRepo(t), root: filepath.Join(t.TempDir(), "worktrees"), stderr: &bytes.Buffer{}}
	e.token = filepath.Join(t.TempDir(), "session.token")
	if err := os.WriteFile(e.token, []byte(testToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ZENTRI_FAKE_OPENSHELL", e.fake)
	t.Setenv("ZENTRI_OPENSHELL", bin)
	t.Setenv("ZENTRI_WORKTREE_ROOT", e.root)
	t.Setenv("ZENTRI_OPENSHELL_PROVIDERS", "")
	e.o = NewOpenShell()
	e.o.Stderr = e.stderr
	return e
}

func (e osEnv) spec() Spec {
	return Spec{
		SessionID:    sessionID,
		Slug:         "ENG-7 Fix login",
		RepoDir:      filepath.Join(e.repo, "sub"),
		AgentCommand: []string{"/opt/stub/" + StubAgent, "--fast"},
		Prompt:       "Fix the login page.\nKeep it short.",
		Env: map[string]string{
			"ZENTRI_SERVER":             "http://127.0.0.1:18085",
			"ZENTRI_PROJECT_ID":         "11111111-2222-3333-4444-555555555555",
			"ZENTRI_SESSION_ID":         sessionID,
			"ZENTRI_SESSION_TOKEN_FILE": e.token,
		},
		TokenFile: e.token,
	}
}

func (e osEnv) calls(t *testing.T) []fakeCall {
	t.Helper()
	f, err := os.Open(filepath.Join(e.fake, "log.jsonl"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var calls []fakeCall
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var c fakeCall
		if err := json.Unmarshal(sc.Bytes(), &c); err != nil {
			t.Fatal(err)
		}
		calls = append(calls, c)
	}
	return calls
}

// subcommands returns "version" or the sandbox subcommand of each call.
func subcommands(calls []fakeCall) []string {
	var subs []string
	for _, c := range calls {
		if c.Args[0] == "sandbox" {
			subs = append(subs, c.Args[1])
		} else {
			subs = append(subs, "version")
		}
	}
	return subs
}

func (e osEnv) sandboxFile(p string) string {
	return filepath.Join(e.fake, "fs", filepath.FromSlash(p))
}

func (e osEnv) setPhase(t *testing.T, name, phase string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(e.fake, "sandboxes"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.fake, "sandboxes", name), []byte(phase), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (e osEnv) sandboxExists(name string) bool {
	_, err := os.Stat(filepath.Join(e.fake, "sandboxes", name))
	return err == nil
}

func (e osEnv) fail(t *testing.T, sub, msg string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(e.fake, "fail-"+sub), []byte(msg), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (e osEnv) launch(t *testing.T) Handle {
	t.Helper()
	h, err := e.o.Launch(context.Background(), e.spec())
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	return h
}

func TestOpenShellLaunch(t *testing.T) {
	e := setupOpenShell(t)
	gitT(t, e.repo, "remote", "add", "origin", "https://bot:hunter2@Git.Example.com:8443/acme/my-repo.git/")
	t.Setenv("ZENTRI_OPENSHELL_PROVIDERS", " anthropic, ,github ")
	e.o = NewOpenShell()
	e.o.Stderr = e.stderr
	s := e.spec()
	s.EditsFailOpen = true

	h, err := e.o.Launch(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	leaf := "eng-7-fix-login-" + shortID
	want := Handle{
		Launcher: "openshell",
		Name:     "zentri-" + shortID,
		Worktree: filepath.Join(e.root, "my-repo", leaf),
		Branch:   "zentri/" + leaf,
		Base:     "main",
		Workdir:  "/sandbox/my-repo",
	}
	if h != want {
		t.Fatalf("handle = %+v, want %+v", h, want)
	}
	if got := gitT(t, h.Worktree, "rev-parse", "--abbrev-ref", "HEAD"); got != h.Branch {
		t.Fatalf("worktree is on %q, want %q", got, h.Branch)
	}

	calls := e.calls(t)
	if got, want := subcommands(calls), []string{"version", "get", "create", "upload", "upload", "upload", "upload"}; !slices.Equal(got, want) {
		t.Fatalf("calls = %v, want %v", got, want)
	}
	if got, want := calls[1].Args, []string{"sandbox", "get", h.Name, "--output", "json"}; !slices.Equal(got, want) {
		t.Fatalf("get = %q, want %q", got, want)
	}
	create := calls[2].Args
	policy := create[slices.Index(create, "--policy")+1]
	wantCreate := []string{
		"sandbox", "create", "--name", h.Name, "--from", "zentri-agent-stub:dev", "--policy", policy,
		"--detach", "--no-tty", "--no-auto-providers", "--provider", "anthropic", "--provider", "github",
		"--env", "ZENTRI_EDITS_FAIL_OPEN=true",
		"--env", "ZENTRI_PROJECT_ID=11111111-2222-3333-4444-555555555555",
		"--env", "ZENTRI_SERVER=http://host.openshell.internal:18085",
		"--env", "ZENTRI_SESSION_ID=" + sessionID,
		"--env", "ZENTRI_SESSION_TOKEN_FILE=/var/lib/zentri/session.token",
		"--env", "ZENTRI_WORKTREE=/sandbox/my-repo",
		"--", "/usr/local/bin/zentri", "sandbox", "run", "--session", sessionID, "--", StubAgent, "--fast",
	}
	if !slices.Equal(create, wantCreate) {
		t.Fatalf("create =\n%q\nwant\n%q", create, wantCreate)
	}
	var dests []string
	for _, c := range calls[3:] {
		if c.Args[2] != "--no-git-ignore" || c.Args[3] != h.Name {
			t.Fatalf("upload = %q", c.Args)
		}
		dests = append(dests, c.Args[5])
	}
	if want := []string{SandboxRepoBundle, SandboxPrompt, SandboxTokenFile, SandboxReady}; !slices.Equal(dests, want) {
		t.Fatalf("uploads go to %q, want %q", dests, want)
	}
	if calls[5].Args[4] != e.token {
		t.Fatalf("token upload reads %q, want the token file %q", calls[5].Args[4], e.token)
	}

	// The token reaches the sandbox only as the file.
	for _, c := range calls {
		for _, a := range slices.Concat(c.Args, c.Env) {
			if strings.Contains(a, testToken) || strings.Contains(a, "Fix the login page") || strings.Contains(a, "hunter2") {
				t.Fatalf("call %q carries a secret or the prompt in %q", c.Args, a)
			}
		}
	}
	tok := e.sandboxFile(SandboxTokenFile)
	if b, err := os.ReadFile(tok); err != nil || string(b) != testToken+"\n" {
		t.Fatalf("sandbox token file = %q, %v", b, err)
	}
	if fi, _ := os.Stat(tok); fi.Mode().Perm() != 0o600 {
		t.Fatalf("sandbox token file mode = %v, want 0600", fi.Mode().Perm())
	}
	if b, _ := os.ReadFile(e.sandboxFile(SandboxPrompt)); string(b) != s.Prompt {
		t.Fatalf("sandbox prompt = %q, want %q", b, s.Prompt)
	}
	if b, err := os.ReadFile(e.sandboxFile(SandboxReady)); err != nil || len(b) != 0 {
		t.Fatalf("ready marker = %q, %v", b, err)
	}
	if heads := gitT(t, e.repo, "bundle", "list-heads", e.sandboxFile(SandboxRepoBundle)); !strings.HasSuffix(heads, " refs/heads/"+h.Branch) || strings.Count(heads, "\n") != 0 {
		t.Fatalf("repo bundle heads = %q, want only %s", heads, h.Branch)
	}

	p, err := os.ReadFile(filepath.Join(e.fake, "policy.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`host: "host.openshell.internal"`, "port: 18085", `host: "git.example.com"`, "port: 8443", `path: "/acme/my-repo.git/info/refs*"`} {
		if !strings.Contains(string(p), want) {
			t.Errorf("policy lacks %q:\n%s", want, p)
		}
	}
	if strings.Contains(string(p), "hunter2") || strings.Contains(string(p), "@COORDINATOR") {
		t.Errorf("policy is not rendered cleanly:\n%s", p)
	}
	if _, err := os.Stat(policy); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Launch left its staging directory behind: %v", err)
	}
}

func TestOpenShellLaunchWithoutPromptOrGitRemote(t *testing.T) {
	e := setupOpenShell(t)
	gitT(t, e.repo, "remote", "add", "origin", "git@github.com:acme/my-repo.git")
	s := e.spec()
	s.Prompt = ""
	s.Env["ZENTRI_SERVER"] = "https://zentri.example.com"
	h, err := e.o.Launch(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	calls := e.calls(t)
	var dests []string
	for _, c := range calls {
		if c.Args[0] == "sandbox" && c.Args[1] == "upload" {
			dests = append(dests, c.Args[5])
		}
	}
	if want := []string{SandboxRepoBundle, SandboxTokenFile, SandboxReady}; !slices.Equal(dests, want) {
		t.Fatalf("uploads go to %q, want %q", dests, want)
	}
	if !slices.Contains(calls[2].Args, "ZENTRI_SERVER=https://zentri.example.com") || !slices.Contains(calls[2].Args, "ZENTRI_EDITS_FAIL_OPEN=false") {
		t.Fatalf("create = %q", calls[2].Args)
	}
	p, _ := os.ReadFile(filepath.Join(e.fake, "policy.yaml"))
	if !strings.Contains(string(p), `host: "zentri.example.com"`) || !strings.Contains(string(p), "port: 443") || strings.Contains(string(p), "git_remote") {
		t.Fatalf("policy:\n%s", p)
	}
	if h.Workdir != "/sandbox/my-repo" {
		t.Fatalf("workdir = %q", h.Workdir)
	}
}

func TestOpenShellLaunchPassesTheGitIdentity(t *testing.T) {
	e := setupOpenShell(t)
	gitT(t, e.repo, "config", "user.name", "Ada Lovelace")
	gitT(t, e.repo, "config", "user.email", "ada@example.com")
	s := e.spec()
	s.Env["GIT_COMMITTER_EMAIL"] = "bot@example.com"
	if _, err := e.o.Launch(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	create := e.calls(t)[2].Args
	for _, want := range []string{
		"GIT_AUTHOR_NAME=Ada Lovelace", "GIT_AUTHOR_EMAIL=ada@example.com",
		"GIT_COMMITTER_NAME=Ada Lovelace", "GIT_COMMITTER_EMAIL=bot@example.com",
	} {
		if i := slices.Index(create, want); i < 1 || create[i-1] != "--env" {
			t.Errorf("create lacks --env %q:\n%q", want, create)
		}
	}
	if slices.Contains(create, "GIT_COMMITTER_EMAIL=ada@example.com") {
		t.Errorf("the repository's user.email replaced the spec's GIT_COMMITTER_EMAIL:\n%q", create)
	}
}

func TestSessionNameAndBranch(t *testing.T) {
	if got := SessionName(sessionID); got != "zentri-"+shortID {
		t.Fatalf("SessionName = %q", got)
	}
	for branch, want := range map[string]bool{
		"zentri/fix-login-" + shortID:        true,
		"zentri/" + shortID:                  false,
		"zentri/fix-login-0000bb01":          false,
		"main":                               false,
		"zentri/fix-login-" + shortID + "/x": false,
	} {
		if got := IsSessionBranch(branch, sessionID); got != want {
			t.Errorf("IsSessionBranch(%q) = %v, want %v", branch, got, want)
		}
	}
}

func TestNewSessionArgs(t *testing.T) {
	got := NewSessionArgs("zentri-"+shortID, "/sandbox/a#b", map[string]string{"B": "2", "A": "1 2"}, []string{"claude"})
	want := []string{"new-session", "-d", "-s", "zentri-" + shortID, "-c", "/sandbox/a##b", "-e", "A=1 2", "-e", "B=2",
		"--", "/usr/bin/env", "--", "claude"}
	if !slices.Equal(got, want) {
		t.Fatalf("NewSessionArgs =\n%q\nwant\n%q", got, want)
	}
}

func TestOpenShellLaunchRefusesOldOpenShell(t *testing.T) {
	for _, v := range []string{"openshell 0.1.9", "openshell 0.1.10-rc.1", "openshell v0.0.99", "openshell dev", ""} {
		t.Run(v, func(t *testing.T) {
			e := setupOpenShell(t)
			if err := os.WriteFile(filepath.Join(e.fake, "version"), []byte(v), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := e.o.Launch(context.Background(), e.spec())
			if err == nil {
				t.Fatal("Launch accepted an old openshell")
			}
			if got := subcommands(e.calls(t)); !slices.Equal(got, []string{"version"}) {
				t.Fatalf("calls = %v, want only the version check", got)
			}
			if _, err := os.Stat(e.root); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("Launch made a worktree root: %v", err)
			}
		})
	}
}

func TestVersionAtLeast(t *testing.T) {
	for _, tc := range []struct {
		v    string
		want bool
	}{
		{"0.1.10", true}, {"v0.1.10", true}, {"0.1.11", true}, {"0.2.0", true}, {"1.0.0-rc.1", true},
		{"0.1.10+build.5", true}, {"0.1.9", false}, {"0.1.10-dev", false}, {"0.0.100", false},
	} {
		got, err := versionAtLeast(tc.v, OpenShellMinVersion)
		if err != nil || got != tc.want {
			t.Errorf("versionAtLeast(%q) = %v, %v; want %v", tc.v, got, err, tc.want)
		}
	}
	if _, err := versionAtLeast("0.1", OpenShellMinVersion); err == nil {
		t.Error("versionAtLeast accepted 0.1")
	}
}

func TestOpenShellLaunchRefusesTakenName(t *testing.T) {
	e := setupOpenShell(t)
	e.setPhase(t, "zentri-"+shortID, "Completed")
	if _, err := e.o.Launch(context.Background(), e.spec()); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("Launch = %v, want the name taken", err)
	}
	if !e.sandboxExists("zentri-" + shortID) {
		t.Fatal("Launch deleted a sandbox that it did not create")
	}
	if got := zentriBranches(t, e.repo); got != "" {
		t.Fatalf("Launch left branches %q", got)
	}
}

func TestOpenShellLaunchRollsBack(t *testing.T) {
	for _, sub := range []string{"create", "upload"} {
		t.Run(sub, func(t *testing.T) {
			e := setupOpenShell(t)
			e.fail(t, sub, "Error: × boom\n")
			_, err := e.o.Launch(context.Background(), e.spec())
			if err == nil || !strings.Contains(err.Error(), "boom") {
				t.Fatalf("Launch = %v, want the %s failure", err, sub)
			}
			subs := subcommands(e.calls(t))
			if subs[len(subs)-1] != "delete" {
				t.Fatalf("calls = %v, want a delete last", subs)
			}
			if e.sandboxExists("zentri-" + shortID) {
				t.Fatal("Launch left the sandbox")
			}
			if got := zentriBranches(t, e.repo); got != "" {
				t.Fatalf("Launch left branches %q", got)
			}
			if entries, _ := os.ReadDir(filepath.Join(e.root, "my-repo")); len(entries) != 0 {
				t.Fatalf("Launch left worktrees %v", entries)
			}
		})
	}
}

func TestOpenShellLaunchRejectsSpec(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(*Spec)
		want error
	}{
		"sidecar": {func(s *Spec) { s.Sidecar = []string{"zentri", "heartbeat"} }, ErrInvalidSpec},
		"prepare": {func(s *Spec) {
			s.Prepare = func(context.Context, string) (map[string]string, []string, error) { return nil, nil, nil }
		}, ErrInvalidSpec},
		"relative token":  {func(s *Spec) { s.TokenFile = "session.token" }, ErrInvalidSpec},
		"unknown agent":   {func(s *Spec) { s.AgentCommand = []string{"aider"} }, ErrInvalidSpec},
		"token in env":    {func(s *Spec) { s.Env["EXTRA"] = testToken }, ErrTokenInSpec},
		"token in arg":    {func(s *Spec) { s.AgentCommand = append(s.AgentCommand, testToken) }, ErrTokenInSpec},
		"newline in env":  {func(s *Spec) { s.Env["EXTRA"] = "a\nb" }, ErrInvalidSpec},
		"long env":        {func(s *Spec) { s.Env["EXTRA"] = strings.Repeat("a", maxEnvValue+1) }, ErrInvalidSpec},
		"long arg":        {func(s *Spec) { s.AgentCommand = append(s.AgentCommand, strings.Repeat("a", maxCommandArg+1)) }, ErrInvalidSpec},
		"no server":       {func(s *Spec) { delete(s.Env, "ZENTRI_SERVER") }, ErrInvalidSpec},
		"server userinfo": {func(s *Spec) { s.Env["ZENTRI_SERVER"] = "http://me:pw@127.0.0.1:1" }, ErrInvalidSpec},
		"server scheme":   {func(s *Spec) { s.Env["ZENTRI_SERVER"] = "ftp://127.0.0.1" }, ErrInvalidSpec},
	} {
		t.Run(name, func(t *testing.T) {
			e := setupOpenShell(t)
			s := e.spec()
			tc.edit(&s)
			_, err := e.o.Launch(context.Background(), s)
			if !errors.Is(err, tc.want) {
				t.Fatalf("Launch = %v, want %v", err, tc.want)
			}
			if strings.Contains(err.Error(), testToken) || strings.Contains(err.Error(), "pw@") {
				t.Fatalf("error echoes a secret: %v", err)
			}
			for _, c := range e.calls(t) {
				if c.Args[0] == "sandbox" && c.Args[1] == "create" {
					t.Fatalf("Launch created a sandbox for a bad spec")
				}
			}
			if got := zentriBranches(t, e.repo); got != "" {
				t.Fatalf("Launch left branches %q", got)
			}
		})
	}
}

func TestOpenShellRejectsBadProvider(t *testing.T) {
	e := setupOpenShell(t)
	e.o.Providers = []string{"--policy=evil"}
	if _, err := e.o.Launch(context.Background(), e.spec()); !errors.Is(err, ErrInvalidSpec) {
		t.Fatalf("Launch = %v, want ErrInvalidSpec", err)
	}
	if calls := e.calls(t); len(calls) != 0 {
		t.Fatalf("Launch ran openshell: %v", subcommands(calls))
	}
}

func TestSandboxServer(t *testing.T) {
	for _, tc := range []struct {
		in, url, host string
		port          int
	}{
		{"http://127.0.0.1:8080", "http://host.openshell.internal:8080", SandboxHostAlias, 8080},
		{"http://localhost", "http://host.openshell.internal:80", SandboxHostAlias, 80},
		{"http://[::1]:9/base", "http://host.openshell.internal:9/base", SandboxHostAlias, 9},
		{"https://Zentri.Example.com", "https://Zentri.Example.com", "zentri.example.com", 443},
		{"http://10.0.0.5:8080", "http://10.0.0.5:8080", "10.0.0.5", 8080},
	} {
		url, hp, err := sandboxServer(tc.in)
		if err != nil || url != tc.url || hp != (hostPort{tc.host, tc.port}) {
			t.Errorf("sandboxServer(%q) = %q, %+v, %v; want %q, %s:%d", tc.in, url, hp, err, tc.url, tc.host, tc.port)
		}
	}
}

func TestSandboxKit(t *testing.T) {
	for argv0, want := range map[string]string{
		"claude": "claude-code", "/usr/local/bin/claude": "claude-code", "codex": "codex", "opencode": "opencode", StubAgent: "stub",
	} {
		if got, err := SandboxKit(argv0); err != nil || got != want {
			t.Errorf("SandboxKit(%q) = %q, %v; want %q", argv0, got, err, want)
		}
	}
	if _, err := SandboxKit(testToken); !errors.Is(err, ErrInvalidSpec) || strings.Contains(err.Error(), testToken) {
		t.Errorf("SandboxKit(token) = %v", err)
	}
}

func TestImageTag(t *testing.T) {
	for in, want := range map[string]string{
		"v0.4.0": "v0.4.0", "v0.4.0-3-gabc123-dirty": "v0.4.0-3-gabc123-dirty", "dev": "dev", "": "dev", "1.0+meta": "1.0-meta", ".x": "x",
	} {
		if got := ImageTag(in); got != want {
			t.Errorf("ImageTag(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestOpenShellAlive(t *testing.T) {
	e := setupOpenShell(t)
	h := e.launch(t)
	for phase, want := range map[string]bool{"Provisioning": true, "Starting": true, "Ready": true, "Completed": false, "Error": false, "Stopped": false} {
		e.setPhase(t, h.Name, phase)
		if got, err := e.o.Alive(context.Background(), h); err != nil || got != want {
			t.Errorf("Alive in %s = %v, %v; want %v", phase, got, err, want)
		}
	}
	if err := os.Remove(filepath.Join(e.fake, "sandboxes", h.Name)); err != nil {
		t.Fatal(err)
	}
	if got, err := e.o.Alive(context.Background(), h); err != nil || got {
		t.Errorf("Alive of a gone sandbox = %v, %v", got, err)
	}
	e.fail(t, "get", "Error: × connection refused\n")
	if _, err := e.o.Alive(context.Background(), h); err == nil || !strings.Contains(err.Error(), "connection refused") {
		t.Errorf("Alive with the gateway down = %v, want its error", err)
	}
}

// agentCommit makes the commit that the agent pushes home in the sandbox:
// it commits in the host worktree, bundles the branch into the fake's
// home.bundle and resets the worktree, so only Stop can bring it back.
func (e osEnv) agentCommit(t *testing.T, h Handle, file string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(h.Worktree, file), []byte("agent work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitT(t, h.Worktree, "add", file)
	gitT(t, h.Worktree, "-c", "user.name=Agent", "-c", "user.email=agent@example.com", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "agent")
	head := gitT(t, h.Worktree, "rev-parse", "HEAD")
	gitT(t, h.Worktree, "bundle", "create", "--quiet", filepath.Join(e.fake, "home.bundle"), "refs/heads/"+h.Branch)
	gitT(t, h.Worktree, "reset", "-q", "--hard", "HEAD~1")
	return head
}

func TestOpenShellStopBringsBranchHome(t *testing.T) {
	e := setupOpenShell(t)
	h := e.launch(t)
	head := e.agentCommit(t, h, "agent.txt")
	before := len(e.calls(t))

	if err := e.o.Stop(context.Background(), h); err != nil {
		t.Fatal(err)
	}
	calls := e.calls(t)[before:]
	if got, want := subcommands(calls), []string{"get", "exec", "download", "delete"}; !slices.Equal(got, want) {
		t.Fatalf("calls = %v, want %v", got, want)
	}
	wantExec := []string{"sandbox", "exec", h.Name, "--no-tty", "--no-login-shell", "--",
		"/usr/bin/git", "-C", "/sandbox/my-repo", "bundle", "create", "--quiet", SandboxHomeBundle, "refs/heads/" + h.Branch}
	if !slices.Equal(calls[1].Args, wantExec) {
		t.Fatalf("exec = %q, want %q", calls[1].Args, wantExec)
	}
	if got := calls[2].Args[:4]; !slices.Equal(got, []string{"sandbox", "download", h.Name, SandboxHomeBundle}) {
		t.Fatalf("download = %q", calls[2].Args)
	}
	if got := gitT(t, h.Worktree, "rev-parse", "HEAD"); got != head {
		t.Fatalf("host branch is at %s, want the agent's %s", got, head)
	}
	if e.sandboxExists(h.Name) {
		t.Fatal("Stop kept the sandbox")
	}
	if _, err := os.Stat(calls[2].Args[4]); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Stop left the downloaded bundle: %v", err)
	}
}

func TestOpenShellStopAfterAgentExit(t *testing.T) {
	e := setupOpenShell(t)
	h := e.launch(t)
	head := e.agentCommit(t, h, "agent.txt")
	// zentri sandbox run left the bundle when the agent exited.
	if err := copyFile(filepath.Join(e.fake, "home.bundle"), e.sandboxFile(SandboxHomeBundle)); err != nil {
		t.Fatal(err)
	}
	e.setPhase(t, h.Name, "Completed")
	before := len(e.calls(t))
	if err := e.o.Stop(context.Background(), h); err != nil {
		t.Fatal(err)
	}
	if got, want := subcommands(e.calls(t)[before:]), []string{"get", "download", "delete"}; !slices.Equal(got, want) {
		t.Fatalf("calls = %v, want %v", got, want)
	}
	if got := gitT(t, h.Worktree, "rev-parse", "HEAD"); got != head {
		t.Fatalf("host branch is at %s, want %s", got, head)
	}
}

func TestOpenShellStopKeepsSandboxWhenBringingHomeFails(t *testing.T) {
	for name, setup := range map[string]func(t *testing.T, e osEnv, h Handle){
		"no bundle": func(t *testing.T, e osEnv, h Handle) { e.setPhase(t, h.Name, "Error") },
		"diverged": func(t *testing.T, e osEnv, h Handle) {
			e.agentCommit(t, h, "agent.txt")
			// The host branch moved on since Launch.
			if err := os.WriteFile(filepath.Join(h.Worktree, "host.txt"), []byte("host\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			gitT(t, h.Worktree, "add", "host.txt")
			gitT(t, h.Worktree, "-c", "user.name=Me", "-c", "user.email=me@example.com", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "host")
		},
		"exec fails": func(t *testing.T, e osEnv, h Handle) { e.fail(t, "exec", "Error: × exec broke\n") },
	} {
		t.Run(name, func(t *testing.T) {
			e := setupOpenShell(t)
			h := e.launch(t)
			setup(t, e, h)
			hostHead := gitT(t, h.Worktree, "rev-parse", "HEAD")
			err := e.o.Stop(context.Background(), h)
			if err == nil || !strings.Contains(err.Error(), "openshell sandbox delete "+h.Name) {
				t.Fatalf("Stop = %v, want it to keep the sandbox", err)
			}
			if !e.sandboxExists(h.Name) {
				t.Fatal("Stop deleted the sandbox although its work is not home")
			}
			if got := gitT(t, h.Worktree, "rev-parse", "HEAD"); got != hostHead {
				t.Fatalf("Stop moved the host branch to %s", got)
			}
		})
	}
}

func TestOpenShellStopOfGoneSandbox(t *testing.T) {
	e := setupOpenShell(t)
	h := e.launch(t)
	if err := os.Remove(filepath.Join(e.fake, "sandboxes", h.Name)); err != nil {
		t.Fatal(err)
	}
	if err := e.o.Stop(context.Background(), h); err != nil {
		t.Fatalf("Stop of a gone sandbox = %v", err)
	}
	if !strings.Contains(e.stderr.String(), "is gone") {
		t.Fatalf("stderr = %q, want a note", e.stderr)
	}
}

func TestOpenShellUpload(t *testing.T) {
	e := setupOpenShell(t)
	h := e.launch(t)
	src := filepath.Join(t.TempDir(), "spec.pdf")
	if err := os.WriteFile(src, []byte("%PDF"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := e.o.Upload(context.Background(), h, src, "spec.pdf")
	if err != nil || got != "/sandbox/my-repo/.zentri/uploads/spec.pdf" {
		t.Fatalf("Upload = %q, %v", got, err)
	}
	if b, _ := os.ReadFile(e.sandboxFile(got)); string(b) != "%PDF" {
		t.Fatalf("sandbox has %q", b)
	}
	for _, bad := range []string{"", ".", "..", "a/b", `a\b`} {
		if _, err := e.o.Upload(context.Background(), h, src, bad); !errors.Is(err, ErrInvalidSpec) {
			t.Errorf("Upload(%q) = %v, want ErrInvalidSpec", bad, err)
		}
	}
}

func TestOpenShellAttach(t *testing.T) {
	e := setupOpenShell(t)
	h := e.launch(t)
	var out bytes.Buffer
	e.o.Stdin, e.o.Stdout = strings.NewReader("keys"), &out
	if err := e.o.Attach(context.Background(), h); err != nil {
		t.Fatal(err)
	}
	calls := e.calls(t)
	want := []string{"sandbox", "exec", h.Name, "--tty", "--no-login-shell", "--", "/usr/bin/tmux", "attach-session", "-t", "=" + h.Name}
	if got := calls[len(calls)-1].Args; !slices.Equal(got, want) {
		t.Fatalf("attach = %q, want %q", got, want)
	}
	if out.String() != "keys" {
		t.Fatalf("attach did not wire stdio: %q", out.String())
	}
}

func TestOpenShellRejectsForeignHandles(t *testing.T) {
	e := setupOpenShell(t)
	good := Handle{Launcher: "openshell", Name: "zentri-" + shortID, Worktree: "/w/my-repo/x-" + shortID, Branch: "zentri/x-" + shortID, Workdir: "/sandbox/my-repo"}
	for name, edit := range map[string]func(*Handle){
		"local-dev":     func(h *Handle) { h.Launcher = "local-dev" },
		"name":          func(h *Handle) { h.Name = "prod-db" },
		"workdir":       func(h *Handle) { h.Workdir = "/etc" },
		"workdir dots":  func(h *Handle) { h.Workdir = "/sandbox/.." },
		"no workdir":    func(h *Handle) { h.Workdir = "" },
		"branch":        func(h *Handle) { h.Branch = "main" },
		"relative tree": func(h *Handle) { h.Worktree = "w" },
	} {
		h := good
		edit(&h)
		ctx := context.Background()
		_, aerr := e.o.Alive(ctx, h)
		_, uerr := e.o.Upload(ctx, h, "/dev/null", "x")
		_, cerr := e.o.Uncommitted(ctx, h)
		for op, err := range map[string]error{"Alive": aerr, "Stop": e.o.Stop(ctx, h), "Attach": e.o.Attach(ctx, h), "Upload": uerr, "Uncommitted": cerr} {
			if err == nil || !strings.Contains(err.Error(), "not an openshell handle") {
				t.Errorf("%s with %s = %v", op, name, err)
			}
		}
	}
	if calls := e.calls(t); len(calls) != 0 {
		t.Fatalf("foreign handles ran openshell: %v", subcommands(calls))
	}
	if err := checkOpenShellHandle(good); err != nil {
		t.Fatalf("good handle: %v", err)
	}
}

func TestOpenShellNameAndWarning(t *testing.T) {
	o := &OpenShell{ImageTag: "v1.2.3"}
	if o.Name() != "openshell" || o.Warning() != "" {
		t.Fatalf("Name, Warning = %q, %q", o.Name(), o.Warning())
	}
	if got := o.Image("codex"); got != "zentri-agent-codex:v1.2.3" {
		t.Fatalf("Image = %q", got)
	}
}
