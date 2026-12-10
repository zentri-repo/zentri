// SPDX-License-Identifier: Apache-2.0

package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"zentri.dev/zentri/adapters"
	"zentri.dev/zentri/cli/internal/client"
	"zentri.dev/zentri/cli/internal/kit"
	"zentri.dev/zentri/pkg/launcher"
)

// API is the coordinator, as the runner's own token reaches it.
type API interface {
	ReportProviders(ctx context.Context, runnerID string, providers []string) (client.Runner, error)
	LeaseRun(ctx context.Context, runnerID string, wait time.Duration) (*client.Lease, error)
	HeartbeatRun(ctx context.Context, runnerID, sessionID string, activity *string) error
	FinishRun(ctx context.Context, runnerID, sessionID, outcome string, branch *string, skillsVersion string) error
}

// Sandbox runs a session in OpenShell. OpenShellSandbox is the real one.
type Sandbox interface {
	// Launch starts the agent with provider attached, and a policy that
	// lets its git fetch but not push.
	Launch(ctx context.Context, s launcher.Spec, provider string) (launcher.Handle, error)
	Alive(ctx context.Context, h launcher.Handle) (bool, error)
	Stop(ctx context.Context, h launcher.Handle) error
	Push(ctx context.Context, h launcher.Handle, p launcher.PushSpec) error
	Discard(ctx context.Context, h launcher.Handle) error
	// AgentLog returns the agent's terminal once it has exited.
	AgentLog(ctx context.Context, h launcher.Handle) ([]byte, error)
}

// Runner leases and runs one intent at a time.
type Runner struct {
	Config  Config
	API     API
	Sandbox Sandbox
	Git     string // default "git"
	Stderr  io.Writer
	Now     func() time.Time

	LeaseWait time.Duration // default 25s, the coordinator's most
	Heartbeat time.Duration // default 60s (ADR-0019, section 3.2)
	Poll      time.Duration // how often a run's sandbox is looked at; default 10s
	Backoff   time.Duration // first wait after an error; default 2s, doubling to a minute
	// TempDir holds each run's session token file for the moment Launch
	// copies it; default os.TempDir().
	TempDir string
	// LogDir keeps each run's agent terminal as run-<id>.log, readable only
	// by the runner's user. Empty keeps none.
	LogDir string

	logMu sync.Mutex
}

func (r *Runner) defaults() {
	r.Git = cmpOr(r.Git, "git")
	if r.Stderr == nil {
		r.Stderr = os.Stderr
	}
	if r.Now == nil {
		r.Now = time.Now
	}
	r.LeaseWait = cmpDur(r.LeaseWait, 25*time.Second)
	r.Heartbeat = cmpDur(r.Heartbeat, time.Minute)
	r.Poll = cmpDur(r.Poll, 10*time.Second)
	r.Backoff = cmpDur(r.Backoff, 2*time.Second)
}

// Run reports the providers and then leases and runs intents until ctx
// ends. A run under way when ctx ends is stopped and finished as failed.
// Run returns ctx's error, or an error that retrying would not cure, such
// as a retired runner or a rejected token.
func (r *Runner) Run(ctx context.Context) error {
	r.defaults()
	backoff := r.Backoff
	retry := func(err error) error {
		if fatal(err) {
			return err
		}
		r.logf("%v; retrying in %s", err, backoff)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, time.Minute)
		return nil
	}
	for {
		_, err := r.API.ReportProviders(ctx, r.Config.RunnerID, r.Config.Providers)
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := retry(fmt.Errorf("report providers: %w", err)); err != nil {
			return err
		}
	}
	r.logf("runner %s is up with providers %s, serving %d projects", r.Config.RunnerID, strings.Join(r.Config.Providers, ", "), len(r.Config.Projects))
	backoff = r.Backoff
	for ctx.Err() == nil {
		l, err := r.API.LeaseRun(ctx, r.Config.RunnerID, r.LeaseWait)
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			if err := retry(fmt.Errorf("lease: %w", err)); err != nil {
				return err
			}
			continue
		}
		backoff = r.Backoff
		if l != nil {
			r.run(ctx, l)
		}
	}
	return ctx.Err()
}

// fatal reports an error that no retry cures: the coordinator does not
// know the runner or its token.
func fatal(err error) bool {
	return client.HasStatus(err, http.StatusUnauthorized) || client.HasStatus(err, http.StatusForbidden) ||
		client.HasStatus(err, http.StatusNotFound)
}

