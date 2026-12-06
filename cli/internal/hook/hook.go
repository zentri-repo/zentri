// SPDX-License-Identifier: Apache-2.0

// Package hook is `zentri hook <agent> <event>`: the agent hooks that claim
// a file before an edit, check what a shell command changed, and hand the
// agent its notice digest (ADR-0007, sections 3, 5 and 9). Pre-edit fails
// closed: when it cannot get an answer it denies the edit, unless the
// project sets edits_fail_open. Every other hook fails open.
package hook

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"time"

	"zentri.dev/zentri/cli/internal/client"
	"zentri.dev/zentri/cli/internal/local"
)

// Agent names a program whose hooks Zentri handles.
type Agent string

// The agents. Git is the git pre-commit hook.
const (
	ClaudeCode Agent = "claude-code"
	Codex      Agent = "codex"
	OpenCode   Agent = "opencode"
	Git        Agent = "git"
)

// Event names a hook in Zentri's terms. Each agent maps it to its own name.
type Event string

// The events.
const (
	PreEdit      Event = "pre-edit"
	PostShell    Event = "post-shell"
	SessionStart Event = "session-start"
	Prompt       Event = "prompt"
	PreCommit    Event = "pre-commit"
	// Stop runs when the agent ends its turn. Claude Code only, for now.
	Stop Event = "stop"
)

// Valid reports whether Zentri has a hook for this agent and event.
func Valid(a Agent, e Event) bool {
	switch a {
	case ClaudeCode:
		return e == PreEdit || e == PostShell || e == SessionStart || e == Prompt || e == Stop
	case Codex, OpenCode:
		return e == PreEdit || e == PostShell || e == SessionStart || e == Prompt
	case Git:
		return e == PreCommit
	}
	return false
}

// Coordinator is the part of the API client the hooks use.
type Coordinator interface {
	Claim(ctx context.Context, sessionID string, in client.ClaimInput) (client.ClaimResult, error)
	HeartbeatDigest(ctx context.Context, sessionID string) (string, error)
	CreateSnapshot(ctx context.Context, sessionID string, in client.SnapshotInput) (client.SnapshotResult, error)
}

// Timings bound every hook. Tests shrink them.
type Timings struct {
	Budget  time.Duration // pre-edit stops retrying a claim after this
	Attempt time.Duration // one claim request
	Hard    time.Duration // pre-edit decides by then, whatever happens
	Quick   time.Duration // post-shell, session-start and prompt give up after this
	Commit  time.Duration // pre-commit gives up after this
	Backoff time.Duration // the first wait between claim retries; it doubles
}

// DefaultTimings keep pre-edit inside the agents' 30 s hook timeout.
var DefaultTimings = Timings{
	Budget:  8 * time.Second,
	Attempt: 2 * time.Second,
	Hard:    10 * time.Second,
	Quick:   3 * time.Second,
	Commit:  5 * time.Second,
	Backoff: 250 * time.Millisecond,
}

const (
	maxBackoff = time.Second
	maxPayload = 64 << 20 // a Write payload carries the whole file
)

// Env is what a hook runs with.
type Env struct {
	SessionID string
	Worktree  string // ZENTRI_WORKTREE
	// TokenFile is ZENTRI_SESSION_TOKEN_FILE. Outside a sandbox, the
	// session state file next to it says whether edits may go ahead
	// without the coordinator.
	TokenFile string
	// Sandboxed is set inside a Zentri sandbox, and when a sandbox marker
	// is present but cannot be trusted. edits_fail_open then comes only
	// from SandboxFailOpen (ZENTRI_EDITS_FAIL_OPEN), never from the state
	// file, which the agent can write there (ADR-0008 section 3.5).
	Sandboxed       bool
	SandboxFailOpen bool
	// Coordinator is nil when the session environment could not make a
	// client; CoordinatorErr then says why.
	Coordinator    Coordinator
	CoordinatorErr error
	Getwd          func() (string, error)
	Git            func(ctx context.Context, dir string, args ...string) ([]byte, error)
	Stdin          io.Reader
	Stdout, Stderr io.Writer
	Timings        Timings
	// Symbols finds the public symbols a commit changes; nil is
	// parse.Changed.
	Symbols SymbolsFunc
}

// Outcome is what a hook tells the agent.
type Outcome struct {
	Deny    string // when set, refuse the tool call with this reason
	Context string // text for the agent to read
}

