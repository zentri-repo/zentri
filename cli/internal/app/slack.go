// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/spf13/cobra"

	"zentri.dev/zentri/cli/internal/client"
)

func newSlackCmd(d Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "slack",
		Short: "Link your Slack account, so you can answer and approve from Slack",
		Long: `Link your Slack account to your Zentri user. Once linked, the Zentri bot
sends you questions and decisions in Slack, and you can answer, approve, and
ask for work there as yourself. Work asked for from Slack always waits in the
queue, and you start it with zt start.`,
		Args: cobra.NoArgs,
	}
	cmd.AddCommand(newSlackLinkCmd(d), newSlackUnlinkCmd(d), newSlackStatusCmd(d))
	return cmd
}

func newSlackLinkCmd(d Deps) *cobra.Command {
	var user string
	cmd := &cobra.Command{
		Use:   "link",
		Short: "Mint a one-time code that links a Slack account",
		Long: `Mint a link code and print it once. Type /zentri link <code> in Slack
within 10 minutes to link the Slack account you type it from. The code works
once. Linking again replaces the old link.

An admin can mint a code for someone with no CLI with --user, and hand it
over privately, as with an invite.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return d.slackLink(cmd.Context(), user)
		},
	}
	cmd.Flags().StringVar(&user, "user", "", "mint the code for the user with this `HANDLE` (admins only)")
	return cmd
}

func newSlackUnlinkCmd(d Deps) *cobra.Command {
	var user string
	cmd := &cobra.Command{
		Use:   "unlink",
		Short: "Remove a Slack link",
		Long: `Remove your Slack link. The bot then acts for that Slack account no more,
and notices waiting for it are dropped. An admin can unlink anyone with
--user.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return d.slackUnlink(cmd.Context(), user)
		},
	}
	cmd.Flags().StringVar(&user, "user", "", "unlink the user with this `HANDLE` (admins only)")
	return cmd
}

func newSlackStatusCmd(d Deps) *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show your Slack link",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return d.slackStatus(cmd.Context())
		},
	}
}

// errAdminOnly is what zt says when the coordinator refuses --user.
var errAdminOnly = errors.New("only an admin can link or unlink another user")

func (d Deps) slackLink(ctx context.Context, handle string) error {
	c, err := d.connect()
	if err != nil {
		return err
	}
	u, err := d.slackTarget(ctx, c, handle)
	if err != nil {
		return err
	}
	code, err := c.api.CreateSlackLinkCode(ctx, u.ID)
	if u.ID != "" && client.HasStatus(err, http.StatusForbidden) {
		return errAdminOnly
	}
	if err != nil {
		return err
	}
	w := d.Stdout
	cmd := "/zentri link " + client.Clean(code.Code)
	if u.ID == "" {
		fmt.Fprintf(w, "Link code: %s\n", client.Clean(code.Code))
	} else {
		fmt.Fprintf(w, "Link code for %s: %s\n", client.Clean(u.Handle), client.Clean(code.Code))
	}
	fmt.Fprintf(w, "Expires: %s (in %s)\n\n", stamp(code.ExpiresAt), span(code.ExpiresAt.Sub(d.Now())))
	if u.ID == "" {
		fmt.Fprintf(w, "In Slack, type:\n  %s\n\n", cmd)
		fmt.Fprintln(w, "The code works once and is not shown again. Linking replaces any link you have.")
	} else {
		fmt.Fprintf(w, "Hand it to %s privately. In Slack, they type:\n  %s\n\n", client.Clean(u.Handle), cmd)
		fmt.Fprintln(w, "The code works once and is not shown again.")
	}
	return nil
}

func (d Deps) slackUnlink(ctx context.Context, handle string) error {
	c, err := d.connect()
	if err != nil {
		return err
	}
	u, err := d.slackTarget(ctx, c, handle)
	if err != nil {
		return err
	}
	removed, err := c.api.Unlink(ctx, u.ID)
	if u.ID != "" && client.HasStatus(err, http.StatusForbidden) {
		return errAdminOnly
	}
	if err != nil {
		return err
	}
	switch {
	case u.ID == "" && removed:
		fmt.Fprintln(d.Stdout, "Unlinked your Slack account.")
	case u.ID == "":
		fmt.Fprintln(d.Stdout, "You had no Slack link.")
	case removed:
		fmt.Fprintf(d.Stdout, "Unlinked %s's Slack account.\n", client.Clean(u.Handle))
	default:
		fmt.Fprintf(d.Stdout, "%s had no Slack link.\n", client.Clean(u.Handle))
	}
	return nil
}

func (d Deps) slackStatus(ctx context.Context) error {
	c, err := d.connect()
	if err != nil {
		return err
	}
	l, err := c.api.SlackLink(ctx)
	if err != nil {
		return err
	}
	if !l.Linked {
		fmt.Fprintln(d.Stdout, "Not linked to Slack. Run zt slack link for a code.")
		return nil
	}
	since := ""
	if l.LinkedAt != nil {
		since = " since " + stamp(*l.LinkedAt)
	}
	fmt.Fprintf(d.Stdout, "Linked to Slack user %s in workspace %s%s.\n", client.Clean(l.UserID), client.Clean(l.TeamID), since)
	return nil
}

// slackTarget resolves --user to a user. With no handle it is the caller,
// with an empty ID, so the client uses the /v1/me routes.
func (d Deps) slackTarget(ctx context.Context, c connection, handle string) (client.User, error) {
	handle = strings.TrimPrefix(strings.TrimSpace(handle), "@")
	if handle == "" {
		return client.User{}, nil
	}
	us, err := c.api.Users(ctx)
	if client.HasStatus(err, http.StatusForbidden) {
		return client.User{}, errAdminOnly
	}
	if err != nil {
		return client.User{}, err
	}
	for _, u := range us {
		if strings.EqualFold(u.Handle, handle) {
			return u, nil
		}
	}
	return client.User{}, fmt.Errorf("no user has the handle %q", handle)
}
