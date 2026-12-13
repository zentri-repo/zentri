// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"zentri.dev/zentri/cli/internal/client"
)

// levelDefault clears a skill level, so the user's role decides again.
const levelDefault = "default"

func newUsersCmd(d Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "users",
		Short: "Manage the org's users",
		Args:  cobra.NoArgs,
	}
	cmd.AddCommand(newUsersLsCmd(d), newUsersInviteCmd(d), &cobra.Command{
		Use:   "set-skill HANDLE LEVEL",
		Short: "Set how plainly agents' questions are phrased for a user",
		Long: `Set a user's skill level, which decides how agents' questions are phrased
for them. LEVEL is plain, technical, or default. default clears the level,
so the user's role decides again: plain below engineer, technical from
engineer up.

You may set your own level. Only an admin may set another user's.`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.setSkill(cmd.Context(), args[0], args[1])
		},
	})
	return cmd
}

func newUsersLsCmd(d Deps) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:     "ls",
		Aliases: []string{"list"},
		Short:   "List the org's users (leads and admins)",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return d.listUsers(cmd.Context(), asJSON)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the users as JSON")
	return cmd
}

func newUsersInviteCmd(d Deps) *cobra.Command {
	var role string
	cmd := &cobra.Command{
		Use:   "invite HANDLE",
		Short: "Invite someone, or renew a user's login (admins only)",
		Long: `Print a one-time invite for HANDLE, adding the user first if the org has
none by that handle. They run zt join and paste it on the page that opens, or
redeem it in the terminal with zt login. The invite works once and runs out
after 15 minutes, so send it privately, when they are ready.

A login lasts 90 days. Invite the same handle again to renew it, yours
included. Renew your own before it ends if you are the only admin.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.inviteUser(cmd.Context(), args[0], role)
		},
	}
	cmd.Flags().StringVar(&role, "role", "", "`ROLE` of a new user: viewer, requester, engineer, lead or admin (default engineer)")
	return cmd
}

func (d Deps) listUsers(ctx context.Context, asJSON bool) error {
	c, err := d.connect()
	if err != nil {
		return err
	}
	users, err := c.api.Users(ctx)
	if client.HasStatus(err, http.StatusForbidden) {
		return fmt.Errorf("only a lead or an admin may list users: %w", err)
	}
	if err != nil {
		return err
	}
	if asJSON {
		return writeJSON(d.Stdout, map[string]any{"users": users})
	}
	tw := tabwriter.NewWriter(d.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "HANDLE\tROLE\tSKILL LEVEL")
	for _, u := range users {
		level := levelDefault
		if u.SkillLevel != nil {
			level = client.Clean(*u.SkillLevel)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\n", client.Clean(u.Handle), client.Clean(u.Role), level)
	}
	return tw.Flush()
}

func (d Deps) inviteUser(ctx context.Context, handle, role string) error {
	c, err := d.connect()
	if err != nil {
		return err
	}
	inv, u, created, err := invite(ctx, c.api, handle, role)
	if client.HasStatus(err, http.StatusForbidden) {
		return fmt.Errorf("only an admin may invite users: %w", err)
	}
	if err != nil {
		return err
	}
	who := client.Clean(u.Handle)
	if created {
		fmt.Fprintf(d.Stdout, "Added %s (%s).\n", who, client.Clean(u.Role))
	}
	fmt.Fprintf(d.Stdout, "Invite for %s: %s\n", who, client.Clean(inv.Code))
	fmt.Fprintf(d.Stdout, "Expires: %s (in %s). It works once.\n\n", stamp(inv.ExpiresAt), span(inv.ExpiresAt.Sub(d.Now())))
	fmt.Fprintf(d.Stdout, "Send it to %s privately. They run this, and paste the invite on the page it opens:\n", who)
	if c.cfg.Project != "" {
		fmt.Fprintf(d.Stdout, "  zt join --server %s --project %s\n", c.cfg.Server, client.Clean(c.cfg.Project))
	} else {
		fmt.Fprintf(d.Stdout, "  zt join --server %s --project NAME\n", c.cfg.Server)
	}
	fmt.Fprintf(d.Stdout, "With no browser at hand, they paste it into this command instead, then press Enter:\n")
	fmt.Fprintf(d.Stdout, "  zt login --server %s --invite -\n", c.cfg.Server)
	return nil
}

// invite issues an invite for handle, adding the user first when the org
// has none. An empty role means engineer for a new user and any role for
// one the org has.
func invite(ctx context.Context, api *client.Client, handle, role string) (client.Invite, client.User, bool, error) {
	u, found, err := userByHandle(ctx, api, handle)
	if err != nil {
		return client.Invite{}, u, false, err
	}
	switch {
	case !found:
		if role == "" {
			role = "engineer"
		}
		if u, err = api.CreateUser(ctx, handle, role); err != nil {
			return client.Invite{}, u, false, fmt.Errorf("add %s: %w", client.Clean(handle), err)
		}
	case role != "" && role != u.Role:
		return client.Invite{}, u, false, fmt.Errorf("%s is already here as %s, and an invite does not change a role", client.Clean(handle), client.Clean(u.Role))
	}
	inv, err := api.CreateInvite(ctx, u.ID)
	if err != nil {
		return inv, u, !found, fmt.Errorf("invite %s: %w", client.Clean(handle), err)
	}
	return inv, u, !found, nil
}

func (d Deps) setSkill(ctx context.Context, handle, level string) error {
	var want *string
	switch {
	case level == levelDefault:
	case slices.Contains(client.SkillLevels, level):
		want = &level
	default:
		return fmt.Errorf("level %q is not one of %s, %s", client.Clean(level), strings.Join(client.SkillLevels, ", "), levelDefault)
	}
	c, err := d.connect()
	if err != nil {
		return err
	}
	id, err := findUser(ctx, c.api, handle)
	if err != nil {
		return err
	}
	u, err := c.api.SetSkillLevel(ctx, id, want)
	if client.HasStatus(err, http.StatusForbidden) {
		return fmt.Errorf("set the skill level of %s: %w; only an admin, or the user with their own user token, may set it", client.Clean(handle), err)
	}
	if err != nil {
		return fmt.Errorf("set the skill level of %s: %w", client.Clean(handle), err)
	}
	if u.SkillLevel == nil {
		fmt.Fprintf(d.Stdout, "%s has no skill level set, so their role (%s) decides.\n", client.Clean(u.Handle), client.Clean(u.Role))
		return nil
	}
	fmt.Fprintf(d.Stdout, "%s now has skill level %s.\n", client.Clean(u.Handle), client.Clean(*u.SkillLevel))
	return nil
}

// findUser returns the ID of the user handle names: the caller through /v1/me, anyone else
// through the user list, which needs a lead or admin token.
func findUser(ctx context.Context, api *client.Client, handle string) (string, error) {
	me, err := api.Me(ctx)
	if err != nil {
		return "", err
	}
	if me.UserID != "" && me.Handle == handle {
		return me.UserID, nil
	}
	u, found, err := userByHandle(ctx, api, handle)
	if client.HasStatus(err, http.StatusForbidden) {
		return "", fmt.Errorf("%s is not you, and only an admin sets another user's skill level", client.Clean(handle))
	}
	if err != nil {
		return "", err
	}
	if !found {
		return "", fmt.Errorf("no user %s in this org", client.Clean(handle))
	}
	return u.ID, nil
}

// userByHandle looks handle up in the user list, which needs a lead or
// admin token.
func userByHandle(ctx context.Context, api *client.Client, handle string) (client.User, bool, error) {
	users, err := api.Users(ctx)
	if err != nil {
		return client.User{}, false, err
	}
	i := slices.IndexFunc(users, func(u client.User) bool { return u.Handle == handle })
	if i < 0 {
		return client.User{}, false, nil
	}
	return users[i], true, nil
}
