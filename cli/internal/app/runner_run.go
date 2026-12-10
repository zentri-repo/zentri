// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"zentri.dev/zentri/cli/internal/client"
	"zentri.dev/zentri/cli/internal/local"
	"zentri.dev/zentri/cli/internal/runner"
	"zentri.dev/zentri/pkg/launcher"
)

// maxRunnerToken bounds the runner's token file.
const maxRunnerToken = 4 << 10

func newRunnerRunCmd(d Deps) *cobra.Command {
	var config string
	cmd := &cobra.Command{
		Use:   "run --config FILE",
		Short: "Run this host's factory runner: lease dispatched intents and run them in OpenShell",
		Long: `Run the factory runner on this host until it is stopped (SIGINT or SIGTERM).

The runner leases dispatched intents one at a time and runs each agent
headless in an OpenShell sandbox with the run's provider attached and a
policy that lets git fetch but never push. When the agent exits, the runner
brings the branch home and pushes it from a second sandbox that holds only
the project's git provider, then reports the run done, failed or
needs_human. A run under way when the runner stops is reported failed.

--config is a JSON file:

  {
    "server": "https://zentri.example.com",
    "runner_id": "<the ID zt runner register printed>",
    "token_file": "/etc/zentri/runner.token",
    "projects": {"acme": "/srv/clones/acme"},
    "providers": ["anthropic", "github"],
    "agent_commands": {"claude": ["/opt/claude/bin/claude"]}
  }

projects maps a project's name or ID to its clone on this host; providers
are the names on this host's OpenShell gateway. token_file must be readable
by its owner only.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return d.runRunner(cmd.Context(), config)
		},
	}
	cmd.Flags().StringVar(&config, "config", "", "the runner's config `FILE`")
	_ = cmd.MarkFlagRequired("config")
	return cmd
}

func (d Deps) runRunner(ctx context.Context, path string) error {
	cfg, err := runner.LoadConfig(path)
	if err != nil {
		return err
	}
	token, err := readRunnerToken(cfg.TokenFile)
	if err != nil {
		return err
	}
	api, err := client.New(cfg.Server, token)
	if err != nil {
		return err
	}
	var o *launcher.OpenShell
	for _, l := range d.launchers() {
		if x, ok := l.(*launcher.OpenShell); ok {
			o = x
		}
	}
	if o == nil {
		return errors.New("this zt has no openshell launcher")
	}
	state, err := local.StateDir(d.Getenv)
	if err != nil {
		return err
	}
	r := &runner.Runner{Config: cfg, API: api, Sandbox: runner.OpenShellSandbox{O: o}, Stderr: d.Stderr, Now: d.Now,
		LogDir: filepath.Join(state, "runs")}
	if err := r.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		return err
	}
	return nil
}

// readRunnerToken reads the zt_r_ token from a file that only its owner
// can read.
func readRunnerToken(path string) (string, error) {
	f, err := os.Open(path) //nolint:gosec // G304: the operator's own token file.
	if err != nil {
		return "", fmt.Errorf("runner token: %w", err)
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return "", fmt.Errorf("runner token: %w", err)
	}
	if !fi.Mode().IsRegular() || fi.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("runner token: %s must be a file only its owner can read (chmod 600)", path)
	}
	b, err := io.ReadAll(io.LimitReader(f, maxRunnerToken+1))
	if err != nil {
		return "", fmt.Errorf("runner token: %w", err)
	}
	token := strings.TrimSpace(string(b))
	if len(b) > maxRunnerToken || !strings.HasPrefix(token, "zt_r_") || strings.ContainsAny(token, " \t\r\n") {
		return "", fmt.Errorf("runner token: %s does not hold a runner token (zt_r_…)", path)
	}
	return token, nil
}
