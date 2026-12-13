// SPDX-License-Identifier: Apache-2.0

package launcher

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Errors that callers can branch on.
var (
	ErrInvalidSpec = errors.New("launcher: invalid spec")
	ErrNotGitRepo  = errors.New("launcher: not inside a git repository")
	ErrNoCommits   = errors.New("launcher: the repository has no commits, and a session starts from the checked-out one; make a first commit")
	// ErrTokenInSpec means a Spec value looks like a Zentri token. Tokens
	// never go in argv or the tmux environment, because both show in the
	// process table (threat T8). Write the token to a 0600 file and put the
	// file's path in Env instead.
	ErrTokenInSpec = errors.New("launcher: spec value looks like a Zentri token")
)

const (
	localDevName    = "local-dev"
	localDevWarning = "INSECURE: local-dev runs the agent directly on this machine with your user's permissions. " +
		"There is no sandbox and no egress policy, so the agent can read and change anything you can and reach any host. " +
		"Use local-dev only with repositories and agents you trust, or start the session with --launcher openshell."
	sidecarWindow = "zentri"
)

var (
	uuidPattern   = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	envKeyPattern = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)
	// ztinv_ invite tokens are secrets too; the server's log redactor matches them.
	tokenPattern = regexp.MustCompile(`(zt_[usairb]_|ztinv_|ztjoin_)[A-Za-z0-9_-]{8,}`)
	namePattern  = regexp.MustCompile(`^zentri-[0-9a-f]{8}$`)
	slugJunk     = regexp.MustCompile(`[^a-z0-9]+`)
)

// LocalDev runs the agent unsandboxed in a git worktree and a detached tmux
// session (tmux 3.2 or later) on this machine. NewLocalDev fills the defaults.
type LocalDev struct {
	WorktreeRoot   string // default: $ZENTRI_WORKTREE_ROOT, else $XDG_DATA_HOME/zentri/worktrees, else ~/.local/share/zentri/worktrees
	Tmux           string // default: $ZENTRI_TMUX, else "tmux"
	Git            string // default "git"
	Stdin          io.Reader
	Stdout, Stderr io.Writer // for Attach; default os.Std*
}

var _ Launcher = (*LocalDev)(nil)

// NewLocalDev returns a LocalDev configured from the environment.
func NewLocalDev() *LocalDev {
	return &LocalDev{
		WorktreeRoot: defaultWorktreeRoot(),
		Tmux:         cmp.Or(os.Getenv("ZENTRI_TMUX"), "tmux"),
		Git:          "git",
		Stdin:        os.Stdin,
		Stdout:       os.Stdout,
		Stderr:       os.Stderr,
	}
}

func defaultWorktreeRoot() string {
	if dir := os.Getenv("ZENTRI_WORKTREE_ROOT"); dir != "" {
		return dir
	}
	// The XDG spec says to ignore a relative XDG_DATA_HOME.
	if dir := os.Getenv("XDG_DATA_HOME"); filepath.IsAbs(dir) {
		return filepath.Join(dir, "zentri", "worktrees")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "" // Launch reports the missing root.
	}
	return filepath.Join(home, ".local", "share", "zentri", "worktrees")
}

// Name returns "local-dev".
func (l *LocalDev) Name() string { return localDevName }

// Warning returns the insecure-launcher warning.
func (l *LocalDev) Warning() string { return localDevWarning }

// Launch creates a worktree on a new branch from HEAD, runs s.Prepare in it,
// and starts the agent in a detached tmux session. If Prepare or tmux fails,
// Launch removes the worktree and the branch again.
func (l *LocalDev) Launch(ctx context.Context, s Spec) (Handle, error) {
	id, err := checkSpec(s)
	if err != nil {
		return Handle{}, err
	}
	top, h, err := createWorktree(ctx, l.Git, l.WorktreeRoot, s, id, localDevName)
	if err != nil {
		return Handle{}, err
	}
	// A canceled ctx must not stop the cleanup.
	final, err := prepare(ctx, s, h.Worktree)
	if err != nil {
		return Handle{}, errors.Join(err, l.rollback(context.WithoutCancel(ctx), top, h))
	}
	if err := l.startTmux(ctx, final, h); err != nil {
		return Handle{}, errors.Join(fmt.Errorf("launcher: %w", err), l.rollback(context.WithoutCancel(ctx), top, h))
	}
	return h, nil
}

