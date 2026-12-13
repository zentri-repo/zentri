// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"zentri.dev/zentri/cli/internal/client"
	"zentri.dev/zentri/cli/internal/local"
	"zentri.dev/zentri/cli/internal/stack"
	"zentri.dev/zentri/pkg/version"
)

const helloTemplate = "hello-world"

type quickstartOpts struct{ handle, image, dir string }

func newQuickstartCmd(d Deps) *cobra.Command {
	var o quickstartOpts
	cmd := &cobra.Command{
		Use:   "quickstart",
		Short: "Start a coordinator on this machine and create a first project",
		Long: `Go from nothing to a first task. zt quickstart:

  1. starts a coordinator and its database in Docker, on this machine only
  2. logs you in to it as its admin
  3. creates the hello-world project in a new folder

It needs Docker with Compose v2. Run it again at any time: it keeps your data
and your files, and starts the coordinator if it is stopped.

It stops before it changes anything if you are logged in to another
coordinator. Set ZENTRI_CONFIG to another file to use both.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return d.quickstart(cmd.Context(), o)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.handle, "handle", "", "your handle (default your user name on this machine)")
	f.StringVar(&o.dir, "dir", helloTemplate, "folder for the hello-world project")
	addImageFlag(cmd, &o.image)

	stop := &cobra.Command{
		Use:   "stop",
		Short: "Stop the quickstart coordinator and keep its data",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return d.quickstartStop(cmd.Context())
		},
	}
	var yes bool
	del := &cobra.Command{
		Use:   "delete",
		Short: "Delete the quickstart coordinator and all its data",
		Long: `Stop the quickstart coordinator, delete its database and settings, and remove
your login to it. Your project folders stay. This cannot be undone.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return d.quickstartDelete(cmd.Context(), yes)
		},
	}
	del.Flags().BoolVar(&yes, "yes", false, "confirm the deletion")
	cmd.AddCommand(stop, del)
	return cmd
}

func addImageFlag(cmd *cobra.Command, image *string) {
	cmd.Flags().StringVar(image, "image", "", "coordinator image (default the release that matches this zt)")
}

var releasedVersion = regexp.MustCompile(`^v?(\d+\.\d+\.\d+(?:-rc\.\d+)?)$`)

// serverImage is the coordinator image that matches this zt. A build from
// source has no published one, so it uses the image that make dev builds.
func serverImage(flag string) string {
	if flag != "" {
		return flag
	}
	if m := releasedVersion.FindStringSubmatch(version.Version); m != nil {
		return "ghcr.io/zentri-repo/zentri-server:" + m[1]
	}
	return "zentri-server:dev"
}

func (d Deps) stack(name string) (stack.Stack, error) {
	dir, err := local.StateDir(d.Getenv)
	if err != nil {
		return stack.Stack{}, err
	}
	return stack.Stack{Dir: filepath.Join(dir, name), Project: "zentri-" + name, Docker: d.Docker}, nil
}

func (d Deps) quickstart(ctx context.Context, o quickstartOpts) error {
	if o.handle == "" {
		o.handle = d.defaultHandle()
	}
	t, err := findTemplate(helloTemplate)
	if err != nil {
		return err
	}
	dir, err := d.abs(o.dir)
	if err != nil {
		return err
	}
	s, err := d.stack("quickstart")
	if err != nil {
		return err
	}
	saved, err := d.savedServer()
	if err != nil {
		return err
	}
	if saved != "" {
		if url, err := s.URL(); err != nil || url != saved {
			return fmt.Errorf("you are logged in to %s, and zt quickstart would replace that login; to use both, set ZENTRI_CONFIG to a new file and run it again", saved)
		}
	}
	if err := s.Ready(ctx); err != nil {
		return err
	}

	image := serverImage(o.image)
	fmt.Fprintf(d.Stdout, "1. Starting a coordinator from %s. The first run downloads it.\n", image)
	if err := s.Write(ctx, image); err != nil {
		if errors.Is(err, stack.ErrOrphanedData) {
			return fmt.Errorf("%w; zt quickstart delete --yes removes it", err)
		}
		return err
	}
	if err := s.Up(ctx); err != nil {
		return err
	}
	url, err := s.URL()
	if err != nil {
		return err
	}
	fmt.Fprintf(d.Stdout, "   It runs at %s, for this machine only.\n", url)

	if err := d.quickstartLogin(ctx, s, url, saved, o.handle); err != nil {
		return err
	}

	fmt.Fprint(d.Stdout, "3. ")
	switch err := emptyFolder(dir); {
	case errors.Is(err, errNotEmpty):
		fmt.Fprintf(d.Stdout, "Keeping %s as it is.\n", dir)
	case err != nil:
		return err
	default:
		if err := writeTemplate(ctx, t, dir, helloTemplate); err != nil {
			return err
		}
		fmt.Fprintf(d.Stdout, "Created the hello-world project in %s.\n", dir)
	}

	d.printTasks(t, dir, helloTemplate)
	fmt.Fprint(d.Stdout, "\nAgents started this way run as you, with no sandbox. See https://docs.zentri.dev/getting-started/quickstart/#limitations\n")
	d.printMissing(ctx)
	fmt.Fprint(d.Stdout, "\nOther starters: zt new    Stop: zt quickstart stop    Delete: zt quickstart delete\n")
	return nil
}

