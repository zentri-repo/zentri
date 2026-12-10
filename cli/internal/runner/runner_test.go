// SPDX-License-Identifier: Apache-2.0

package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"zentri.dev/zentri/adapters"
	"zentri.dev/zentri/cli/internal/client"
	"zentri.dev/zentri/pkg/launcher"
)

const (
	runnerID  = "11111111-2222-4333-8444-555555555555"
	sessionID = "0b6f3c1e-8d2a-4e5f-9a7b-1c2d3e4f5a6b"
	projectID = "22222222-3333-4444-8555-666666666666"
)

type finishCall struct {
	sid, outcome string
	branch       *string
	skills       string
}

// fakeAPI hands out the queued leases, one per LeaseRun, and records
// what the runner reports. When the queue is empty it cancels the run.
type fakeAPI struct {
	mu        sync.Mutex
	leases    []*client.Lease
	stop      context.CancelFunc
	providers [][]string
	beats     int
	beatErr   error
	finishes  []finishCall
	leaseErr  []error
}

func (f *fakeAPI) ReportProviders(_ context.Context, _ string, p []string) (client.Runner, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.providers = append(f.providers, p)
	return client.Runner{}, nil
}

func (f *fakeAPI) LeaseRun(ctx context.Context, _ string, _ time.Duration) (*client.Lease, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.leaseErr) > 0 {
		err := f.leaseErr[0]
		f.leaseErr = f.leaseErr[1:]
		return nil, err
	}
	if len(f.leases) == 0 {
		f.stop()
		return nil, ctx.Err()
	}
	l := f.leases[0]
	f.leases = f.leases[1:]
	return l, nil
}

func (f *fakeAPI) HeartbeatRun(_ context.Context, _, _ string, _ *string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.beats++
	return f.beatErr
}

func (f *fakeAPI) FinishRun(_ context.Context, _, sid, outcome string, branch *string, skills string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.finishes = append(f.finishes, finishCall{sid, outcome, branch, skills})
	return nil
}

// fakeSandbox makes a real worktree, and commits as the agent on Stop.
type fakeSandbox struct {
	t       *testing.T
	commits int // the agent's commits
	// edits are more agent commits, each writing its files (path to
	// content; "" deletes the path).
	edits    []map[string]string
	alive    int  // Alive says true this many times
	keepUp   bool // Alive always says true
	stopErr  error
	pushErr  error
	logErr   error
	launches []launcher.Spec
	provider string
	calls    []string
	token    string
}

func (s *fakeSandbox) Launch(ctx context.Context, spec launcher.Spec, provider string) (launcher.Handle, error) {
	s.calls = append(s.calls, "launch")
	s.launches = append(s.launches, spec)
	s.provider = provider
	b, err := os.ReadFile(spec.TokenFile)
	if err != nil {
		return launcher.Handle{}, err
	}
	s.token = string(b)
	branch := "zentri/run-" + sessionID[len(sessionID)-8:]
	wt := filepath.Join(s.t.TempDir(), "wt")
	run(s.t, spec.RepoDir, "worktree", "add", "-q", "-b", branch, wt)
	return launcher.Handle{Launcher: "openshell", Name: launcher.SessionName(spec.SessionID), Worktree: wt, Branch: branch}, nil
}

func (s *fakeSandbox) Alive(context.Context, launcher.Handle) (bool, error) {
	s.calls = append(s.calls, "alive")
	if s.keepUp {
		return true, nil
	}
	s.alive--
	return s.alive >= 0, nil
}

func (s *fakeSandbox) Stop(_ context.Context, h launcher.Handle) error {
	s.calls = append(s.calls, "stop")
	for i := range s.commits {
		run(s.t, h.Worktree, "commit", "-q", "--allow-empty", "-m", fmt.Sprint("agent ", i))
	}
	s.commits = 0
	for i, files := range s.edits {
		for p, data := range files {
			full := filepath.Join(h.Worktree, filepath.FromSlash(p))
			if data == "" {
				run(s.t, h.Worktree, "rm", "-q", p)
				continue
			}
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				s.t.Fatal(err)
			}
			if err := os.WriteFile(full, []byte(data), 0o644); err != nil {
				s.t.Fatal(err)
			}
			run(s.t, h.Worktree, "add", p)
		}
		run(s.t, h.Worktree, "commit", "-q", "-m", fmt.Sprint("edit ", i))
	}
	s.edits = nil
	return s.stopErr
}

