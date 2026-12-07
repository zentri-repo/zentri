// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/spf13/cobra"

	"zentri.dev/zentri/cli/internal/client"
)

// The retro loop (ADR-0023, E2): after a run that hit a signal, the
// coordinator queues a retro run that proposes skill changes in a draft
// pull request. zt retro turns it on or off and reads a session's digest.

func newRetroCmd(d Deps) *cobra.Command {
	var project string
	cmd := &cobra.Command{
		Use:   "retro",
		Short: "Turn the retro loop on or off, or read a session's retro digest",
		Long: `The retro loop is off until a lead turns it on. Then, after each runner
run that ends done or needs_human with at least one signal (a question, a
refused claim, an unclaimed edit, or a failed auto-merge check), the coordinator
queues a retro run. It reads a digest of the session and proposes changes
to zentri/skills/ in a draft pull request. A person reviews every change.
A project queues at most 5 retros a day, and a retro never queues another.`,
	}
	cmd.PersistentFlags().StringVar(&project, "project", "", projectHelp)
	toggle := func(use, short string, on bool) *cobra.Command {
		return &cobra.Command{
			Use:   use,
			Short: short,
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				return d.setRetro(cmd.Context(), project, on)
			},
		}
	}
	var asJSON bool
	session := &cobra.Command{
		Use:   "session SESSION_ID",
		Short: "Print the digest a retro of the session reads (its owner or a lead)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.showRetro(cmd.Context(), args[0], asJSON)
		},
	}
	session.Flags().BoolVar(&asJSON, "json", false, "print the API's digest as JSON")
	cmd.AddCommand(toggle("enable", "Queue retros for the project (leads only)", true),
		toggle("disable", "Stop queueing retros for the project (leads only)", false), session)
	return cmd
}

func (d Deps) setRetro(ctx context.Context, project string, on bool) error {
	c, err := d.connect()
	if err != nil {
		return err
	}
	p, err := d.project(ctx, c, project)
	if err != nil {
		return err
	}
	s, err := c.api.UpdateDispatchSettings(ctx, p.ID, client.DispatchUpdate{"retro": on})
	if client.HasStatus(err, http.StatusForbidden) {
		return fmt.Errorf("only a lead of %s may turn retros on or off: %w", client.Clean(p.Name), err)
	}
	if err != nil {
		return err
	}
	state := "off"
	if s.Retro {
		state = "on"
	}
	fmt.Fprintf(d.Stdout, "Retros are %s for %s.\n", state, client.Clean(p.Name))
	return nil
}

func (d Deps) showRetro(ctx context.Context, id string, asJSON bool) error {
	if !uuidPattern.MatchString(id) {
		return fmt.Errorf("%q is not a session ID; zt ls lists them", client.Clean(id))
	}
	c, err := d.connect()
	if err != nil {
		return err
	}
	dg, err := c.api.SessionRetro(ctx, id)
	if client.HasStatus(err, http.StatusForbidden) {
		return fmt.Errorf("only the session's owner or a lead may read its retro digest: %w", err)
	}
	if err != nil {
		return err
	}
	if asJSON {
		return writeJSON(d.Stdout, dg)
	}
	w := d.Stdout
	sig, _ := dg["signals"].(map[string]any)
	num := func(m map[string]any, k string) int {
		f, _ := m[k].(float64)
		return int(f)
	}
	fmt.Fprintf(w, "Session %s, %s\n", short(id), client.Clean(fmt.Sprint(dg["outcome"])))
	fmt.Fprintf(w, "Signals: %d questions (%d repeated), %d claim conflicts, %d unclaimed edits, %d failed checks\n",
		num(sig, "questions"), num(sig, "repeat_questions"), num(sig, "claim_conflicts"),
		num(sig, "unclaimed_edits"), num(sig, "failed_checks"))
	items, _ := dg["items"].([]any)
	for _, raw := range items {
		it, _ := raw.(map[string]any)
		line := client.Clean(fmt.Sprint(it["kind"]))
		for _, k := range []string{"text", "answer", "holder"} {
			if v, ok := it[k].(string); ok && v != "" {
				line += "  " + k + ": " + client.Clean(v)
			}
		}
		for _, k := range []string{"paths", "rules"} {
			if v, ok := it[k].([]any); ok && len(v) > 0 {
				parts := make([]string, 0, len(v))
				for _, x := range v {
					parts = append(parts, client.Clean(fmt.Sprint(x)))
				}
				line += "  " + k + ": " + strings.Join(parts, ", ")
			}
		}
		fmt.Fprintf(w, "  %s\n", line)
	}
	if n := num(dg, "dropped"); n > 0 {
		fmt.Fprintf(w, "%d older items left out to keep the digest under 16 KiB.\n", n)
	}
	return nil
}
