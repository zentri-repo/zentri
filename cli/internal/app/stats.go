// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"fmt"
	"io"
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
their repeat questions and refused claims. Each counts events in the window.

The factory section covers runner runs: runs per request and how they ended,
lead time from request to pull request to merge, auto-merged against
human-merged pull requests, and human review. Merge and review numbers come
from the GitHub App and show as unavailable until it reports them.`,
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
	if len(s.Skills) > 0 {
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
	}
	writeFactory(w, s.Factory)
	return nil
}

// noGitHub says why a GitHub metric is unavailable.
const noGitHub = "unavailable: the GitHub App has reported no pull request event for this project"

// writeFactory prints the runner metrics (ADR-0025). A section with no data
// source says unavailable, never zero.
func writeFactory(w io.Writer, f *client.FactoryStats) {
	fmt.Fprintf(w, "\nFactory, runner runs:\n")
	metric := func(name, value, meaning string) {
		fmt.Fprintf(w, "%s: %s\n  %s\n", name, value, meaning)
	}
	if f == nil {
		metric("Factory metrics", "unavailable: the coordinator is older than M9 G", "Upgrade the coordinator to see runner metrics.")
		return
	}
	r := f.Runs
	o := r.Outcomes
	outcomes := fmt.Sprintf("%d done, %d needs a person, %d failed, %d lost, %d running", o.Done, o.NeedsHuman, o.Failed, o.Lost, o.Running)
	if o.Unknown > 0 {
		outcomes += fmt.Sprintf(", %d unknown", o.Unknown)
	}
	metric("Runs", fmt.Sprintf("%d for %d requests, at most %d for one request", r.Total, r.Requests, r.MaxPerRequest),
		"Runner runs started in the window, and the intents they ran for.")
	metric("Run outcomes", outcomes,
		"How those runs ended. Lost means the coordinator ended a silent run or one past its deadline.")
	metric("Runs by credential", fmt.Sprintf("%d on a person's own, %d on the project's service credential", r.ProviderKinds.User, r.ProviderKinds.Service),
		"The kind of model credential each run used.")
	p := f.PullRequests
	metric("Run pull requests", fmt.Sprintf("%d opened, %d waiting for the GitHub App, %d given up", p.Opened, p.Pending, p.Dead),
		"Pull requests of runs that pushed a branch in the window, by where they stand now.")
	metric("Request to pull request", dist(&f.LeadTime.RequestToPR, "pull request", noGitHub),
		"From the request to the GitHub App opening its pull request, for those opened in the window.")
	metric("Pull request to merge", dist(f.LeadTime.PRToMerge, "merge", noGitHub),
		"From the pull request opening to its merge, for those merged in the window.")
	metric("Request to merge", dist(f.LeadTime.RequestToMerge, "merge", noGitHub),
		"From the request to the merge of its pull request, for those merged in the window.")
	merges := noGitHub
	if m := f.Merges; m != nil {
		merges = fmt.Sprintf("%d auto-merged, %d merged by a person, %d merged by a bot, %d closed unmerged", m.Auto, m.Human, m.Other, m.ClosedUnmerged)
	}
	metric("Merges", merges,
		"Run pull requests merged or closed in the window. Auto-merged means GitHub auto-merge was on when it merged.")
	review, wait := "unavailable: the GitHub App has reported no review for this project", "unavailable"
	if h := f.HumanReview; h != nil {
		review = fmt.Sprintf("%d merged with an approval, %d without, %d reviews", h.MergedWithApproval, h.MergedWithoutApproval, h.Reviews)
		wait = dist(&h.ReadyToApproval, "approval", "")
	}
	metric("Human review", review,
		"Run pull requests merged in the window, by whether a person approved them first, and the reviews people submitted in the window.")
	metric("Ready to last approval", wait,
		"Wall-clock time from ready for review to the last approval before the merge. It is time waited, not time spent reviewing.")
}

// dist says a distribution, or unavailable when there is no data source.
func dist(d *client.Dist, unit, unavailable string) string {
	if d == nil {
		return unavailable
	}
	if d.Count == 0 || d.P50Seconds == nil || d.P90Seconds == nil {
		return "none in the window"
	}
	if d.Count != 1 {
		unit += "s"
	}
	return fmt.Sprintf("median %s, 90th percentile %s, over %d %s", seconds(*d.P50Seconds), seconds(*d.P90Seconds), d.Count, unit)
}

func seconds(s float64) string { return span(time.Duration(s * float64(time.Second))) }