func (s *fakeSandbox) Push(_ context.Context, _ launcher.Handle, p launcher.PushSpec) error {
	s.calls = append(s.calls, "push:"+p.Kit+":"+p.Provider)
	return s.pushErr
}

func (s *fakeSandbox) AgentLog(context.Context, launcher.Handle) ([]byte, error) {
	s.calls = append(s.calls, "log")
	if s.logErr != nil {
		return nil, s.logErr
	}
	return []byte("Error: Invalid API key\n"), nil
}

func (s *fakeSandbox) Discard(_ context.Context, h launcher.Handle) error {
	s.calls = append(s.calls, "discard")
	return os.RemoveAll(h.Worktree)
}

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com", "GIT_CONFIG_GLOBAL=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func repo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run(t, dir, "init", "-q", "-b", "main")
	run(t, dir, "commit", "-q", "--allow-empty", "-m", "base")
	return dir
}

func lease(mut ...func(*client.Lease)) *client.Lease {
	git := "github"
	l := &client.Lease{
		SessionID: sessionID, IntentID: "33333333-4444-4555-8666-777777777777",
		ProjectID: projectID, ProjectName: "acme", Token: "zt_s_secret",
		Prompt: "fix the login", Agent: "claude", ProviderName: "anthropic", ProviderKind: "service",
		GitProvider: &git, DeadlineAt: time.Now().Add(time.Hour),
		Route: &client.Route{Agent: "claude", Auth: "api_key", Model: "claude-opus-5-5"},
	}
	for _, m := range mut {
		m(l)
	}
	return l
}

type env struct {
	api *fakeAPI
	sb  *fakeSandbox
	r   *Runner
	log *bytes.Buffer
}

func newEnv(t *testing.T, leases ...*client.Lease) env {
	t.Helper()
	api := &fakeAPI{leases: leases}
	sb := &fakeSandbox{t: t, commits: 2, alive: 1}
	var log bytes.Buffer
	r := &Runner{
		Config: Config{
			Server: "http://127.0.0.1:8080", RunnerID: runnerID, TokenFile: "/etc/zentri/runner.token",
			Projects: map[string]string{"acme": repo(t)}, Providers: []string{"anthropic", "github"},
		},
		API: api, Sandbox: sb, Stderr: &log, TempDir: t.TempDir(), LogDir: filepath.Join(t.TempDir(), "runs"),
		Poll: time.Millisecond, Heartbeat: time.Millisecond, Backoff: time.Millisecond,
	}
	e := env{api: api, sb: sb, r: r, log: &log}
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("runner log:\n%s", log.String())
		}
	})
	return e
}

func (e env) run(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	e.api.stop = cancel
	if err := e.r.Run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %v", err)
	}
}

func (e env) finished(t *testing.T) finishCall {
	t.Helper()
	if len(e.api.finishes) != 1 {
		t.Fatalf("finishes = %+v, want 1", e.api.finishes)
	}
	return e.api.finishes[0]
}

