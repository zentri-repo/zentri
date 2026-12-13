// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"

	"github.com/spf13/cobra"

	"zentri.dev/zentri/cli/internal/client"
)

func newIntegrationTokenCmd(d Deps) *cobra.Command {
	var scope, out string
	cmd := &cobra.Command{
		Use:   "integration-token LABEL --scope SCOPE --out FILE",
		Short: "Issue a token for the merge check, the Slack bot or a metrics scraper",
		Long: `Issue an integration token and write it to a new file that only you can
read. zt never prints the token, and the coordinator does not show it again.
Only an admin can issue one.

The scope is the one thing the token may do:

  checks:read                 the GitHub merge check
  slack:act-as-verified-user  the Slack bot
  metrics:read                a Prometheus scraper
  budgets:report              CI that reports metric values
  runs:pr                     the GitHub App that opens runner pull requests`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.issueIntegrationToken(cmd.Context(), args[0], scope, out)
		},
	}
	f := cmd.Flags()
	f.StringVar(&scope, "scope", "", "what the token may do, such as checks:read")
	f.StringVar(&out, "out", "", "the file to create; it must not exist")
	_ = cmd.MarkFlagRequired("scope")
	_ = cmd.MarkFlagRequired("out")
	return cmd
}

func (d Deps) issueIntegrationToken(ctx context.Context, label, scope, out string) (err error) {
	c, err := d.connect()
	if err != nil {
		return err
	}
	// The file comes first. A token that could not be saved would stay valid
	// with nobody holding it.
	f, err := os.OpenFile(out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // The admin names the file.
	if err != nil {
		return err
	}
	defer func() {
		err = errors.Join(err, f.Close())
		if err != nil {
			err = errors.Join(err, os.Remove(out))
		}
	}()
	token, err := c.api.CreateIntegrationToken(ctx, label, scope)
	if client.HasStatus(err, http.StatusForbidden) {
		return fmt.Errorf("only an admin may issue an integration token: %w", err)
	}
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintln(f, token); err != nil {
		return fmt.Errorf("the token was issued but not saved; revoke it and issue another: %w", err)
	}
	fmt.Fprintf(d.Stdout, "Saved the %s token for %s to %s (mode 0600).\n", client.Clean(scope), client.Clean(label), out)
	return nil
}
