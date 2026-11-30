// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"zentri.dev/zentri/cli/internal/client"
)

func newDecisionsCmd(d Deps) *cobra.Command {
	var project, query string
	var statuses []string
	var limit int
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "decisions",
		Short: "List and review the decisions agents proposed",
		Long: `List the project's decisions, newest first, or most similar first with
--q. By default zt shows accepted and proposed decisions.

A low-risk decision is accepted when an agent proposes it. A high-risk one
stays proposed until a lead who did not propose it approves or rejects it.

An ID argument to show, approve, and reject is a full ID or the end of one,
as the list prints it.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return d.listDecisions(cmd.Context(), project, client.DecisionQuery{Q: query, Statuses: statuses, Limit: limit}, asJSON)
		},
	}
	cmd.PersistentFlags().StringVar(&project, "project", "", projectHelp)
	f := cmd.Flags()
	f.StringSliceVar(&statuses, "status", nil, "show only these comma-separated `STATUSES`: "+strings.Join(client.DecisionStatuses, ", ")+` (default "accepted,proposed")`)
	f.StringVar(&query, "q", "", "rank decisions by similarity to `QUERY`")
	f.IntVar(&limit, "limit", 0, fmt.Sprintf("show at most `N` decisions, 1-%d (default 10)", client.MaxDecisionList))
	f.BoolVar(&asJSON, "json", false, "print the API's decision list as JSON")
	cmd.AddCommand(newDecisionShowCmd(d, &project),
		newReviewCmd(d, &project, client.VerdictApproved), newReviewCmd(d, &project, client.VerdictRejected))
	return cmd
}

func (d Deps) listDecisions(ctx context.Context, project string, f client.DecisionQuery, asJSON bool) error {
	statuses, err := statusList(f.Statuses, client.DecisionStatuses)
	if err != nil {
		return err
	}
	f.Statuses = statuses
	if f.Limit < 0 || f.Limit > client.MaxDecisionList {
		return fmt.Errorf("--limit %d is out of range 1-%d", f.Limit, client.MaxDecisionList)
	}
	c, err := d.connect()
	if err != nil {
		return err
	}
	p, err := d.project(ctx, c, project)
	if err != nil {
		return err
	}
	ds, err := c.api.Decisions(ctx, p.ID, f)
	if err != nil {
		return err
	}
	if ds == nil {
		ds = []client.Decision{}
	}
	if asJSON {
		return writeJSON(d.Stdout, map[string]any{"decisions": ds})
	}
	if len(ds) == 0 {
		fmt.Fprintf(d.Stdout, "No decisions match in %s.\n", client.Clean(p.Name))
		return nil
	}
	tw := tabwriter.NewWriter(d.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tSTATUS\tRISK\tBY\tAGE\tTITLE")
	for _, dec := range ds {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", short(dec.ID), client.Clean(dec.Status), client.Clean(dec.Risk),
			who(dec.ProposedBy), span(d.Now().Sub(dec.CreatedAt)), truncate(dec.Title, 60))
	}
	return tw.Flush()
}

func newDecisionShowCmd(d Deps, project *string) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "show ID",
		Short: "Show a decision record and its review",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.showDecision(cmd.Context(), *project, args[0], asJSON)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the API's decision as JSON")
	return cmd
}

func (d Deps) showDecision(ctx context.Context, project, arg string, asJSON bool) error {
	c, err := d.connect()
	if err != nil {
		return err
	}
	dec, err := d.decision(ctx, c, project, arg)
	if err != nil {
		return err
	}
	if asJSON {
		return writeJSON(d.Stdout, dec)
	}
	writeDecision(d.Stdout, dec)
	if dec.Status == client.DecisionProposed {
		id := client.Clean(dec.ID)
		fmt.Fprintf(d.Stdout, "\nReview it: zt decisions approve %s, or zt decisions reject %s\n", id, id)
	}
	return nil
}

// decision reads the decision arg names.
func (d Deps) decision(ctx context.Context, c connection, project, arg string) (client.Decision, error) {
	id, err := resolveID(arg, "decision", func() ([]string, error) {
		p, err := d.project(ctx, c, project)
		if err != nil {
			return nil, err
		}
		ds, err := c.api.Decisions(ctx, p.ID, client.DecisionQuery{Statuses: client.DecisionStatuses, Limit: client.MaxDecisionList})
		ids := make([]string, len(ds))
		for i, dec := range ds {
			ids[i] = dec.ID
		}
		return ids, err
	})
	if err != nil {
		return client.Decision{}, err
	}
	dec, err := c.api.Decision(ctx, id)
	if client.HasStatus(err, http.StatusNotFound) {
		return client.Decision{}, fmt.Errorf("no decision %s; zt decisions lists them", arg)
	}
	return dec, err
}

func writeDecision(w io.Writer, dec client.Decision) {
	fmt.Fprintf(w, "Decision %s: %s\n", short(dec.ID), truncate(dec.Title, 200))
	risk := client.Clean(dec.Risk)
	if dec.RiskStated != "" && dec.RiskStated != dec.Risk {
		risk += fmt.Sprintf(", raised from %s", client.Clean(dec.RiskStated))
		if dec.RiskReason != "" {
			risk += " (" + truncate(dec.RiskReason, 200) + ")"
		}
	}
	fmt.Fprintf(w, "Status: %s. Risk: %s\n", client.Clean(dec.Status), risk)
	fmt.Fprintf(w, "Proposed by %s from session %s on %s.\n", who(dec.ProposedBy), short(dec.SessionID), stamp(dec.CreatedAt))
	if dec.Supersedes != nil {
		fmt.Fprintf(w, "Supersedes decision %s.\n", short(*dec.Supersedes))
	}
	writeBlock(w, "Context:", dec.Context)
	writeBlock(w, "Decision:", dec.Decision)
	writeBlock(w, "Consequences:", dec.Consequences)
	writeBlock(w, "Alternatives:", dec.Alternatives)
	if dec.Redacted {
		fmt.Fprintln(w, "The secret scan redacted part of the decision.")
	}
	if r := dec.Review; r != nil {
		fmt.Fprintf(w, "Review: %s by %s on %s.\n", client.Clean(r.Verdict), who(r.Reviewer), stamp(r.CreatedAt))
		writeBlock(w, "Comment:", r.Comment)
		if r.Redacted {
			fmt.Fprintln(w, "The secret scan redacted part of the comment.")
		}
	} else if dec.DecidedAt != nil {
		fmt.Fprintf(w, "Decided %s.\n", stamp(*dec.DecidedAt))
	}
}

type reviewOpts struct {
	verb, verdict, comment string
	yes, json              bool
}

func newReviewCmd(d Deps, project *string, verdict string) *cobra.Command {
	o := reviewOpts{verb: "approve", verdict: verdict}
	brief, long := "Approve a proposed decision", `Approve a proposed high-risk decision, so it no longer holds back its
session's branch at the merge check.`
	if verdict == client.VerdictRejected {
		o.verb = "reject"
		brief, long = "Reject a proposed decision", `Reject a proposed high-risk decision. Its session's branch fails the merge
check until an accepted decision of that session supersedes it.`
	}
	cmd := &cobra.Command{
		Use:   o.verb + " ID",
		Short: brief,
		Long: long + `

Only a person with role lead or above who did not propose the decision may
review it. zt asks before it changes anything; --yes skips the question. With
no terminal, or with --json, pass --yes.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.review(cmd.Context(), *project, args[0], o)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.comment, "comment", "", fmt.Sprintf("say why, in at most %d bytes", client.MaxReviewComment))
	f.BoolVar(&o.yes, "yes", false, o.verb+" without asking")
	f.BoolVar(&o.json, "json", false, "print the reviewed decision as JSON and never ask")
	return cmd
}

func (d Deps) review(ctx context.Context, project, arg string, o reviewOpts) error {
	if !o.yes && (o.json || !d.IsTTY()) {
		return decisionNeeded("zt decisions %s asks before it changes a decision; rerun with --yes (zt asks only on a terminal, and never with --json)", o.verb)
	}
	if len(o.comment) > client.MaxReviewComment {
		return fmt.Errorf("--comment is %d bytes; the most is %d", len(o.comment), client.MaxReviewComment)
	}
	c, err := d.connect()
	if err != nil {
		return err
	}
	dec, err := d.decision(ctx, c, project, arg)
	if err != nil {
		return err
	}
	if dec.Status != client.DecisionProposed {
		return fmt.Errorf("decision %s is %s, not proposed; only a proposed decision takes a review", short(dec.ID), client.Clean(dec.Status))
	}
	if !o.yes && !d.confirm(dec, o.verb) {
		fmt.Fprintln(d.Stderr, "Nothing changed.")
		return nil
	}
	done, err := c.api.ReviewDecision(ctx, dec.ID, client.ReviewInput{Verdict: o.verdict, Comment: o.comment})
	if client.HasCode(err, client.CodeDecisionNotProposed) {
		return fmt.Errorf("%s decision %s: %w; zt decisions show %s shows its review", o.verb, short(dec.ID), err, short(dec.ID))
	}
	if err != nil {
		return fmt.Errorf("%s decision %s: %w", o.verb, short(dec.ID), err)
	}
	if o.json {
		return writeJSON(d.Stdout, done)
	}
	fmt.Fprintf(d.Stdout, "Decision %s is %s: %s\n", short(done.ID), client.Clean(done.Status), truncate(done.Title, 200))
	return nil
}

// confirm shows dec on stderr and asks whether to review it.
func (d Deps) confirm(dec client.Decision, verb string) bool {
	writeDecision(d.Stderr, dec)
	return d.agree(fmt.Sprintf("%s decision %s?", strings.ToUpper(verb[:1])+verb[1:], short(dec.ID)))
}

// agree asks question on stderr and reads the answer from stdin. Only y or
// yes agrees.
func (d Deps) agree(question string) bool {
	fmt.Fprintf(d.Stderr, "%s [y/N] ", question)
	line, _ := bufio.NewReader(d.Stdin).ReadString('\n')
	answer := strings.ToLower(strings.TrimSpace(line))
	return answer == "y" || answer == "yes"
}
