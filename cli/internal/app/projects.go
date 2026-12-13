// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"fmt"
	"net/http"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"zentri.dev/zentri/cli/internal/client"
)

func newProjectsCmd(d Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "projects",
		Aliases: []string{"project"},
		Short:   "List and create projects",
		Long: `A project is one repository's shared space: its tasks, file claims,
questions and decisions. Make one per repository.`,
		Args: cobra.NoArgs,
	}
	cmd.AddCommand(newProjectsLsCmd(d), newProjectsCreateCmd(d))
	return cmd
}

func newProjectsLsCmd(d Deps) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:     "ls",
		Aliases: []string{"list"},
		Short:   "List the org's projects",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return d.listProjects(cmd.Context(), asJSON)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the projects as JSON")
	return cmd
}

func newProjectsCreateCmd(d Deps) *cobra.Command {
	var in client.ProjectInput
	cmd := &cobra.Command{
		Use:   "create NAME",
		Short: "Create a project (leads and admins)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			in.Name = args[0]
			return d.createProject(cmd.Context(), in)
		},
	}
	f := cmd.Flags()
	f.BoolVar(&in.EditsFailOpen, "edits-fail-open", false, "let agents edit while the coordinator cannot be reached (default: such edits are denied)")
	f.BoolVar(&in.CaseInsensitivePaths, "case-insensitive-paths", false, "treat README.md and readme.md as one path in claims (cannot be changed later)")
	return cmd
}

func (d Deps) listProjects(ctx context.Context, asJSON bool) error {
	c, err := d.connect()
	if err != nil {
		return err
	}
	projects, err := c.api.Projects(ctx)
	if err != nil {
		return err
	}
	if asJSON {
		return writeJSON(d.Stdout, map[string]any{"projects": projects})
	}
	if len(projects) == 0 {
		fmt.Fprintln(d.Stdout, "The org has no projects yet; a lead or an admin adds one with zt projects create NAME.")
		return nil
	}
	tw := tabwriter.NewWriter(d.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tID\tEDITS WHILE OFFLINE")
	for _, p := range projects {
		edits := "denied"
		if p.EditsFailOpen {
			edits = "allowed"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\n", client.Clean(p.Name), p.ID, edits)
	}
	return tw.Flush()
}

func (d Deps) createProject(ctx context.Context, in client.ProjectInput) error {
	c, err := d.connect()
	if err != nil {
		return err
	}
	p, err := c.api.CreateProject(ctx, in)
	if client.HasStatus(err, http.StatusForbidden) {
		return fmt.Errorf("only a lead or an admin may create a project: %w", err)
	}
	if err != nil {
		return err
	}
	name := client.Clean(p.Name)
	fmt.Fprintf(d.Stdout, "Created project %s.\n", name)
	if c.cfg.Project == "" {
		fmt.Fprintf(d.Stdout, "Use it with --project %s, or set ZENTRI_PROJECT=%s.\n", name, name)
	}
	return nil
}