// run runs one leased intent to its end and reports the outcome.
func (r *Runner) run(ctx context.Context, l *client.Lease) {
	sid := l.SessionID
	r.logf("run %s: leased intent %s of project %s for %s", short(sid), short(l.IntentID), client.Clean(l.ProjectName), l.Agent)
	// The run's outcome is reported even when ctx ends.
	bg := context.WithoutCancel(ctx)

	spec, err := r.spec(l)
	if err != nil {
		r.finish(bg, sid, "", client.OutcomeFailed, nil, err)
		return
	}
	skills := sandboxSkillsVersion(spec.AgentCommand[0])

	// From the first heartbeat on, the run is started; the heartbeat goes
	// on until the outcome is reported, the push included.
	lost := make(chan struct{})
	hbCtx, stopHB := context.WithCancel(bg)
	var hbWG sync.WaitGroup
	hbWG.Add(1)
	go func() {
		defer hbWG.Done()
		r.heartbeat(hbCtx, sid, lost)
	}()
	defer func() {
		stopHB()
		hbWG.Wait()
	}()

	tokenFile, cleanup, err := r.writeToken(l.Token)
	if err != nil {
		r.finish(bg, sid, skills, client.OutcomeFailed, nil, fmt.Errorf("session token: %w", err))
		return
	}
	spec.TokenFile = tokenFile
	h, err := r.Sandbox.Launch(ctx, spec, l.ProviderName)
	cleanup()
	if err != nil {
		r.finish(bg, sid, skills, client.OutcomeFailed, nil, fmt.Errorf("launch: %w", err))
		return
	}
	start, err := r.git(bg, h.Worktree, "rev-parse", "HEAD")
	if err != nil {
		r.logf("run %s: %v", short(sid), err)
	}
	r.logf("run %s: the agent runs in sandbox %s on branch %s", short(sid), h.Name, h.Branch)

	outcome, why := r.wait(ctx, h, l.DeadlineAt, lost)
	if outcome == "" {
		r.keepLog(bg, h, sid)
	}
	if outcome == "lost" {
		// The coordinator ended the run; keep what the agent did.
		if err := r.Sandbox.Stop(bg, h); err != nil {
			r.logf("run %s: %v", short(sid), err)
		}
		r.logf("run %s: the coordinator no longer knows this run; kept worktree %s", short(sid), h.Worktree)
		return
	}
	if err := r.Sandbox.Stop(bg, h); err != nil {
		r.finish(bg, sid, skills, client.OutcomeFailed, nil, fmt.Errorf("bring the branch home: %w", err))
		return
	}
	if outcome == client.OutcomeFailed {
		r.finish(bg, sid, skills, outcome, nil, why)
		return
	}
	// A run that reached its deadline still pushes what it committed, and
	// ends needs_human (ADR-0019, section 4.4).
	final := cmpOr(outcome, client.OutcomeDone)

	n, err := r.commits(bg, h, start)
	switch {
	case err != nil:
		r.finish(bg, sid, skills, client.OutcomeFailed, nil, err)
		return
	case n == 0:
		r.discard(bg, h)
		r.finish(bg, sid, skills, client.OutcomeNeedsHuman, nil, errors.Join(why, errors.New("the agent committed nothing")))
		return
	case l.GitProvider == nil:
		r.finish(bg, sid, skills, client.OutcomeNeedsHuman, nil, errors.Join(why,
			fmt.Errorf("the project names no git provider, so the runner cannot push; the agent's %d commits are on branch %s in %s", n, h.Branch, h.Worktree)))
		return
	}

	if l.Retro {
		if err := r.checkRetro(bg, h, start); err != nil {
			r.finish(bg, sid, skills, client.OutcomeFailed, nil, fmt.Errorf("retro: %w; nothing was pushed, and the commits stay on %s in %s", err, h.Branch, h.Worktree))
			return
		}
	}

	kitName, err := launcher.SandboxKit(spec.AgentCommand[0])
	if err != nil {
		r.finish(bg, sid, skills, client.OutcomeFailed, nil, err)
		return
	}
	r.logf("run %s: pushing %d commits on %s", short(sid), n, h.Branch)
	if err := r.Sandbox.Push(bg, h, launcher.PushSpec{SessionID: sid, Kit: kitName, Provider: *l.GitProvider}); err != nil {
		r.finish(bg, sid, skills, client.OutcomeFailed, nil, fmt.Errorf("push: %w; the commits stay on %s in %s", err, h.Branch, h.Worktree))
		return
	}
	branch := h.Branch
	if r.finish(bg, sid, skills, final, &branch, why) {
		r.discard(bg, h)
	}
}