// quickstartLogin logs the person in unless a saved login still works.
func (d Deps) quickstartLogin(ctx context.Context, s stack.Stack, url, saved, handle string) error {
	if saved != "" {
		c, err := d.connect()
		if err != nil {
			return err
		}
		me, err := c.api.Me(ctx)
		if err != nil {
			return fmt.Errorf("your saved login to %s does not work; zt quickstart delete --yes starts over: %w", url, err)
		}
		fmt.Fprintf(d.Stdout, "2. You are logged in as @%s.\n", client.Clean(me.Handle))
		return ensureProject(ctx, c.api, helloTemplate)
	}
	logs, err := s.Logs(ctx)
	if err != nil {
		return err
	}
	quiet := d
	quiet.Stdin, quiet.Stdout, quiet.IsTTY = logs, io.Discard, func() bool { return false }
	if err := quiet.bootstrap(ctx, bootstrapOpts{server: url, handle: handle, project: helloTemplate}); err != nil {
		return fmt.Errorf("log in to the new coordinator: %w; if you logged out of it, zt quickstart delete --yes starts over", err)
	}
	fmt.Fprintf(d.Stdout, "2. Logged you in as @%s, its admin.\n", handle)
	return nil
}

// savedServer is the coordinator the person is logged in to, or "".
func (d Deps) savedServer() (string, error) {
	path, err := local.ConfigPath(d.Getenv)
	if err != nil {
		return "", err
	}
	cfg, err := local.LoadConfig(path)
	if errors.Is(err, local.ErrNotLoggedIn) {
		return "", nil
	}
	return cfg.Server, err
}

var notInHandle = regexp.MustCompile(`[^a-z0-9._-]+`)

func (d Deps) defaultHandle() string {
	name := d.Getenv("USER")
	if name == "" {
		name = d.Getenv("USERNAME")
	}
	name = strings.TrimLeft(notInHandle.ReplaceAllString(strings.ToLower(name), "-"), "._-")
	if len(name) > 63 {
		name = name[:63]
	}
	if name == "" {
		return "me"
	}
	return name
}

// printMissing names what zt start needs and this machine lacks.
func (d Deps) printMissing(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for _, p := range []struct{ name, flag, hint string }{
		{"tmux", "-V", "brew install tmux, or your Linux package manager"},
		{"claude", "--version", "https://code.claude.com/docs/en/setup, or pass --agent codex or --agent opencode"},
	} {
		if _, err := d.Command(ctx, p.name, p.flag); errors.Is(err, exec.ErrNotFound) {
			fmt.Fprintf(d.Stdout, "\nYou still need %s: %s\n", p.name, p.hint)
		}
	}
}

func (d Deps) quickstartStop(ctx context.Context) error {
	s, err := d.stack("quickstart")
	if err != nil {
		return err
	}
	if !s.Exists() {
		fmt.Fprintln(d.Stdout, "There is no quickstart coordinator.")
		return nil
	}
	if err := s.Stop(ctx); err != nil {
		return err
	}
	fmt.Fprintln(d.Stdout, "Stopped. Your data is kept; zt quickstart starts it again.")
	return nil
}

func (d Deps) quickstartDelete(ctx context.Context, yes bool) error {
	if !yes {
		return decisionNeeded("this deletes the quickstart coordinator with all its tasks and history, for good; run zt quickstart delete --yes to confirm")
	}
	s, err := d.stack("quickstart")
	if err != nil {
		return err
	}
	url, _ := s.URL() // none when the settings are gone
	saved, err := d.savedServer()
	if err != nil {
		return err
	}
	if err := s.Delete(ctx); err != nil {
		return err
	}
	fmt.Fprintln(d.Stdout, "Deleted the quickstart coordinator and its data. Your project folders are still there.")
	if saved != "" && saved == url {
		return d.logout()
	}
	return nil
}