// createWorktree makes the worktree and branch that every launcher gives a
// session: branch zentri/<slug>-<id> from HEAD, checked out under
// <root>/<repo>/<slug>-<id>. It returns the repository's top directory and
// a Handle with Launcher, Name, Worktree, Branch and Base set.
func createWorktree(ctx context.Context, gitBin, worktreeRoot string, s Spec, id, launcherName string) (string, Handle, error) {
	if worktreeRoot == "" {
		return "", Handle{}, errors.New("launcher: no worktree root; set ZENTRI_WORKTREE_ROOT")
	}
	// git -C and tmux -c would resolve a relative root against other directories.
	root, err := filepath.Abs(worktreeRoot)
	if err != nil {
		return "", Handle{}, fmt.Errorf("launcher: worktree root: %w", err)
	}
	top, err := gitIn(ctx, gitBin, s.RepoDir, "rev-parse", "--show-toplevel")
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return "", Handle{}, fmt.Errorf("%w: %s: %w", ErrNotGitRepo, s.RepoDir, err)
		}
		return "", Handle{}, fmt.Errorf("launcher: %w", err)
	}
	// Quiet, git exits 1 with no message when HEAD names no commit yet.
	if _, err := gitIn(ctx, gitBin, top, "rev-parse", "--verify", "--quiet", "HEAD^{commit}"); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 {
			return "", Handle{}, fmt.Errorf("%w: %s", ErrNoCommits, top)
		}
		return "", Handle{}, fmt.Errorf("launcher: %w", err)
	}

	leaf := sanitizeSlug(s.Slug) + "-" + id
	h := Handle{
		Launcher: launcherName,
		Name:     "zentri-" + id,
		Worktree: filepath.Join(root, filepath.Base(top), leaf),
		Branch:   "zentri/" + leaf,
	}
	if _, err := gitIn(ctx, gitBin, top, "check-ref-format", "--branch", h.Branch); err != nil {
		return "", Handle{}, fmt.Errorf("launcher: branch %q: %w", h.Branch, err)
	}
	switch _, err := os.Lstat(h.Worktree); {
	case err == nil:
		return "", Handle{}, fmt.Errorf("launcher: worktree %s: %w", h.Worktree, fs.ErrExist)
	case !errors.Is(err, fs.ErrNotExist):
		return "", Handle{}, fmt.Errorf("launcher: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(h.Worktree), 0o700); err != nil {
		return "", Handle{}, fmt.Errorf("launcher: %w", err)
	}
	// On a detached HEAD there is no branch to name as the base.
	h.Base, _ = gitIn(ctx, gitBin, top, "symbolic-ref", "--quiet", "--short", "HEAD")
	if _, err := gitIn(ctx, gitBin, top, "worktree", "add", "-b", h.Branch, h.Worktree, "HEAD"); err != nil {
		return "", Handle{}, fmt.Errorf("launcher: %w", err)
	}
	return top, h, nil
}

// removeWorktree undoes createWorktree.
func removeWorktree(ctx context.Context, gitBin, top string, h Handle) error {
	_, werr := gitIn(ctx, gitBin, top, "worktree", "remove", "--force", h.Worktree)
	_, berr := gitIn(ctx, gitBin, top, "branch", "-D", h.Branch)
	if err := errors.Join(werr, berr); err != nil {
		return fmt.Errorf("launcher: rollback left %s or branch %s behind: %w", h.Worktree, h.Branch, err)
	}
	return nil
}

// prepare runs s.Prepare in the worktree and returns s with the agent's
// final Env and AgentCommand, checked again.
func prepare(ctx context.Context, s Spec, worktree string) (Spec, error) {
	var env map[string]string
	var args []string
	if s.Prepare != nil {
		var err error
		if env, args, err = s.Prepare(ctx, worktree); err != nil {
			return Spec{}, fmt.Errorf("launcher: prepare the worktree: %w", err)
		}
	}
	merged := make(map[string]string)
	maps.Copy(merged, s.Env)
	for _, k := range slices.Sorted(maps.Keys(env)) {
		if _, ok := merged[k]; ok {
			return Spec{}, fmt.Errorf("%w: Prepare sets Env key %q again", ErrInvalidSpec, k)
		}
		merged[k] = env[k]
	}
	final := s
	final.Env = merged
	final.AgentCommand = slices.Concat(s.AgentCommand, args)
	if s.Prompt != "" {
		final.AgentCommand = append(final.AgentCommand, s.Prompt)
	}
	final.Prompt, final.Prepare = "", nil
	if _, err := checkSpec(final); err != nil {
		return Spec{}, err
	}
	return final, nil
}

