// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"zentri.dev/zentri/cli/internal/kit"
	"zentri.dev/zentri/cli/internal/local"
	"zentri.dev/zentri/pkg/launcher"
	"zentri.dev/zentri/sandbox/openshell/policies"
)

// maxPrompt bounds the prompt file that the launcher uploads.
const maxPrompt = 1 << 20

// sandboxLayout is where `zentri sandbox run` finds the launcher's uploads
// and its tools. Tests point it at a temp directory.
type sandboxLayout struct {
	Root              string // the clone's parent
	Bundle, Prompt    string // uploaded before Ready
	Ready             string // uploaded last
	HomeBundle        string // what Stop downloads
	HomeStatus        string // what Uncommitted downloads once the agent has exited
	HomeLog           string // the agent's terminal, for the runner to keep
	PushStatus        string // what the runner downloads after a push
	Zentri, Git, Tmux string
	ReadyWait, Poll   time.Duration
}

// systemSandboxLayout is the layout of the images and the launcher.
func systemSandboxLayout() sandboxLayout {
	return sandboxLayout{
		Root:       launcher.SandboxRoot,
		Bundle:     launcher.SandboxRepoBundle,
		Prompt:     launcher.SandboxPrompt,
		Ready:      launcher.SandboxReady,
		HomeBundle: launcher.SandboxHomeBundle,
		HomeStatus: launcher.SandboxHomeStatus,
		HomeLog:    launcher.SandboxHomeLog,
		PushStatus: launcher.SandboxPushStatus,
		Zentri:     launcher.SandboxZentri,
		Git:        launcher.SandboxGit,
		Tmux:       launcher.SandboxTmux,
		ReadyWait:  time.Minute,
		Poll:       time.Second,
	}
}

func newSandboxCmd(d Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:    "sandbox",
		Short:  "Commands for the openshell launcher and its images",
		Hidden: true,
	}
	cmd.AddCommand(newSandboxRunCmd(d, systemSandboxLayout()), newSandboxPushCmd(d, systemSandboxLayout()), newSandboxImageCmd(d))
	return cmd
}

func newSandboxRunCmd(d Deps, l sandboxLayout) *cobra.Command {
	var sid string
	cmd := &cobra.Command{
		Use:   "run --session ID -- AGENT [ARG...]",
		Short: "Run a session's agent; the sandbox's main process",
		Long: `Run a session's agent in an OpenShell sandbox. The openshell launcher
makes this the sandbox's main process. It waits for the launcher's uploads,
clones the session branch into ZENTRI_WORKTREE, starts the heartbeat, and
runs the agent in a tmux session. When the agent exits, it bundles the
branch for zt done and exits. It refuses to run outside a Zentri sandbox.`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.ArgsLenAtDash() != 0 {
				return errors.New("put the agent's argv after --")
			}
			return d.sandboxRun(cmd.Context(), l, sid, args)
		},
	}
	cmd.Flags().StringVar(&sid, "session", "", "session ID")
	_ = cmd.MarkFlagRequired("session")
	return cmd
}

func newSandboxImageCmd(d Deps) *cobra.Command {
	return &cobra.Command{
		Use:   "image KIT",
		Short: "Print the image name that this zentri launches KIT with",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			if !slices.Contains(policies.Agents(), args[0]) {
				return fmt.Errorf("no sandbox kit %q; kits: %s", args[0], strings.Join(policies.Agents(), ", "))
			}
			fmt.Fprintln(d.Stdout, launcher.NewOpenShell().Image(args[0]))
			return nil
		},
	}
}

