// SPDX-License-Identifier: Apache-2.0

// Package app holds the zt commands. Every command takes its outside world
// (stdio, environment, clock, launcher) from Deps, so tests run it against a
// fake coordinator and a fake launcher.
package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"zentri.dev/zentri/cli/internal/client"
	"zentri.dev/zentri/cli/internal/forge"
	"zentri.dev/zentri/cli/internal/hook"
	"zentri.dev/zentri/cli/internal/keyring"
	"zentri.dev/zentri/cli/internal/local"
	"zentri.dev/zentri/cli/internal/sandbox"
	"zentri.dev/zentri/cli/internal/stack"
	"zentri.dev/zentri/pkg/launcher"
	"zentri.dev/zentri/pkg/version"
)

// Exit codes.
const (
	ExitOK       = 0
	ExitError    = 1
	ExitDecision = 2 // the coordinator needs a choice the command could not make
	// ExitUncommitted is zt done refusing a session whose checkout holds
	// work that no commit holds.
	ExitUncommitted = 3
)

// Deps is everything a command takes from the outside world.
type Deps struct {
	Stdin             io.Reader
	Stdout, Stderr    io.Writer
	IsTTY             func() bool // whether Stdin is a terminal a person types into
	Getenv            func(string) string
	Now               func() time.Time
	Launcher          launcher.Launcher   // the default launcher
	Launchers         []launcher.Launcher // the others, which --launcher can name
	Executable        func() (string, error)
	Getwd             func() (string, error)
	Hostname          func() (string, error)
	HeartbeatInterval time.Duration
	// HookTimings bound zt hook; the zero value means hook.DefaultTimings.
	HookTimings hook.Timings
	// AgentVersion returns what `program --version` prints.
	AgentVersion func(ctx context.Context, program string) (string, error)
	// Command runs a program without a shell and returns its standard
	// output. A missing program's error wraps exec.ErrNotFound.
	Command func(ctx context.Context, program string, args ...string) (string, error)
	// Spawn starts a program without a shell and does not wait for it.
	Spawn func(argv []string) error
	// Sleep waits, or returns early with an error when ctx ends.
	Sleep func(ctx context.Context, t time.Duration) error
	// Sandbox finds the sandbox marker; the zero value finds none.
	Sandbox sandbox.Marker
	// Forge returns the forge that serves a git remote URL, for zt done
	// --pr.
	Forge func(remoteURL string) (forge.Forge, error)
	// Keyring is the OS keychain that holds the user token; nil means this
	// machine has none, and the token stays in the config file.
	Keyring keyring.Keyring
	// Docker runs the docker CLI, for the coordinator that zt quickstart and
	// zt demo start.
	Docker stack.Docker
}

// SystemDeps returns the real outside world.
func SystemDeps() Deps {
	return Deps{
		Stdin:  os.Stdin,
		Stdout: os.Stdout,
		Stderr: os.Stderr,
		// A character-device check would count /dev/null as a terminal.
		IsTTY:             func() bool { return term.IsTerminal(int(os.Stdin.Fd())) },
		Getenv:            os.Getenv,
		Now:               time.Now,
		Launcher:          launcher.NewLocalDev(),
		Launchers:         []launcher.Launcher{launcher.NewOpenShell()},
		Executable:        os.Executable,
		Getwd:             os.Getwd,
		Hostname:          os.Hostname,
		HeartbeatInterval: time.Minute,
		AgentVersion:      agentVersion,
		Command:           runCommand,
		Spawn:             spawn,
		Sleep:             sleep,
		Sandbox:           sandbox.System(),
		Forge: func(remoteURL string) (forge.Forge, error) {
			return forge.For(remoteURL, forge.Env{Getenv: os.Getenv, LookPath: exec.LookPath})
		},
		Keyring: keyring.System(os.Getenv),
		Docker:  stack.SystemDocker,
	}
}

// agentVersion runs `program --version` without a shell and returns its
// standard output.
func agentVersion(ctx context.Context, program string) (string, error) {
	return runCommand(ctx, program, "--version")
}

