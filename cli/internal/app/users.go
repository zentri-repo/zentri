// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"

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
	cmd.AddCommand(&cobra.Command{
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
	users, err := api.Users(ctx)
	if client.HasStatus(err, http.StatusForbidden) {
		return "", fmt.Errorf("%s is not you, and only an admin sets another user's skill level", client.Clean(handle))
	}
	if err != nil {
		return "", err
	}
	for _, u := range users {
		if u.Handle == handle {
			return u.ID, nil
		}
	}
	return "", fmt.Errorf("no user %s in this org", client.Clean(handle))
}
