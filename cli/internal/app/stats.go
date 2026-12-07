// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"fmt"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"zentri.dev/zentri/cli/internal/client"
)

// maxStatsDays is the longest window zt stats asks for.
const maxStatsDays = 365

func newStatsCmd(d Deps) *cobra.Command {
	var project string
	var days int
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "stats",
		Short: "Show what coordination saved the project",
		Long: `Show the project's value metrics over the last N days: duplicate work
prevented, file conflicts avoided, answers reused, how fast people answer, and
where questions and decisions stand, and the sessions of each skill version with
their repeat questions and refused claims. Each counts events in the window.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return d.stats(cmd.Context(), project, days, asJSON)
		},
	}
	f := cmd.Flags()
	f.StringVar(&project, "project", "", projectHelp)
	f.IntVar(&days, "days", 0, fmt.Sprintf("count the last `N` days, 1-%d (default 30)", maxStatsDays))
	f.BoolVar(&asJSON, "json", false, "print the API's stats as JSON")
	return cmd
}

func (d Deps) stats(ctx context.Context, project string, days int, asJSON bool) error {
	if days < 0 || days > maxStatsDays {
		return fmt.Errorf("--days %d is out of range 1-%d", days, maxStatsDays)
	}
	c, err := d.connect()
	if err != nil {
		return err
	}
	p, err := d.project(ctx, c, project)
	if err != nil {
		return err
	}
	s, err := c.api.ProjectStats(ctx, p.ID, days)
	if err != nil {
		return err
	}
	if asJSON {
		return writeJSON(d.Stdout, s)
	}
	w := d.Stdout
	fmt.Fprintf(w, "%s, last %d days (%s to %s)\n\n", client.Clean(p.Name), s.Days, stamp(s.Since), stamp(s.Until))
	metric := func(name, value, meaning string) {
		fmt.Fprintf(w, "%s: %s\n  %s\n", name, value, meaning)
	}
	metric("Duplicates prevented", fmt.Sprint(s.DuplicatesPrevented),
		"Tasks that matched running or finished work and were merged, queued, watched, or escalated instead of redone. A floor: a duplicate dropped at the prompt is not counted.")
	metric("Conflicts avoided", fmt.Sprint(s.ConflictsAvoided),
		"Edits refused because another session held the file, each repeat counted.")
	metric("Answers reused", fmt.Sprint(s.AnswersReused),
		"Questions answered at once from an earlier answer a person gave.")
	t := s.TimeToAnswer
	answered := "no answers yet"
	if t.Count > 0 && t.MedianSeconds != nil && t.P90Seconds != nil {
		unit := "answers"
		if t.Count == 1 {
			unit = "answer"
		}
		answered = fmt.Sprintf("median %s, 90th percentile %s, over %d %s", seconds(*t.MedianSeconds), seconds(*t.P90Seconds), t.Count, unit)
	}
	metric("Time to answer", answered, "How long people took from a question to its answer. Reused answers are not counted.")
	q := s.Questions
	metric("Questions", fmt.Sprintf("%d open, %d answered, %d expired", q.Open, q.Answered, q.Expired),
		"Questions agents asked, by where they stand. An expired one got no answer in time.")
	dc := s.Decisions
	metric("Decisions", fmt.Sprintf("%d pending review, %d approved, %d rejected, %d accepted as low risk", dc.Pending, dc.Approved, dc.Rejected, dc.AutoAccepted),
		"Decisions agents proposed. A high-risk one waits for a lead's review; a low-risk one is accepted when proposed.")
	r := s.Routing
	metric("Model routing", fmt.Sprintf("%d cheap, %d frontier, %d on the agent's own model", r.Cheap, r.Frontier, r.Skipped),
		"Sessions the model router routed while it was on. Only an API key session gets a routed model.")
	metric("Retros opened", fmt.Sprint(s.RetrosOpened),
		"Retro runs queued to propose skill changes after a run that hit a signal. Each one opens a draft pull request for a person to review.")
	if len(s.Skills) == 0 {
		return nil
	}
	fmt.Fprintf(w, "\nSkills, by the version each session ran:\n")
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "  VERSION\tSESSIONS\tREPEAT QUESTIONS\tREFUSED CLAIMS")
	for _, k := range s.Skills {
		fmt.Fprintf(tw, "  %s\t%d\t%d\t%d\n", client.Clean(k.Version), k.Sessions, k.RepeatQuestions, k.RefusedClaims)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	fmt.Fprintln(w, "  A repeat question was answered from an earlier answer. A refused claim asked for a file another session held. unknown is sessions that recorded no version.")
	return nil
}

func seconds(s float64) string { return span(time.Duration(s * float64(time.Second))) }