// Run handles one hook call. It returns an error only for an agent and event
// Zentri has no hook for; every other failure becomes an outcome.
func Run(ctx context.Context, a Agent, e Event, env Env) error {
	if !Valid(a, e) {
		return fmt.Errorf("no hook for %s %s", a, e)
	}
	switch e {
	case PreEdit:
		return render(env.Stdout, a, e, env.decide(ctx, a))
	case PostShell:
		return render(env.Stdout, a, e, env.postShell(ctx))
	case SessionStart, Prompt:
		return render(env.Stdout, a, e, env.digest(ctx))
	case PreCommit:
		env.preCommit(ctx)
	case Stop:
		env.stop(ctx)
	}
	return nil
}

// stop sends a snapshot of the working tree when the agent ends its turn,
// so other sessions can read work that is not committed yet. It prints
// nothing on stdout, which tells the agent to stop as it meant to, and
// every failure is one warning.
func (env Env) stop(ctx context.Context) {
	_, _ = io.Copy(io.Discard, io.LimitReader(env.Stdin, maxPayload))
	if env.Coordinator == nil {
		env.warn("stop: %s; no snapshot sent", errText(env.CoordinatorErr))
		return
	}
	wt, err := openWorktree(env.Worktree)
	if err != nil {
		env.warn("stop: %v", err)
		return
	}
	budget := env.Timings.Commit
	start := time.Now()
	ctx, cancel := context.WithDeadline(ctx, start.Add(budget))
	defer cancel()
	env.sendSnapshot(ctx, wt.root, working, start.Add(budget-budget/5))
}

// decide runs pre-edit under a hard deadline and turns a panic into a deny,
// so the agent always gets a decision in time.
func (env Env) decide(ctx context.Context, a Agent) Outcome {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan Outcome, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				done <- deny(fmt.Sprintf("Zentri's edit hook failed (%v), so it refuses this edit.", r))
			}
		}()
		done <- env.preEdit(ctx, a)
	}()
	t := time.NewTimer(env.Timings.Hard)
	defer t.Stop()
	select {
	case o := <-done:
		return o
	case <-t.C:
		return env.unreachable(nil)
	}
}

func (env Env) preEdit(ctx context.Context, a Agent) Outcome {
	raw, err := io.ReadAll(io.LimitReader(env.Stdin, maxPayload))
	if err != nil {
		return deny("Zentri could not read this tool call, so it refuses the edit.")
	}
	ed, err := extract(a, raw)
	if err != nil {
		return deny(fmt.Sprintf("Zentri could not read this tool call (%s), so it refuses the edit.", oneLine(err.Error(), 200)))
	}
	if ed.Skip {
		return Outcome{}
	}
	wt, err := openWorktree(env.Worktree)
	if err != nil {
		return deny(fmt.Sprintf("Zentri cannot check this edit (%s).", oneLine(err.Error(), 200)))
	}
	cwd := ed.Cwd
	if cwd == "" {
		if cwd, err = env.Getwd(); err != nil {
			return deny("Zentri cannot check this edit: it does not know the working directory.")
		}
	}
	claims, err := wt.claimable(cwd, ed.Paths)
	if err != nil {
		return deny(fmt.Sprintf("Zentri refuses this edit: %s.", oneLine(err.Error(), 300)))
	}
	if len(claims) == 0 {
		return Outcome{}
	}
	if env.Coordinator == nil {
		return deny(fmt.Sprintf("Zentri cannot check this edit (%s); the session may have ended.", oneLine(errText(env.CoordinatorErr), 200)))
	}
	res, err := claimRetry(ctx, env.Coordinator, env.SessionID, client.ClaimInput{Paths: claims}, env.Timings, env.Timings.Budget)
	if err != nil {
		return env.claimFailed(err, claims)
	}
	if len(res.Denied) > 0 {
		o := deny("Zentri: another session holds a file this edit would change.\n" + heldLines(res.Denied) +
			"\nWork on something else, or ask the holder to release it, then retry.")
		o.Deny = join(o.Deny, digestText(res.Digest))
		return o
	}
	return Outcome{Context: digestText(res.Digest)}
}

const noWorkaround = " Do not write the file another way."

func deny(reason string) Outcome { return Outcome{Deny: reason + noWorkaround} }