func TestRunPushesAndFinishesDone(t *testing.T) {
	e := newEnv(t, lease())
	e.run(t)
	f := e.finished(t)
	want := "zentri/run-3e4f5a6b"
	if f.outcome != client.OutcomeDone || f.branch == nil || *f.branch != want || f.sid != sessionID {
		t.Fatalf("finish = %+v", f)
	}
	// The image's kit carries the TemplateSkills, so the finish names their
	// version (ADR-0023).
	if v, err := adapters.TemplateSkillsVersion(); err != nil || f.skills != v {
		t.Fatalf("finish skills = %q, want %q (%v)", f.skills, v, err)
	}
	if got := slices.DeleteFunc(slices.Clone(e.sb.calls), func(c string) bool { return c == "alive" }); !slices.Equal(got,
		[]string{"launch", "log", "stop", "push:claude-code:github", "discard"}) {
		t.Fatalf("calls = %v", got)
	}
	if len(e.api.providers) != 1 || !slices.Equal(e.api.providers[0], []string{"anthropic", "github"}) {
		t.Fatalf("providers = %v", e.api.providers)
	}
	if e.api.beats == 0 {
		t.Fatal("no heartbeat")
	}
	if e.sb.provider != "anthropic" {
		t.Fatalf("provider = %q", e.sb.provider)
	}
	s := e.sb.launches[0]
	if want := []string{"claude", "-p", "--permission-mode", "bypassPermissions", "--model", "claude-opus-5-5"}; !slices.Equal(s.AgentCommand, want) {
		t.Fatalf("AgentCommand = %q, want %q", s.AgentCommand, want)
	}
	if !strings.HasSuffix(s.Prompt, "\n\nThe task:\n\nfix the login") || !strings.Contains(s.Prompt, "git commit -s") || slices.Contains(s.AgentCommand, "fix the login") {
		t.Fatalf("the prompt: %q, argv %q", s.Prompt, s.AgentCommand)
	}
	if s.Env["ZENTRI_PROJECT_ID"] != projectID || s.Env["ZENTRI_SERVER"] != e.r.Config.Server || s.Slug != "run" {
		t.Fatalf("spec = %+v", s)
	}
	for k, v := range s.Env {
		if strings.Contains(v, "zt_s_") {
			t.Fatalf("Env[%s] carries the token", k)
		}
	}
	if e.sb.token != "zt_s_secret\n" {
		t.Fatalf("token file = %q", e.sb.token)
	}
	if _, err := os.Stat(s.TokenFile); !os.IsNotExist(err) {
		t.Fatalf("token file is still there: %v", err)
	}
	if strings.Contains(e.log.String(), "zt_s_secret") {
		t.Fatal("the log carries the token")
	}
}

func TestRunOutcomes(t *testing.T) {
	for name, tc := range map[string]struct {
		lease   func(*client.Lease)
		sb      func(*fakeSandbox)
		outcome string
		calls   []string
		why     string
	}{
		"no commits": {
			sb: func(s *fakeSandbox) { s.commits = 0 }, outcome: client.OutcomeNeedsHuman,
			calls: []string{"launch", "log", "stop", "discard"}, why: "committed nothing",
		},
		"no git provider": {
			lease: func(l *client.Lease) { l.GitProvider = nil }, outcome: client.OutcomeNeedsHuman,
			calls: []string{"launch", "log", "stop"}, why: "no git provider",
		},
		"push fails": {
			sb: func(s *fakeSandbox) { s.pushErr = errors.New("rejected") }, outcome: client.OutcomeFailed,
			calls: []string{"launch", "log", "stop", "push:claude-code:github"}, why: "push: rejected",
		},
		"stop fails": {
			sb: func(s *fakeSandbox) { s.stopErr = errors.New("not fast-forward") }, outcome: client.OutcomeFailed,
			calls: []string{"launch", "log", "stop"}, why: "bring the branch home",
		},
		"deadline with nothing": {
			lease: func(l *client.Lease) { l.DeadlineAt = time.Now().Add(-time.Second) },
			sb:    func(s *fakeSandbox) { s.keepUp = true; s.commits = 0 }, outcome: client.OutcomeNeedsHuman,
			calls: []string{"launch", "stop", "discard"}, why: "deadline",
		},
		"subscription route": {
			lease: func(l *client.Lease) { l.Route.Auth = "subscription" }, outcome: client.OutcomeFailed,
			why: "route auth",
		},
		"unknown project": {
			lease:   func(l *client.Lease) { l.ProjectID, l.ProjectName = "44444444-3333-4444-8555-666666666666", "other" },
			outcome: client.OutcomeFailed, why: "no clone of project other",
		},
		"unknown agent": {
			lease: func(l *client.Lease) { l.Agent = "../bin/sh" }, outcome: client.OutcomeFailed, why: "agent",
		},
		"bad model": {
			lease: func(l *client.Lease) { l.Route.Model = "--dangerous" }, outcome: client.OutcomeFailed, why: "model",
		},
	} {
		t.Run(name, func(t *testing.T) {
			l := lease()
			if tc.lease != nil {
				tc.lease(l)
			}
			e := newEnv(t, l)
			if tc.sb != nil {
				tc.sb(e.sb)
			}
			e.run(t)
			f := e.finished(t)
			if f.outcome != tc.outcome || f.branch != nil {
				t.Fatalf("finish = %+v, want %s and no branch", f, tc.outcome)
			}
			if got := slices.DeleteFunc(slices.Clone(e.sb.calls), func(c string) bool { return c == "alive" }); !slices.Equal(got, tc.calls) {
				t.Fatalf("calls = %v, want %v", got, tc.calls)
			}
			if !strings.Contains(e.log.String(), tc.why) {
				t.Fatalf("log lacks %q:\n%s", tc.why, e.log)
			}
		})
	}
}