// sandboxRun is `zentri sandbox run`. The launcher's --env gives it
// ZENTRI_SESSION_ID, ZENTRI_WORKTREE, ZENTRI_SERVER and
// ZENTRI_SESSION_TOKEN_FILE, and the agent inherits them through tmux.
func (d Deps) sandboxRun(ctx context.Context, l sandboxLayout, sid string, argv []string) error {
	switch ok, err := d.Sandbox.Detect(); {
	case err != nil:
		return fmt.Errorf("sandbox run: %w", err)
	case !ok:
		return errors.New("sandbox run: this is not a Zentri sandbox; the openshell launcher runs this command in one")
	}
	if !uuidPattern.MatchString(sid) {
		return fmt.Errorf("--session %q is not a session ID", sid)
	}
	if d.Getenv("ZENTRI_SESSION_ID") != sid {
		return errors.New("sandbox run: --session is not ZENTRI_SESSION_ID")
	}
	wt := d.Getenv("ZENTRI_WORKTREE")
	if wt != filepath.Clean(wt) || filepath.Dir(wt) != l.Root || strings.HasPrefix(filepath.Base(wt), ".") {
		return fmt.Errorf("sandbox run: ZENTRI_WORKTREE %q is not a directory in %s", wt, l.Root)
	}
	if _, err := os.Lstat(wt); !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("sandbox run: %s exists; a sandbox runs one session once", wt)
	}
	if err := waitFile(ctx, l.Ready, l.ReadyWait, l.Poll); err != nil {
		return fmt.Errorf("sandbox run: the launcher's uploads: %w", err)
	}
	// The launcher uploads the token before Ready.
	if _, err := local.ReadToken(d.Getenv("ZENTRI_SESSION_TOKEN_FILE")); err != nil {
		return fmt.Errorf("sandbox run: session token: %w", err)
	}

	branch, err := bundleBranch(ctx, l.Git, l.Bundle, sid)
	if err != nil {
		return err
	}
	if _, err := gitAt(ctx, l.Git, l.Root, "clone", "--quiet", "--branch", branch, "--", l.Bundle, wt); err != nil {
		return err
	}
	// The bundle is the clone's only remote, and the agent has no use for it.
	if _, err := gitAt(ctx, l.Git, wt, "remote", "remove", "origin"); err != nil {
		return err
	}
	env, err := sandboxKit(ctx, wt, l, sid, d.Getenv)
	if err != nil {
		return err
	}
	prompt, err := readPrompt(l.Prompt)
	if err != nil {
		return err
	}
	if prompt != "" {
		argv = append(slices.Clone(argv), prompt)
	}

	// The heartbeat logs from its own goroutine.
	d.Stderr = &lockedWriter{w: d.Stderr}
	beat, stopBeat := context.WithCancel(ctx)
	beaten := make(chan struct{})
	go func() {
		defer close(beaten)
		if err := d.heartbeat(beat, sid); err != nil {
			fmt.Fprintf(d.Stderr, "zentri: heartbeat: %v\n", err)
		}
	}()
	defer func() {
		stopBeat()
		<-beaten
	}()

	name := launcher.SessionName(sid)
	// The agent's pane stays once it exits, so its last screen and history
	// can be kept. The options go in the same tmux command as the session,
	// before it starts, so even an agent that exits at once leaves its pane.
	start := slices.Concat([]string{"set-option", "-g", "remain-on-exit", "on", ";",
		"set-option", "-g", "history-limit", strconv.Itoa(agentLogLines), ";"},
		launcher.NewSessionArgs(name, wt, env, argv))
	if _, err := runTool(ctx, "tmux new-session", l.Tmux, start...); err != nil {
		return fmt.Errorf("sandbox run: start the agent: %w", err)
	}
	fmt.Fprintf(d.Stderr, "zentri: the agent runs in tmux session %s, in %s on branch %s.\n", name, wt, branch)
	pane := "=" + name + ":"
	exit := ""
	for ctx.Err() == nil {
		// display-message fails once the session is gone, and says 1 and
		// the exit status once the agent has exited.
		out, err := runTool(ctx, "tmux display-message", l.Tmux, "display-message", "-p", "-t", pane, "#{pane_dead} #{pane_dead_status}")
		if err != nil {
			break
		}
		if dead, status, _ := strings.Cut(strings.TrimSpace(out), " "); dead == "1" {
			exit = status
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(l.Poll):
		}
	}
	// Bundle even when a signal ends the sandbox, so Stop can still bring
	// the branch home.
	home, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	if exit != "" {
		fmt.Fprintf(d.Stderr, "zentri: the agent exited with status %s.\n", exit)
	}
	// The agent's terminal is only a help to whoever reads why a run
	// ended, so failing to keep it does not fail the run.
	if err := keepAgentLog(home, l, pane, exit); err != nil {
		fmt.Fprintf(d.Stderr, "zentri: keep the agent's terminal: %v\n", err)
	}
	_, _ = runTool(home, "tmux kill-session", l.Tmux, "kill-session", "-t", "="+name)
	if _, err := gitAt(home, l.Git, wt, "bundle", "create", "--quiet", l.HomeBundle, "refs/heads/"+branch); err != nil {
		return fmt.Errorf("sandbox run: bundle branch %s for zt done: %w", branch, err)
	}
	// zt done cannot run git status here once this command has exited and
	// taken the sandbox with it, so it reads what git status said now.
	status, err := gitAt(home, l.Git, wt, launcher.StatusArgs...)
	if err != nil {
		return fmt.Errorf("sandbox run: list uncommitted work for zt done: %w", err)
	}
	if err := writeReplacing(l.HomeStatus, []byte(status)); err != nil {
		return fmt.Errorf("sandbox run: list uncommitted work for zt done: %w", err)
	}
	fmt.Fprintf(d.Stderr, "zentri: the agent exited, and branch %s is bundled for zt done.\n", branch)
	if status != "" {
		fmt.Fprintln(d.Stderr, "zentri: the agent left uncommitted work, and zt done refuses until it is committed or removed.")
	}
	return nil
}

// agentLogLines bounds the agent's tmux history, and so its log.
const agentLogLines = 5000

