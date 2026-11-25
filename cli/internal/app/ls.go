// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"fmt"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"zentri.dev/zentri/cli/internal/client"
	"zentri.dev/zentri/cli/internal/local"
)

// openStatuses is what ls shows by default: work that is running, waiting,
// or being watched.
var openStatuses = []string{client.IntentActive, client.IntentQueued, client.IntentWatching}

func newLsCmd(d Deps) *cobra.Command {
	var all, mine, asJSON bool
	var project string
	cmd := &cobra.Command{
		Use:   "ls",
		Short: "List the project's intents",
		Long: `List the project's intents, newest first. By default zt shows active,
queued and watching intents; --all shows every status.

A * in the LOCAL column marks an intent whose session runs from this machine.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return d.ls(cmd.Context(), project, all, mine, asJSON)
		},
	}
	f := cmd.Flags()
	f.BoolVar(&all, "all", false, "show every status, finished work included")
	f.BoolVar(&mine, "mine", false, "show only your intents")
	f.StringVar(&project, "project", "", "project name or ID (default $ZENTRI_PROJECT, then the config)")
	f.BoolVar(&asJSON, "json", false, "print the API's intent list as JSON")
	return cmd
}

func (d Deps) ls(ctx context.Context, project string, all, mine, asJSON bool) error {
	c, err := d.connect()
	if err != nil {
		return err
	}
	p, err := d.project(ctx, c, project)
	if err != nil {
		return err
	}
	statuses := openStatuses
	if all {
		statuses = nil
	}
	intents, err := c.api.Intents(ctx, p.ID, statuses, mine)
	if err != nil {
		return err
	}
	if intents == nil {
		intents = []client.Intent{}
	}
	if asJSON {
		return writeJSON(d.Stdout, map[string]any{"intents": intents})
	}
	if len(intents) == 0 {
		if all {
			fmt.Fprintf(d.Stdout, "No intents in %s.\n", client.Clean(p.Name))
		} else {
			fmt.Fprintf(d.Stdout, "No active, queued or watching intents in %s. Use --all to see every status.\n", client.Clean(p.Name))
		}
		return nil
	}

	here := map[string]bool{}
	if store, err := local.NewStore(d.Getenv); err == nil {
		recs, _ := store.List() // the marker is a hint; a bad state dir must not hide the list
		for _, r := range recs {
			if live(r) {
				here[r.SessionID] = true
			}
		}
	}
	tw := tabwriter.NewWriter(d.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tSTATUS\tCLASS\tUSER\tTICKET\tSUMMARY\tLOCAL")
	for _, in := range intents {
		ticket := "-"
		if in.TicketRef != nil && *in.TicketRef != "" {
			ticket = truncate(*in.TicketRef, 20)
		}
		mark := ""
		if in.SessionID != nil && here[*in.SessionID] {
			mark = "*"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t@%s\t%s\t%s\t%s\n",
			short(in.ID), client.Clean(in.Status), client.Clean(in.Class), client.Clean(in.UserHandle), ticket, truncate(summaryOf(in), 60), mark)
	}
	return tw.Flush()
}