func TestRunDeadlinePushes(t *testing.T) {
	e := newEnv(t, lease(func(l *client.Lease) { l.DeadlineAt = time.Now().Add(-time.Second) }))
	e.sb.keepUp = true
	e.run(t)
	f := e.finished(t)
	if f.outcome != client.OutcomeNeedsHuman || f.branch == nil || *f.branch != "zentri/run-3e4f5a6b" {
		t.Fatalf("finish = %+v, want needs_human with the pushed branch", f)
	}
	// The agent still runs, so it has left no terminal to keep.
	if !slices.Contains(e.sb.calls, "push:claude-code:github") || slices.Contains(e.sb.calls, "log") || !strings.Contains(e.log.String(), "deadline") {
		t.Fatalf("calls %v, log:\n%s", e.sb.calls, e.log)
	}
}

// A run whose agent commits nothing keeps the agent's terminal, readable
// only by the runner's user, so someone can tell why. Failing to keep it
// does not change the outcome.
func TestRunKeepsAgentLog(t *testing.T) {
	e := newEnv(t, lease())
	e.sb.commits = 0
	e.run(t)
	if f := e.finished(t); f.outcome != client.OutcomeNeedsHuman {
		t.Fatalf("finish = %+v", f)
	}
	p := filepath.Join(e.r.LogDir, "run-3e4f5a6b.log")
	fi, err := os.Stat(p)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("log file: %v %v", fi, err)
	}
	if b, _ := os.ReadFile(p); string(b) != "Error: Invalid API key\n" {
		t.Fatalf("log = %q", b)
	}
	if di, _ := os.Stat(e.r.LogDir); di.Mode().Perm() != 0o700 {
		t.Fatalf("log dir mode %v", di.Mode().Perm())
	}
	if !strings.Contains(e.log.String(), "the agent's terminal is in "+p) {
		t.Fatalf("log:\n%s", e.log)
	}

	e = newEnv(t, lease())
	e.sb.commits = 0
	e.sb.logErr = errors.New("no such file")
	e.run(t)
	if f := e.finished(t); f.outcome != client.OutcomeNeedsHuman || !strings.Contains(e.log.String(), "keep the agent's terminal: no such file") {
		t.Fatalf("finish = %+v, log:\n%s", f, e.log)
	}
}

func TestRunLostRun(t *testing.T) {
	e := newEnv(t, lease())
	e.sb.keepUp = true
	e.api.beatErr = &client.Error{Status: http.StatusNotFound, Message: "no such run"}
	e.run(t)
	if len(e.api.finishes) != 0 {
		t.Fatalf("finished a run the coordinator lost: %+v", e.api.finishes)
	}
	if !slices.Contains(e.sb.calls, "stop") || slices.Contains(e.sb.calls, "discard") {
		t.Fatalf("calls = %v", e.sb.calls)
	}
}