// claimFailed turns a claim error into an outcome. The coordinator said no:
// deny. No answer: deny, or allow with a warning when the project fails open.
func (env Env) claimFailed(err error, claims []string) Outcome {
	var e *client.Error
	if errors.As(err, &e) {
		switch {
		case e.Status == http.StatusUnauthorized, e.Status == http.StatusForbidden,
			e.Status == http.StatusNotFound, e.Status == http.StatusConflict:
			return deny(fmt.Sprintf("Zentri refused this edit: the session may have ended (HTTP %d).", e.Status))
		case e.Status < 500 && e.Status != http.StatusTooManyRequests:
			return deny(fmt.Sprintf("Zentri refused this edit: %s.", oneLine(e.Message, 300)))
		}
	}
	return env.unreachable(claims)
}

const unreachableReason = "Zentri coordinator unreachable. Wait and retry this edit."

func (env Env) unreachable(claims []string) Outcome {
	failOpen := env.SandboxFailOpen
	if !env.Sandboxed {
		// The state file, not .zentri/session.json, because the agent can
		// write its worktree. Any doubt about it denies the edit.
		st, err := local.ReadState(env.TokenFile, env.SessionID)
		failOpen = err == nil && st.EditsFailOpen
	}
	if !failOpen {
		return deny(unreachableReason)
	}
	what := "this edit"
	if len(claims) > 0 {
		what = "the edit to " + oneLine(claims[0], 200)
		if len(claims) > 1 {
			what += fmt.Sprintf(" and %d more", len(claims)-1)
		}
	}
	return Outcome{Context: "Zentri coordinator unreachable, and this project lets edits go ahead anyway (edits_fail_open). " +
		"Zentri did not claim " + what + ", so another session may be changing the same file. Tell the user."}
}

// claimRetry claims paths, retrying connection errors, timeouts, 5xx and 429
// (after Retry-After) until budget runs out.
func claimRetry(ctx context.Context, c Coordinator, sid string, in client.ClaimInput, t Timings, budget time.Duration) (client.ClaimResult, error) {
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	wait := t.Backoff
	for {
		attempt, stop := context.WithTimeout(ctx, t.Attempt)
		res, err := c.Claim(attempt, sid, in)
		stop()
		if err == nil || !retryable(err) {
			return res, err
		}
		pause := wait
		var e *client.Error
		if errors.As(err, &e) && e.RetryAfter > 0 {
			pause = e.RetryAfter
		}
		if dl, ok := ctx.Deadline(); ok && time.Until(dl) < pause {
			return res, err
		}
		select {
		case <-time.After(pause):
		case <-ctx.Done():
			return res, err
		}
		wait = min(2*wait, maxBackoff)
	}
}

func retryable(err error) bool {
	var e *client.Error
	if errors.As(err, &e) {
		return e.Status >= 500 || e.Status == http.StatusTooManyRequests
	}
	return true // no answer: a connection error or a timeout
}

// postShell claims every file the worktree shows as changed, flagged as
// already edited, except build output. It never blocks: a held file becomes an instruction to
// revert it.
func (env Env) postShell(ctx context.Context) Outcome {
	_, _ = io.Copy(io.Discard, io.LimitReader(env.Stdin, maxPayload))
	ctx, cancel := context.WithTimeout(ctx, env.Timings.Quick)
	defer cancel()
	wt, err := openWorktree(env.Worktree)
	if err != nil {
		env.warn("post-shell: %v", err)
		return Outcome{}
	}
	out, err := env.Git(ctx, wt.root, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		env.warn("post-shell: git status: %v", err)
		return Outcome{}
	}
	claims, err := wt.claimable(wt.root, statusPaths(out))
	if err != nil {
		env.warn("post-shell: %v", err)
	}
	claims = slices.DeleteFunc(claims, generated)
	held, digest := env.claimEdited(ctx, claims, "post-shell")
	if len(held) == 0 {
		return Outcome{Context: digest}
	}
	return Outcome{Context: join("Zentri: your last shell command changed files that another session holds.\n"+heldLines(held)+
		"\nRevert those files now (git checkout -- <path> for a tracked file; delete a new one), "+
		"and leave them alone until the holder releases them.", digest)}
}

// claimEdited claims files that are already changed, in batches the API
// accepts, and returns the denials and the digest. Failures only warn.
func (env Env) claimEdited(ctx context.Context, claims []string, who string) ([]client.Denial, string) {
	if len(claims) == 0 {
		return nil, ""
	}
	if env.Coordinator == nil {
		env.warn("%s: %v", who, env.CoordinatorErr)
		return nil, ""
	}
	var held []client.Denial
	var digest string
	for batch := range slices.Chunk(claims, client.MaxClaimPaths) {
		res, err := claimRetry(ctx, env.Coordinator, env.SessionID,
			client.ClaimInput{Paths: batch, AlreadyEdited: true}, env.Timings, env.Timings.Budget)
		if err != nil {
			env.warn("%s: could not record the changed files with the coordinator: %s", who, oneLine(err.Error(), 300))
			break
		}
		held = append(held, res.Denied...)
		digest = join(digest, digestText(res.Digest))
	}
	return held, digest
}