// spec builds the launch spec for a lease, or says why the runner refuses
// it (ADR-0019, section 3.3).
func (r *Runner) spec(l *client.Lease) (launcher.Spec, error) {
	if !uuidPattern.MatchString(l.SessionID) {
		return launcher.Spec{}, fmt.Errorf("session ID %q", l.SessionID)
	}
	if l.Route != nil && l.Route.Auth != "api_key" {
		return launcher.Spec{}, fmt.Errorf("refused: route auth %q; a runner runs only on an API key", l.Route.Auth)
	}
	repo, ok := r.Config.Clone(l.ProjectID, l.ProjectName)
	if !ok {
		return launcher.Spec{}, fmt.Errorf("refused: this runner has no clone of project %s", client.Clean(l.ProjectName))
	}
	argv, env, err := r.agentCommand(l)
	if err != nil {
		return launcher.Spec{}, err
	}
	env["ZENTRI_SERVER"] = r.Config.Server
	env["ZENTRI_PROJECT_ID"] = l.ProjectID
	env["ZENTRI_SESSION_ID"] = l.SessionID
	env["ZENTRI_INTENT_ID"] = l.IntentID
	return launcher.Spec{
		SessionID:    l.SessionID,
		Slug:         "run",
		RepoDir:      repo,
		AgentCommand: argv,
		Prompt:       brief(l.Prompt),
		Env:          env,
	}, nil
}

// runBrief tells the agent that no person watches the run and that only
// its commits count. Without it a headless agent may finish the work, ask
// whether to commit, and exit, and the runner discards the change.
const runBrief = `You are running unattended in a Zentri factory runner. No one will read
your replies or answer questions, so decide for yourself and keep going.
Only your commits leave this sandbox: commit your work on the current
branch with git commit -s before you finish. Do not push and do not open
a pull request; the runner does both. If the task needs no change,
commit nothing.

The task:

`

// brief puts the run's brief before the intent's prompt.
func brief(prompt string) string { return runBrief + prompt }

// agentCommand is the agent's argv in headless mode with the route's
// model, and the env that OpenCode takes its model from.
func (r *Runner) agentCommand(l *client.Lease) ([]string, map[string]string, error) {
	var agent string
	switch l.Agent {
	case kit.Claude, kit.Codex, kit.OpenCode:
		agent = l.Agent
	default:
		return nil, nil, fmt.Errorf("refused: agent %q", client.Clean(l.Agent))
	}
	argv := []string{agent}
	if c, ok := r.Config.AgentCommands[agent]; ok {
		argv = slices.Clone(c)
	}
	kind := kit.AgentKind(argv)
	model := ""
	if l.Route != nil {
		model = l.Route.Model
	}
	if model != "" && !kit.ValidModel(model) {
		return nil, nil, fmt.Errorf("refused: model %q", client.Clean(model))
	}
	argv = slices.Concat(argv, kit.HeadlessArgs(kind), kit.ModelArgs(kind, model))
	env := map[string]string{}
	if kind == kit.OpenCode && model != "" {
		doc, err := kit.OpenCodeModel("", model)
		if err != nil {
			return nil, nil, err
		}
		env["OPENCODE_CONFIG_CONTENT"] = doc
	}
	return argv, env, nil
}

// wait waits for the agent to exit. It returns "" when it did, or the
// outcome and reason when the run ends otherwise: "lost" when the
// coordinator no longer knows it.
func (r *Runner) wait(ctx context.Context, h launcher.Handle, deadline time.Time, lost <-chan struct{}) (string, error) {
	t := time.NewTicker(r.Poll)
	defer t.Stop()
	for {
		alive, err := r.Sandbox.Alive(ctx, h)
		switch {
		case ctx.Err() != nil:
			return client.OutcomeFailed, errors.New("the runner is shutting down")
		case err != nil:
			r.logf("run %s: %v", h.Name, err)
		case !alive:
			return "", nil
		}
		if !deadline.IsZero() && !r.Now().Before(deadline) {
			return client.OutcomeNeedsHuman, fmt.Errorf("the run reached its deadline %s", deadline.Format(time.RFC3339))
		}
		select {
		case <-ctx.Done():
		case <-lost:
			return "lost", nil
		case <-t.C:
		}
	}
}