// keepAgentLog writes the agent's pane, history included, to l.HomeLog,
// with its exit status last. capture-pane without -e drops the
// terminal's escape sequences.
func keepAgentLog(ctx context.Context, l sandboxLayout, pane, exit string) error {
	out, err := runTool(ctx, "tmux capture-pane", l.Tmux, "capture-pane", "-p", "-J", "-S", "-", "-t", pane)
	if err != nil {
		return err
	}
	out = strings.TrimRight(out, "\n")
	if exit != "" {
		// remain-on-exit leaves tmux's "Pane is dead (status N, date)" as
		// the pane's last line. The line below says the same.
		if i := strings.LastIndexByte(out, '\n'); strings.HasPrefix(out[i+1:], "Pane is dead (") {
			out = strings.TrimRight(out[:i+1], "\n")
		}
		out += "\nzentri: the agent exited with status " + exit + "."
	}
	return writeReplacing(l.HomeLog, []byte(out+"\n"))
}

// writeReplacing writes b to a new file and renames it to path, so it
// replaces whatever the agent left at path, a symlink included, rather
// than writing through it.
func writeReplacing(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() { _ = os.Remove(tmp) }()
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// waitFile waits until path exists, polling every poll for up to wait.
func waitFile(ctx context.Context, path string, wait, poll time.Duration) error {
	deadline := time.Now().Add(wait)
	for {
		_, err := os.Lstat(path)
		switch {
		case err == nil:
			return nil
		case !errors.Is(err, fs.ErrNotExist):
			return err
		case time.Now().After(deadline):
			return fmt.Errorf("%s did not appear within %s", path, wait)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(poll):
		}
	}
}

// bundleBranch returns the one branch in the launcher's bundle, which must
// be the session's.
func bundleBranch(ctx context.Context, git, bundle, sid string) (string, error) {
	out, err := gitAt(ctx, git, "", "bundle", "list-heads", bundle)
	if err != nil {
		return "", err
	}
	var branches []string
	for line := range strings.Lines(out) {
		if _, ref, ok := strings.Cut(strings.TrimSpace(line), " "); ok {
			branches = append(branches, ref)
		}
	}
	if len(branches) != 1 {
		return "", fmt.Errorf("sandbox run: the bundle has %d refs, not the session's branch alone", len(branches))
	}
	branch, ok := strings.CutPrefix(branches[0], "refs/heads/")
	if !ok || !launcher.IsSessionBranch(branch, sid) {
		return "", fmt.Errorf("sandbox run: the bundle's ref %q is not session %s's branch", branches[0], short(sid))
	}
	return branch, nil
}

// sandboxKit writes the clone's .zentri: its .gitignore, the uploads
// directory, the git hooks, and session.json, whose base commit the
// pre-commit snapshot diffs against. It returns the environment that points
// git at the hooks. The rest of the kit is in the image.
func sandboxKit(ctx context.Context, wt string, l sandboxLayout, sid string, getenv func(string) string) (map[string]string, error) {
	dir := filepath.Join(wt, kit.Dir)
	if err := os.MkdirAll(filepath.Join(wt, uploadsDir), 0o700); err != nil {
		return nil, fmt.Errorf("sandbox run: %w", err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("*\n"), 0o600); err != nil {
		return nil, fmt.Errorf("sandbox run: %w", err)
	}
	g, err := kit.InstallGitHooks(ctx, wt, l.Zentri, getenv)
	if err != nil {
		return nil, fmt.Errorf("sandbox run: %w", err)
	}
	base, err := gitAt(ctx, l.Git, wt, "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	info := local.SessionInfo{SessionID: sid, Server: getenv("ZENTRI_SERVER"), BaseCommit: strings.TrimSpace(base), HooksPath: g.HooksPath}
	if err := local.WriteSessionInfo(wt, info); err != nil {
		return nil, fmt.Errorf("sandbox run: %w", err)
	}
	return g.Env, nil
}

// readPrompt returns the prompt the launcher uploaded, or "" when there is
// none.
func readPrompt(path string) (string, error) {
	fi, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "", nil
	case err != nil:
		return "", fmt.Errorf("sandbox run: prompt: %w", err)
	case !fi.Mode().IsRegular() || fi.Size() > maxPrompt:
		return "", fmt.Errorf("sandbox run: prompt %s is not a regular file of at most %d bytes", path, maxPrompt)
	}
	b, err := os.ReadFile(path) //nolint:gosec // G304: the launcher's fixed upload path.
	if err != nil {
		return "", fmt.Errorf("sandbox run: prompt: %w", err)
	}
	return string(b), nil
}

// gitAt runs git -C dir, or git in the current directory when dir is "".
func gitAt(ctx context.Context, git, dir string, args ...string) (string, error) {
	what := "git " + args[0]
	if dir != "" {
		args = append([]string{"-C", dir}, args...)
	}
	return runTool(ctx, what, git, args...)
}

// runTool runs bin with args and returns its standard output. Its error
// names the command what and carries standard error.
func runTool(ctx context.Context, what, bin string, args ...string) (string, error) {
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, bin, args...) //nolint:gosec // G204: the layout's fixed tools, and no shell.
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return "", fmt.Errorf("%s: %w: %s", what, err, msg)
		}
		return "", fmt.Errorf("%s: %w", what, err)
	}
	return stdout.String(), nil
}

// lockedWriter serializes writes from several goroutines.
type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}