// checkSpec validates s before Launch changes anything and returns the
// session's short ID.
func checkSpec(s Spec) (string, error) {
	if !uuidPattern.MatchString(s.SessionID) {
		return "", fmt.Errorf("%w: SessionID %q is not a UUID", ErrInvalidSpec, s.SessionID)
	}
	if len(s.AgentCommand) == 0 || s.AgentCommand[0] == "" {
		return "", fmt.Errorf("%w: AgentCommand is empty", ErrInvalidSpec)
	}
	if len(s.Sidecar) > 0 && s.Sidecar[0] == "" {
		return "", fmt.Errorf("%w: Sidecar names no program", ErrInvalidSpec)
	}
	keys := slices.Sorted(maps.Keys(s.Env))
	for _, k := range keys {
		if !envKeyPattern.MatchString(k) {
			return "", fmt.Errorf("%w: Env key %q must match %s", ErrInvalidSpec, k, envKeyPattern)
		}
	}
	// The error names where the token is, never the token.
	if tokenPattern.MatchString(s.Slug) {
		return "", fmt.Errorf("%w: Slug", ErrTokenInSpec)
	}
	for _, k := range keys {
		if tokenPattern.MatchString(s.Env[k]) {
			return "", fmt.Errorf("%w: Env[%s]", ErrTokenInSpec, k)
		}
	}
	for i, a := range s.AgentCommand {
		if tokenPattern.MatchString(a) {
			return "", fmt.Errorf("%w: AgentCommand[%d]", ErrTokenInSpec, i)
		}
	}
	if tokenPattern.MatchString(s.Prompt) {
		return "", fmt.Errorf("%w: Prompt", ErrTokenInSpec)
	}
	for i, a := range s.Sidecar {
		if tokenPattern.MatchString(a) {
			return "", fmt.Errorf("%w: Sidecar[%d]", ErrTokenInSpec, i)
		}
	}
	return strings.ToLower(s.SessionID[len(s.SessionID)-8:]), nil
}

// sanitizeSlug turns a ticket ref or task text into a name that is safe in a
// branch and a path.
func sanitizeSlug(s string) string {
	s = strings.Trim(slugJunk.ReplaceAllString(strings.ToLower(s), "-"), "-")
	if len(s) > 40 {
		s = strings.TrimRight(s[:40], "-")
	}
	return cmp.Or(s, "task")
}

func (l *LocalDev) startTmux(ctx context.Context, s Spec, h Handle) error {
	env := sessionEnv(s, h.Worktree)
	if err := l.tmux(ctx, NewSessionArgs(h.Name, h.Worktree, env, s.AgentCommand)...); err != nil {
		return err
	}
	if len(s.Sidecar) == 0 {
		return nil
	}
	// An empty window name after the colon means the next free index.
	sidecar := slices.Concat([]string{"new-window", "-d", "-t", target(h) + ":", "-n", sidecarWindow, "-c", tmuxDir(h.Worktree)},
		envArgs(env), []string{"--"}, execArgv(s.Sidecar))
	if err := l.tmux(ctx, sidecar...); err != nil {
		return errors.Join(err, l.Stop(context.WithoutCancel(ctx), h))
	}
	return nil
}

// NewSessionArgs returns the tmux arguments that start argv, detached, in a
// new session called name, in directory dir, with env. local-dev starts its
// agents with them, and so does `zentri sandbox run` in a sandbox.
func NewSessionArgs(name, dir string, env map[string]string, argv []string) []string {
	return slices.Concat([]string{"new-session", "-d", "-s", name, "-c", tmuxDir(dir)}, envArgs(env), []string{"--"}, execArgv(argv))
}

// tmuxDir escapes dir for -c, where tmux expands formats and "##" is a
// literal '#'.
func tmuxDir(dir string) string { return strings.ReplaceAll(dir, "#", "##") }

// sessionEnv is the agent's environment: the spec's, with the launcher's own
// keys winning.
func sessionEnv(s Spec, worktree string) map[string]string {
	env := make(map[string]string)
	maps.Copy(env, s.Env)
	env["ZENTRI_SESSION_ID"] = s.SessionID
	env["ZENTRI_WORKTREE"] = worktree
	return env
}

// envArgs returns the -e pairs sorted by key, so the argv is deterministic.
func envArgs(env map[string]string) []string {
	var flags []string
	for _, k := range slices.Sorted(maps.Keys(env)) {
		flags = append(flags, "-e", k+"="+env[k])
	}
	return flags
}