func TestRunOpenCodeModel(t *testing.T) {
	e := newEnv(t, lease(func(l *client.Lease) { l.Agent = "opencode"; l.Route.Model = "anthropic/claude-opus-5-5" }))
	e.r.Config.AgentCommands = map[string][]string{"opencode": {"/opt/opencode/bin/opencode"}}
	e.run(t)
	s := e.sb.launches[0]
	if s.AgentCommand[0] != "/opt/opencode/bin/opencode" || !slices.Contains(s.AgentCommand, "run") {
		t.Fatalf("AgentCommand = %q", s.AgentCommand)
	}
	if !strings.Contains(s.Env["OPENCODE_CONFIG_CONTENT"], "anthropic/claude-opus-5-5") {
		t.Fatalf("OPENCODE_CONFIG_CONTENT = %q", s.Env["OPENCODE_CONFIG_CONTENT"])
	}
	if f := e.finished(t); f.outcome != client.OutcomeDone {
		t.Fatalf("finish = %+v", f)
	}
	if !slices.Contains(e.sb.calls, "push:opencode:github") {
		t.Fatalf("calls = %v", e.sb.calls)
	}
}

func TestRunRetriesAndGivesUp(t *testing.T) {
	e := newEnv(t, lease())
	e.api.leaseErr = []error{errors.New("connection refused")}
	e.run(t)
	if len(e.api.finishes) != 1 || !strings.Contains(e.log.String(), "retrying") {
		t.Fatalf("finishes %+v, log:\n%s", e.api.finishes, e.log)
	}

	e = newEnv(t)
	e.api.leaseErr = []error{&client.Error{Status: http.StatusUnauthorized, Message: "bad token"}}
	if err := e.r.Run(context.Background()); !client.HasStatus(err, http.StatusUnauthorized) {
		t.Fatalf("Run = %v, want the 401", err)
	}
}

func TestLoadConfig(t *testing.T) {
	dir := t.TempDir()
	write := func(s string) string {
		p := filepath.Join(dir, "runner.json")
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	c, err := LoadConfig(write(`{"server":"https://zentri.example.com","runner_id":"` + runnerID +
		`","token_file":"/etc/zentri/runner.token","projects":{"acme":"/srv/acme"},"providers":["anthropic"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if p, ok := c.Clone(projectID, "acme"); !ok || p != "/srv/acme" {
		t.Fatalf("Clone = %q %v", p, ok)
	}
	if _, ok := c.Clone(projectID, ""); ok {
		t.Fatal("Clone matched an empty name")
	}
	for name, doc := range map[string]string{
		"unknown field": `{"server":"x","runner_id":"` + runnerID + `","token_file":"/t","projects":{"a":"/a"},"token":"zt_r_x"}`,
		"relative":      `{"server":"x","runner_id":"` + runnerID + `","token_file":"t","projects":{"a":"a"}}`,
		"no projects":   `{"server":"x","runner_id":"` + runnerID + `","token_file":"/t"}`,
		"bad provider":  `{"server":"x","runner_id":"` + runnerID + `","token_file":"/t","projects":{"a":"/a"},"providers":["a b"]}`,
		"bad runner":    `{"server":"x","runner_id":"r1","token_file":"/t","projects":{"a":"/a"}}`,
	} {
		if _, err := LoadConfig(write(doc)); err == nil {
			t.Errorf("%s: LoadConfig took it", name)
		}
	}
}

// TestExampleConfig loads the runner guide's example config, and checks that
// the example systemd unit reads it and may write to its clones.
func TestExampleConfig(t *testing.T) {
	dir := filepath.Join("..", "..", "..", "examples", "runner")
	c, err := LoadConfig(filepath.Join(dir, "runner.json"))
	if err != nil {
		t.Fatal(err)
	}
	unit, err := os.ReadFile(filepath.Join(dir, "zentri-runner.service"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(unit), "zt runner run --config /etc/zentri/runner.json\n") {
		t.Error("the unit does not run zt runner run with /etc/zentri/runner.json")
	}
	var writable []string
	for line := range strings.Lines(string(unit)) {
		if rest, ok := strings.CutPrefix(line, "ReadWritePaths="); ok {
			writable = strings.Fields(rest)
		}
	}
	for name, clone := range c.Projects {
		if !slices.ContainsFunc(writable, func(w string) bool { return clone == w || strings.HasPrefix(clone, w+"/") }) {
			t.Errorf("projects[%q] = %s is outside the unit's ReadWritePaths %v", name, clone, writable)
		}
	}
}
