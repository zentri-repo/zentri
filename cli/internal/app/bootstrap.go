// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"

	"github.com/spf13/cobra"

	"zentri.dev/zentri/cli/internal/client"
)

const roleAdmin = "admin"

// adminToken matches an admin token anywhere in a log line.
var adminToken = regexp.MustCompile(`\bzt_a_[0-9A-Za-z]{43}\b`)

type bootstrapOpts struct {
	server, handle, project string
	keepToken               bool
}

func newBootstrapCmd(d Deps) *cobra.Command {
	var o bootstrapOpts
	cmd := &cobra.Command{
		Use:   "bootstrap --server URL --handle HANDLE",
		Short: "Become the first admin of a new coordinator",
		Long: `Turn a new coordinator's bootstrap token into your own admin login.

A coordinator prints its bootstrap token once, on its first start. Pipe its
log, or a file that holds the token, to this command:

  docker compose logs server | zt admin bootstrap --server URL --handle HANDLE

It adds HANDLE as an admin, logs you in as zt login does, creates the
project --project names if it is missing, and then revokes the bootstrap
token, because the log still holds it. The token is never printed. If a step
fails, fix the cause and run the same command again.

Your login lasts 90 days. Once it ends, only another admin can renew it, and
the coordinator makes no second bootstrap token. Invite a second admin, or
run zt users invite with your own handle before then.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return d.bootstrap(cmd.Context(), o)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.server, "server", "", "coordinator URL, such as https://zentri.example.com")
	f.StringVar(&o.handle, "handle", "", "your handle, such as ana")
	f.StringVar(&o.project, "project", "", "create this project if it is missing, and make it your default")
	f.BoolVar(&o.keepToken, "keep-token", false, "do not revoke the bootstrap token")
	_ = cmd.MarkFlagRequired("server")
	_ = cmd.MarkFlagRequired("handle")
	return cmd
}

func (d Deps) bootstrap(ctx context.Context, o bootstrapOpts) error {
	server, err := client.CheckServer(o.server)
	if err != nil {
		return err
	}
	if d.IsTTY() {
		return errors.New("pipe the coordinator's log to this command, as in: docker compose logs server | zt admin bootstrap")
	}
	token, err := readAdminToken(d.Stdin)
	if err != nil {
		return err
	}
	root, err := client.New(server, token)
	if err != nil {
		return err
	}
	me, err := root.Me(ctx)
	if client.HasStatus(err, http.StatusUnauthorized) {
		return fmt.Errorf("%s does not accept this bootstrap token; it was revoked, or it belongs to another coordinator: %w", server, err)
	}
	if err != nil {
		return err
	}
	if o.project != "" {
		if err := ensureProject(ctx, root, o.project); err != nil {
			return err
		}
	}
	inv, _, _, err := invite(ctx, root, o.handle, roleAdmin)
	if err != nil {
		return err
	}
	if err := d.login(ctx, server, inv.Code, "", o.project); err != nil {
		return err
	}
	if o.keepToken {
		fmt.Fprintln(d.Stdout, "Kept the bootstrap token. It has no expiry, so store it safely and clear the log that holds it.")
		return nil
	}
	// The new login revokes the old token, which proves it works as an admin
	// before the only other way in is gone.
	c, err := d.connect()
	if err != nil {
		return fmt.Errorf("the bootstrap token still works: %w", err)
	}
	if err := c.api.RevokeToken(ctx, me.TokenID); err != nil {
		return fmt.Errorf("you are logged in, but the bootstrap token still works: %w", err)
	}
	fmt.Fprintln(d.Stdout, "Revoked the bootstrap token.")
	fmt.Fprintln(d.Stdout, "Your login lasts 90 days. Invite a second admin, so that one of you can always renew the other.")
	return nil
}

// readAdminToken returns the last admin token in r. A log can hold an older
// one, from before its database was replaced.
func readAdminToken(r io.Reader) (string, error) {
	var token string
	br := bufio.NewReader(r)
	for {
		line, err := br.ReadString('\n')
		if all := adminToken.FindAllString(line, -1); len(all) > 0 {
			token = all[len(all)-1]
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", fmt.Errorf("read the bootstrap token from stdin: %w", err)
		}
	}
	if token == "" {
		return "", errors.New("stdin holds no bootstrap token; the coordinator prints it once, on its first start, so pipe its whole log")
	}
	return token, nil
}

func ensureProject(ctx context.Context, api *client.Client, name string) error {
	projects, err := api.Projects(ctx)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(projects, func(p client.Project) bool { return p.Name == name }) {
		return nil
	}
	if _, err := api.CreateProject(ctx, client.ProjectInput{Name: name}); err != nil {
		return fmt.Errorf("create project %s: %w", client.Clean(name), err)
	}
	return nil
}