// digest sends a heartbeat that asks for the notice digest, for
// session-start and prompt.
func (env Env) digest(ctx context.Context) Outcome {
	_, _ = io.Copy(io.Discard, io.LimitReader(env.Stdin, maxPayload))
	if env.Coordinator == nil {
		env.warn("%v", env.CoordinatorErr)
		return Outcome{}
	}
	ctx, cancel := context.WithTimeout(ctx, env.Timings.Quick)
	defer cancel()
	d, err := env.Coordinator.HeartbeatDigest(ctx, env.SessionID)
	if err != nil {
		env.warn("could not fetch notices: %s", oneLine(err.Error(), 300))
		return Outcome{}
	}
	return Outcome{Context: digestText(d)}
}

// preCommit claims the staged paths, both sides of a rename, flagged as
// already edited, and then posts the session's snapshot, all within
// Timings.Commit. A held path or an overlap warns on stderr; nothing here
// stops the commit. The claims get the first half of the budget. The
// snapshot gets until a tenth of the budget is left, and stops parsing
// symbols a fifth of the budget before that, so a slow parse still leaves
// time to send what it found.
func (env Env) preCommit(ctx context.Context) {
	budget := env.Timings.Commit
	start := time.Now()
	ctx, cancel := context.WithDeadline(ctx, start.Add(budget))
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() {
			if r := recover(); r != nil {
				env.warn("pre-commit failed (%v); committing anyway", r)
			}
		}()
		env.commitCheck(ctx, start.Add(budget/2), start.Add(budget-budget/10), start.Add(budget-budget/10-budget/5))
	}()
	select {
	case <-done:
	case <-ctx.Done():
		env.warn("the coordinator did not answer within %s; committing without checking staged files", budget)
	}
}

func (env Env) commitCheck(ctx context.Context, claimsBy, snapshotBy, parseBy time.Time) {
	if env.Coordinator == nil {
		env.warn("pre-commit: %s; committing without checking staged files or sending a snapshot", errText(env.CoordinatorErr))
		return
	}
	wt, err := openWorktree(env.Worktree)
	if err != nil {
		env.warn("pre-commit: %v", err)
		return
	}
	cwd, err := env.Getwd()
	if err != nil {
		env.warn("pre-commit: %v", err)
		return
	}
	out, err := env.Git(ctx, cwd, "rev-parse", "--show-toplevel")
	if err != nil {
		env.warn("pre-commit: git rev-parse: %v", err)
		return
	}
	top := trimNewline(out)
	claimsCtx, cancel := context.WithDeadline(ctx, claimsBy)
	env.checkStaged(claimsCtx, wt, cwd, top)
	cancel()
	// A commit in another repository, such as one nested in the worktree,
	// is not the session's change.
	if resolved, err := filepath.EvalSymlinks(top); err != nil || resolved != wt.root {
		return
	}
	snapCtx, cancel := context.WithDeadline(ctx, snapshotBy)
	defer cancel()
	env.sendSnapshot(snapCtx, wt.root, staged, parseBy)
}

func (env Env) checkStaged(ctx context.Context, wt worktree, cwd, top string) {
	out, err := env.Git(ctx, cwd, "diff", "--cached", "--name-status", "-z", "-M")
	if err != nil {
		env.warn("pre-commit: git diff: %v", err)
		return
	}
	claims, err := wt.claimable(top, nameStatusPaths(out))
	if err != nil {
		env.warn("pre-commit: %v", err)
	}
	held, _ := env.claimEdited(ctx, claims, "pre-commit")
	if len(held) > 0 {
		fmt.Fprintf(env.Stderr, "zentri: warning: this commit changes files another session holds:\n%s\nzentri: committing anyway; talk to the holder before you push.\n", heldLines(held))
	}
}

func (env Env) warn(format string, args ...any) {
	fmt.Fprintf(env.Stderr, "zentri: "+format+"\n", args...)
}

func errText(err error) string {
	if err == nil {
		return "no coordinator client"
	}
	return err.Error()
}
