// SPDX-License-Identifier: Apache-2.0

package app

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"zentri.dev/zentri/adapters"
	"zentri.dev/zentri/cli/internal/sandbox"
)

func newKitCmd(d Deps) *cobra.Command {
	kit := &cobra.Command{
		Use:    "kit",
		Short:  "Render the agent kits (sandbox images run this)",
		Hidden: true,
		Args:   cobra.NoArgs,
	}
	var target, agent, out string
	render := &cobra.Command{
		Use:   "render --target sandbox --agent AGENT --out DIR",
		Short: "Write an agent's kit as the managed config of a sandbox image",
		Long: `render writes AGENT's kit under DIR/etc as the managed config that the agent
cannot override, and the sandbox marker DIR/etc/zentri/sandbox. A sandbox
image runs it as root at build time with --out /, so every file is owned by
root, and the OpenShell policy makes /etc read-only. AGENT is claude-code,
codex, opencode or stub; stub gets only the marker. The files hold no
secret: the session comes from the sandbox's environment.`,
		Example: `  zentri kit render --target sandbox --agent claude-code --out /`,
		Args:    cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			return d.kitRender(target, agent, out)
		},
	}
	render.Flags().StringVar(&target, "target", "", "where the kit runs; only sandbox")
	render.Flags().StringVar(&agent, "agent", "", "claude-code, codex, opencode or stub")
	render.Flags().StringVar(&out, "out", "", "the root to write etc/ under")
	for _, f := range []string{"target", "agent", "out"} {
		_ = render.MarkFlagRequired(f)
	}
	kit.AddCommand(render)
	return kit
}

func (d Deps) kitRender(target, agent, out string) error {
	if target != "sandbox" {
		return fmt.Errorf("kit render: unknown --target %q; the only target is sandbox", target)
	}
	files, err := adapters.Managed(agent)
	if err != nil {
		return err
	}
	files = append(files, adapters.File{Path: "etc/zentri/sandbox", Data: []byte(sandbox.MarkerText)})
	root, err := filepath.Abs(out)
	if err != nil {
		return err
	}
	for _, f := range files {
		dest := filepath.Join(root, filepath.FromSlash(f.Path))
		if err := writeKitFile(dest, f.Data); err != nil {
			return fmt.Errorf("kit render: %w", err)
		}
		fmt.Fprintln(d.Stdout, dest)
	}
	return nil
}

// writeKitFile writes data to dest with mode 0644, in directories with
// mode 0755, so that only the owner can change them whatever the umask.
// It refuses to write through a symlink.
func writeKitFile(dest string, data []byte) error {
	if err := mkdirs(filepath.Dir(dest)); err != nil {
		return err
	}
	if fi, err := os.Lstat(dest); err == nil && !fi.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", dest)
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.WriteFile(dest, data, 0o644); err != nil { //nolint:gosec // G306: managed config is world-readable and holds no secret.
		return err
	}
	return os.Chmod(dest, 0o644) //nolint:gosec // G302: as above.
}

// mkdirs creates dir and its missing parents with mode 0755. It leaves a
// directory that already exists, such as /etc, as it is.
func mkdirs(dir string) error {
	if fi, err := os.Stat(dir); err == nil {
		if !fi.IsDir() {
			return fmt.Errorf("%s is not a directory", dir)
		}
		return nil
	}
	if parent := filepath.Dir(dir); parent != dir {
		if err := mkdirs(parent); err != nil {
			return err
		}
	}
	if err := os.Mkdir(dir, 0o755); err != nil { //nolint:gosec // G301: managed config directories are world-readable.
		return err
	}
	return os.Chmod(dir, 0o755) //nolint:gosec // G302: managed config directories are world-readable.
}