// heartbeat says the run is alive now and every r.Heartbeat until ctx
// ends. It closes lost when the coordinator no longer knows the run.
func (r *Runner) heartbeat(ctx context.Context, sid string, lost chan<- struct{}) {
	t := time.NewTicker(r.Heartbeat)
	defer t.Stop()
	for {
		err := r.API.HeartbeatRun(ctx, r.Config.RunnerID, sid, nil)
		switch {
		case ctx.Err() != nil:
			return
		case client.HasStatus(err, http.StatusNotFound) || client.HasStatus(err, http.StatusConflict):
			r.logf("run %s: heartbeat: %v", short(sid), err)
			close(lost)
			return
		case err != nil:
			r.logf("run %s: heartbeat: %v", short(sid), err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// sandboxSkillsVersion is the skill version of the agent's sandbox kit:
// the TemplateSkills that the image carries in /etc (ADR-0023). Repo-local
// overrides do not reach a sandbox. The stub agent has no skills.
func sandboxSkillsVersion(argv0 string) string {
	kitName, err := launcher.SandboxKit(argv0)
	if err != nil || kitName == "stub" {
		return ""
	}
	v, err := adapters.TemplateSkillsVersion()
	if err != nil {
		return ""
	}
	return v
}

// finish reports the outcome, retrying a few times. It reports whether
// the coordinator took it.
func (r *Runner) finish(ctx context.Context, sid, skills, outcome string, branch *string, why error) bool {
	msg := "run " + short(sid) + ": " + outcome
	if branch != nil {
		msg += " on " + *branch
	}
	if why != nil {
		msg += ": " + why.Error()
	}
	r.logf("%s", msg)
	backoff := r.Backoff
	for try := 1; ; try++ {
		err := r.API.FinishRun(ctx, r.Config.RunnerID, sid, outcome, branch, skills)
		if err == nil {
			return true
		}
		if try == 4 || client.HasStatus(err, http.StatusNotFound) || client.HasStatus(err, http.StatusConflict) ||
			client.HasStatus(err, http.StatusBadRequest) || client.HasStatus(err, http.StatusUnprocessableEntity) {
			r.logf("run %s: report %s: %v", short(sid), outcome, err)
			return false
		}
		time.Sleep(backoff)
		backoff *= 2
	}
}

// keepLog saves the agent's terminal to LogDir before Stop deletes the
// sandbox, so a run that ends without work can be explained. It is a
// help, so failing to keep it only logs.
func (r *Runner) keepLog(ctx context.Context, h launcher.Handle, sid string) {
	if r.LogDir == "" {
		return
	}
	b, err := r.Sandbox.AgentLog(ctx, h)
	if err == nil {
		err = os.MkdirAll(r.LogDir, 0o700)
	}
	p := filepath.Join(r.LogDir, "run-"+short(sid)+".log")
	if err == nil {
		err = os.WriteFile(p, b, 0o600)
	}
	if err != nil {
		r.logf("run %s: keep the agent's terminal: %v", short(sid), err)
		return
	}
	r.logf("run %s: the agent's terminal is in %s", short(sid), p)
}

func (r *Runner) discard(ctx context.Context, h launcher.Handle) {
	if err := r.Sandbox.Discard(ctx, h); err != nil {
		r.logf("run %s: %v", h.Name, err)
	}
}

// commits counts the commits on the session's branch since start.
func (r *Runner) commits(ctx context.Context, h launcher.Handle, start string) (int, error) {
	if start == "" {
		return 0, errors.New("the branch's start is unknown")
	}
	out, err := r.git(ctx, h.Worktree, "rev-list", "--count", start+"..refs/heads/"+h.Branch)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(out)
}

// writeToken writes the session token to a file only the runner reads,
// for Launch to copy into the sandbox; cleanup removes it.
func (r *Runner) writeToken(token string) (string, func(), error) {
	dir, err := os.MkdirTemp(r.TempDir, "zentri-run-")
	if err != nil {
		return "", nil, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	p := filepath.Join(dir, "session.token")
	if err := os.WriteFile(p, []byte(token+"\n"), 0o600); err != nil {
		cleanup()
		return "", nil, err
	}
	return p, cleanup, nil
}

func (r *Runner) git(ctx context.Context, dir string, args ...string) (string, error) {
	return gitOut(ctx, r.Git, dir, args...)
}

func (r *Runner) logf(format string, args ...any) {
	r.logMu.Lock()
	defer r.logMu.Unlock()
	fmt.Fprintf(r.Stderr, "%s zentri runner: %s\n", r.Now().UTC().Format(time.RFC3339), fmt.Sprintf(format, args...))
}

func short(id string) string { return id[max(0, len(id)-8):] }

func cmpOr(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func cmpDur(d, def time.Duration) time.Duration {
	if d <= 0 {
		return def
	}
	return d
}