// runCommand runs program without a shell, for at most 10 seconds, and
// returns its standard output. A failed run's error carries the first line
// of its standard error.
func runCommand(ctx context.Context, program string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, args...) //nolint:gosec // G204: a program the person chose to run, and no shell.
	// A child that keeps the output open cannot hold zt past the timeout.
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			if line, _, _ := strings.Cut(strings.TrimSpace(string(exit.Stderr)), "\n"); line != "" {
				err = fmt.Errorf("%w: %s", err, line)
			}
		}
		return "", fmt.Errorf("run %s: %w", strings.Join(append([]string{program}, args...), " "), err)
	}
	return string(out), nil
}

// NewRoot builds the command tree. name is "zt" or "zentri".
func NewRoot(name string, d Deps) *cobra.Command {
	root := &cobra.Command{
		Use:           name,
		Short:         "Coordinate parallel AI coding agents",
		Long:          "zentri (alias zt) talks to a Zentri coordinator to dedupe intents, claim files and launch sandboxed agent sessions.",
		Version:       version.Version,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.SetVersionTemplate(version.String("zentri") + "\n")
	root.SetIn(d.Stdin)
	root.SetOut(d.Stdout)
	root.SetErr(d.Stderr)
	root.AddCommand(
		&cobra.Command{
			Use:   "version",
			Short: "Print version information",
			Args:  cobra.NoArgs,
			Run: func(cmd *cobra.Command, _ []string) {
				fmt.Fprintln(cmd.OutOrStdout(), version.String("zentri"))
			},
		},
		newQuickstartCmd(d),
		newDemoCmd(d),
		newNewCmd(d),
		newJoinCmd(d),
		newLoginCmd(d),
		newLogoutCmd(d),
		newStartCmd(d),
		newHeartbeatCmd(d),
		newLsCmd(d),
		newAttachCmd(d),
		newStatusCmd(d),
		newDoneCmd(d),
		newQuestionsCmd(d),
		newDecisionsCmd(d),
		newContextCmd(d),
		newSlackCmd(d),
		newAdminCmd(d),
		newStatsCmd(d),
		newUsersCmd(d),
		newProjectsCmd(d),
		newRouterCmd(d),
		newTriggerCmd(d),
		newDispatchCmd(d),
		newRunnerCmd(d),
		newRetroCmd(d),
		newAutomergeCmd(d),
		newUploadCmd(d),
		newMCPCmd(d),
		newHookCmd(d),
		newDoctorCmd(d),
		newKitCmd(d),
		newSandboxCmd(d),
	)
	return root
}

// ExitCode maps a command error to the process exit code.
func ExitCode(err error) int {
	if err == nil {
		return ExitOK
	}
	var e *exitError
	if errors.As(err, &e) {
		return e.code
	}
	return ExitError
}

type exitError struct {
	code int
	err  error
}

func (e *exitError) Error() string { return e.err.Error() }
func (e *exitError) Unwrap() error { return e.err }

func decisionNeeded(format string, args ...any) error {
	return &exitError{code: ExitDecision, err: fmt.Errorf(format, args...)}
}

// connection is a loaded config and a client that carries its user token.
type connection struct {
	cfg  local.Login
	api  *client.Client
	path string // the config file
}

func (d Deps) connect() (connection, error) {
	path, err := local.ConfigPath(d.Getenv)
	if err != nil {
		return connection{}, err
	}
	tokens, err := d.tokens()
	if err != nil {
		return connection{}, err
	}
	cfg, err := tokens.Load(path)
	if err != nil {
		return connection{}, err
	}
	api, err := client.New(cfg.Server, cfg.Token)
	if err != nil {
		return connection{}, fmt.Errorf("config %s: %w", path, err)
	}
	return connection{cfg: cfg, api: api, path: path}, nil
}

// tokens keeps the user token where ZENTRI_TOKEN_STORE says.
func (d Deps) tokens() (local.Tokens, error) {
	policy, err := local.ParseTokenPolicy(d.Getenv("ZENTRI_TOKEN_STORE"))
	if err != nil {
		return local.Tokens{}, err
	}
	return local.Tokens{Policy: policy, Keyring: d.Keyring}, nil
}

// tokenPlace says where a login keeps its token, never the token itself.
func tokenPlace(l local.Login, path string) string {
	if l.TokenStore == local.TokenInKeychain {
		return fmt.Sprintf("the OS keychain (service %s, account %s)", local.KeychainService, local.KeychainAccount(l.Server, l.Handle))
	}
	return fmt.Sprintf("%s (mode 0600)", path)
}

// project resolves --project, then ZENTRI_PROJECT, then the config default,
// by name or ID.
func (d Deps) project(ctx context.Context, c connection, flag string) (client.Project, error) {
	want := flag
	if want == "" {
		want = d.Getenv("ZENTRI_PROJECT")
	}
	if want == "" {
		want = c.cfg.Project
	}
	projects, err := c.api.Projects(ctx)
	if err != nil {
		return client.Project{}, err
	}
	names := make([]string, 0, len(projects))
	for _, p := range projects {
		if want != "" && (p.Name == want || strings.EqualFold(p.ID, want)) {
			return p, nil
		}
		names = append(names, client.Clean(p.Name))
	}
	known := "the org has no projects yet"
	if len(names) > 0 {
		known = "known projects: " + strings.Join(names, ", ")
	}
	if want == "" {
		return client.Project{}, fmt.Errorf("no project chosen; pass --project NAME, set ZENTRI_PROJECT, or run zt login --project NAME (%s)", known)
	}
	return client.Project{}, fmt.Errorf("project %q not found (%s)", want, known)
}

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// short is the display form of an ID: its last 8 hex characters. Server IDs
// are UUIDv7, whose leading characters are a timestamp and collide for
// objects made together; the tail is random. The launcher names tmux
// sessions and branches the same way. It is safe to print.
func short(id string) string {
	if len(id) < 8 {
		return client.Clean(id)
	}
	return strings.ToLower(client.Clean(id[len(id)-8:]))
}

func shortPtr(id *string) string {
	if id == nil {
		return "-"
	}
	return short(*id)
}

// pickRecord finds a local session. With arg, it matches the full ID or a
// unique suffix of at least 4 characters among every record. Without arg,
// exactly one record must pass keep.
func pickRecord(recs []local.Record, arg string, keep func(local.Record) bool, verb string) (local.Record, error) {
	if arg != "" {
		arg = strings.ToLower(arg)
		var hits []local.Record
		for _, r := range recs {
			id := strings.ToLower(r.SessionID)
			if id == arg || (len(arg) >= 4 && strings.HasSuffix(id, arg)) {
				hits = append(hits, r)
			}
		}
		switch len(hits) {
		case 1:
			return hits[0], nil
		case 0:
			return local.Record{}, fmt.Errorf("no session %q was started on this machine", arg)
		}
		return local.Record{}, fmt.Errorf("%q matches %d local sessions; give more of the ID", arg, len(hits))
	}
	var hits []local.Record
	for _, r := range recs {
		if keep(r) {
			hits = append(hits, r)
		}
	}
	switch len(hits) {
	case 1:
		return hits[0], nil
	case 0:
		return local.Record{}, errors.New("no live session was started on this machine; start one with zt start")
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d live sessions on this machine; name one with zt %s SESSION:", len(hits), verb)
	for _, r := range hits {
		fmt.Fprintf(&b, "\n  %s  %s", short(r.SessionID), r.Summary)
	}
	return local.Record{}, errors.New(b.String())
}

func live(r local.Record) bool { return r.State != local.StateDone }

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// truncate shortens s to n runes and makes it safe to print.
func truncate(s string, n int) string {
	s = strings.Join(strings.Fields(client.Clean(s)), " ")
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

// splitWords splits a command line the way a POSIX shell splits words, with
// single quotes, double quotes and backslash escapes. It expands nothing.
func splitWords(s string) ([]string, error) {
	var (
		words   []string
		cur     strings.Builder
		inWord  bool
		quote   rune
		escaped bool
	)
	for _, r := range s {
		switch {
		case escaped:
			cur.WriteRune(r)
			escaped = false
		case quote == '\'':
			if r == '\'' {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case quote == '"':
			switch r {
			case '"':
				quote = 0
			case '\\':
				escaped = true
			default:
				cur.WriteRune(r)
			}
		case r == '\\':
			escaped, inWord = true, true
		case r == '\'' || r == '"':
			quote, inWord = r, true
		case unicode.IsSpace(r):
			if inWord {
				words = append(words, cur.String())
				cur.Reset()
				inWord = false
			}
		default:
			cur.WriteRune(r)
			inWord = true
		}
	}
	if quote != 0 || escaped {
		return nil, fmt.Errorf("agent command %q has an unterminated quote or a trailing backslash", s)
	}
	if inWord {
		words = append(words, cur.String())
	}
	if len(words) == 0 {
		return nil, errors.New("agent command is empty")
	}
	return words, nil
}