// execArgv keeps argv literal. tmux runs a lone argument through its default
// shell with -c and execs two or more directly, so a lone argument goes
// through env(1).
func execArgv(argv []string) []string {
	if len(argv) == 1 {
		return []string{"/usr/bin/env", "--", argv[0]}
	}
	return argv
}

// target makes tmux match the session name exactly, not as a prefix or glob.
func target(h Handle) string { return "=" + h.Name }

func (l *LocalDev) rollback(ctx context.Context, top string, h Handle) error {
	return removeWorktree(ctx, l.Git, top, h)
}

// Attach runs tmux attach-session on the LocalDev's stdio. Inside tmux it
// runs switch-client instead, because attach-session refuses to nest.
func (l *LocalDev) Attach(ctx context.Context, h Handle) error {
	if err := checkHandle(h); err != nil {
		return err
	}
	sub := "attach-session"
	if os.Getenv("TMUX") != "" {
		sub = "switch-client"
	}
	cmd := command(ctx, l.Tmux, sub, "-t", target(h))
	cmd.Stdin, cmd.Stdout, cmd.Stderr = l.Stdin, l.Stdout, l.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("launcher: tmux %s: %w", sub, err)
	}
	return nil
}

// Alive reports whether the tmux session exists.
func (l *LocalDev) Alive(ctx context.Context, h Handle) (bool, error) {
	if err := checkHandle(h); err != nil {
		return false, err
	}
	err := l.tmux(ctx, "has-session", "-t", target(h))
	var exit *exec.ExitError
	switch {
	case err == nil:
		return true, nil
	case errors.As(err, &exit) && ctx.Err() == nil:
		// has-session exits 1 both for a missing session and when no server runs.
		return false, nil
	}
	return false, fmt.Errorf("launcher: %w", err)
}

// Uncommitted runs git status in the worktree. A removed worktree holds
// nothing.
func (l *LocalDev) Uncommitted(ctx context.Context, h Handle) ([]Change, error) {
	if err := checkHandle(h); err != nil {
		return nil, err
	}
	if _, err := os.Lstat(h.Worktree); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return gitStatus(ctx, l.Git, h.Worktree)
}

// Stop kills the tmux session and keeps the worktree and the branch, which
// zt done --push pushes.
func (l *LocalDev) Stop(ctx context.Context, h Handle) error {
	if err := checkHandle(h); err != nil {
		return err
	}
	err := l.tmux(ctx, "kill-session", "-t", target(h))
	if err == nil {
		return nil
	}
	// kill-session exits 1 for a gone session and for a real failure alike.
	if alive, aerr := l.Alive(ctx, h); aerr == nil && !alive {
		return nil
	}
	return fmt.Errorf("launcher: %w", err)
}

// checkHandle rejects a handle from another launcher or a corrupted state
// file, so Stop never kills a session that Launch did not name.
func checkHandle(h Handle) error {
	if h.Launcher != localDevName || !namePattern.MatchString(h.Name) {
		return fmt.Errorf("launcher: not a local-dev handle (launcher %q, name %q)", h.Launcher, h.Name)
	}
	return nil
}

// gitIn runs git -C dir and returns stdout without its final newline.
func gitIn(ctx context.Context, gitBin, dir string, args ...string) (string, error) {
	return run(ctx, "git "+args[0], gitBin, append([]string{"-C", dir}, args...))
}

// tmux runs one tmux command. tmux's parser ends a command at an argument
// that ends in ';' and reads "\;" as a literal ';', so such arguments get the
// backslash.
func (l *LocalDev) tmux(ctx context.Context, args ...string) error {
	quoted := make([]string, len(args))
	for i, a := range args {
		if strings.HasSuffix(a, ";") {
			a = a[:len(a)-1] + `\;`
		}
		quoted[i] = a
	}
	_, err := run(ctx, "tmux "+args[0], l.Tmux, quoted)
	return err
}

// run puts the command's trimmed stderr in its error.
func run(ctx context.Context, label, bin string, args []string) (string, error) {
	var stdout, stderr bytes.Buffer
	cmd := command(ctx, bin, args...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return "", fmt.Errorf("%s: %w: %s", label, err, msg)
		}
		return "", fmt.Errorf("%s: %w", label, err)
	}
	return strings.TrimSuffix(stdout.String(), "\n"), nil
}

func command(ctx context.Context, bin string, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, bin, args...) //nolint:gosec // G204: an argv from LocalDev and a checked Spec, never a shell string.
}
