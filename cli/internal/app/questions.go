// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"zentri.dev/zentri/cli/internal/client"
)

const projectHelp = "project name or ID (default $ZENTRI_PROJECT, then the config)"

func newQuestionsCmd(d Deps) *cobra.Command {
	var project string
	var statuses []string
	var mine, all, asJSON bool
	cmd := &cobra.Command{
		Use:   "questions",
		Short: "List and answer the questions agents asked",
		Long: `List the project's questions, newest first. By default zt shows the open
questions your role may answer: a product question takes a requester or above,
a technical one an engineer or above. --all also shows the ones it may not.

An ID argument to show and answer is a full ID or the end of one, as the
list prints it.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return d.listQuestions(cmd.Context(), project, statuses, mine, all, asJSON)
		},
	}
	cmd.PersistentFlags().StringVar(&project, "project", "", projectHelp)
	f := cmd.Flags()
	f.BoolVar(&mine, "mine", false, "show only questions asked of you")
	f.StringSliceVar(&statuses, "status", nil, "show only these comma-separated `STATUSES`: "+strings.Join(client.QuestionStatuses, ", ")+` (default "open")`)
	f.BoolVar(&all, "all", false, "also show questions your role may not answer")
	f.BoolVar(&asJSON, "json", false, "print the API's question list as JSON")
	cmd.AddCommand(newQuestionShowCmd(d, &project), newQuestionAnswerCmd(d, &project))
	return cmd
}

func (d Deps) listQuestions(ctx context.Context, project string, statuses []string, mine, all, asJSON bool) error {
	statuses, err := statusList(statuses, client.QuestionStatuses)
	if err != nil {
		return err
	}
	if len(statuses) == 0 {
		statuses = []string{client.QuestionOpen}
	}
	c, err := d.connect()
	if err != nil {
		return err
	}
	p, err := d.project(ctx, c, project)
	if err != nil {
		return err
	}
	qs, err := c.api.Questions(ctx, p.ID, client.QuestionQuery{Statuses: statuses, Answerable: !all, Mine: mine})
	if err != nil {
		return err
	}
	if qs == nil {
		qs = []client.Question{}
	}
	if asJSON {
		return writeJSON(d.Stdout, map[string]any{"questions": qs})
	}
	if len(qs) == 0 {
		fmt.Fprintf(d.Stdout, "No %s questions match in %s.\n", strings.Join(statuses, " or "), client.Clean(p.Name))
		if !all {
			fmt.Fprintln(d.Stdout, "zt shows only the questions your role may answer; --all shows the rest.")
		}
		return nil
	}
	tw := tabwriter.NewWriter(d.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tSTATUS\tKIND\tBLOCKING\tTO\tAGE\tQUESTION")
	for _, q := range qs {
		blocking := "-"
		if q.Blocking {
			blocking = "yes"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", short(q.ID), client.Clean(q.Status), client.Clean(q.Kind),
			blocking, who(q.Recipient), span(d.Now().Sub(q.CreatedAt)), truncate(readable(q), 60))
	}
	return tw.Flush()
}

// readable is what the recipient reads first: the rewrite, else the
// agent's text.
func readable(q client.Question) string {
	if strings.TrimSpace(q.PhrasedText) != "" {
		return q.PhrasedText
	}
	return q.Text
}

func newQuestionShowCmd(d Deps, project *string) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "show ID",
		Short: "Show a question, its options, and its answer",
		Long: `Show a question: the agent's own text, which is the record, and the
rewrite the recipient reads first when it differs; the context; the numbered
options; the deadlines; and the answer, if it has one.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.showQuestion(cmd.Context(), *project, args[0], asJSON)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the API's question as JSON")
	return cmd
}

func (d Deps) showQuestion(ctx context.Context, project, arg string, asJSON bool) error {
	c, err := d.connect()
	if err != nil {
		return err
	}
	q, err := d.question(ctx, c, project, arg)
	if err != nil {
		return err
	}
	if asJSON {
		return writeJSON(d.Stdout, q)
	}
	d.writeQuestion(d.Stdout, q)
	if q.Status == client.QuestionOpen {
		fmt.Fprintf(d.Stdout, "\nAnswer it: zt questions answer %s\n", client.Clean(q.ID))
	}
	return nil
}

// question reads the question arg names.
func (d Deps) question(ctx context.Context, c connection, project, arg string) (client.Question, error) {
	id, err := resolveID(arg, "question", func() ([]string, error) {
		p, err := d.project(ctx, c, project)
		if err != nil {
			return nil, err
		}
		qs, err := c.api.Questions(ctx, p.ID, client.QuestionQuery{Statuses: client.QuestionStatuses, Limit: client.MaxQuestionList})
		ids := make([]string, len(qs))
		for i, q := range qs {
			ids[i] = q.ID
		}
		return ids, err
	})
	if err != nil {
		return client.Question{}, err
	}
	q, err := c.api.Question(ctx, id)
	if client.HasStatus(err, http.StatusNotFound) {
		return client.Question{}, fmt.Errorf("no question %s; zt questions lists the open ones", arg)
	}
	return q, err
}

func (d Deps) writeQuestion(w io.Writer, q client.Question) {
	blocking := ""
	if q.Blocking {
		blocking = ", blocking: the agent waits for the answer"
	}
	fmt.Fprintf(w, "Question %s (%s, %s%s)\n", short(q.ID), client.Clean(q.Status), client.Clean(q.Kind), blocking)
	fmt.Fprintf(w, "Asked by %s from session %s on %s, of %s. A %s or above may answer.\n",
		who(q.AskedBy), short(q.SessionID), stamp(q.CreatedAt), who(q.Recipient), client.Clean(q.AnswerFloor))
	writeBlock(w, "Text (the agent's words, the record):", q.Text)
	if strings.TrimSpace(q.PhrasedText) != "" && q.PhrasedText != q.Text {
		writeBlock(w, fmt.Sprintf("Rewrite for a %s reader (by %s):", client.Clean(q.PhrasedFor), client.Clean(q.PhrasedBy)), q.PhrasedText)
	}
	writeBlock(w, "Context:", q.Context)
	if len(q.Options) > 0 {
		fmt.Fprintln(w, "Options:")
		for i, o := range q.Options {
			fmt.Fprintf(w, "  %d) %s\n", i+1, truncate(o, 200))
		}
	}
	fmt.Fprintf(w, "Deadlines: remind %s, escalate %s, expire %s.\n", stamp(q.RemindAt), stamp(q.EscalateAt), stamp(q.ExpireAt))
	if q.ClosedAt != nil {
		fmt.Fprintf(w, "Closed %s.\n", stamp(*q.ClosedAt))
	}
	if q.Redacted {
		fmt.Fprintln(w, "The secret scan redacted part of the question.")
	}
	a := q.Answer
	if a == nil {
		return
	}
	var by client.UserRef
	if a.AnsweredBy != nil {
		by = *a.AnsweredBy
	}
	from := "by " + who(by)
	if a.Source == client.AnswerReuse {
		from = "reused"
		if r := a.ReusedFrom; r != nil {
			from = fmt.Sprintf("reused from question %s, similarity %.2f", short(r.QuestionID), r.Similarity)
		}
	}
	option := ""
	if a.Option > 0 {
		option = fmt.Sprintf(", option %d", a.Option)
	}
	writeBlock(w, fmt.Sprintf("Answer (%s, %s%s):", from, stamp(a.CreatedAt), option), a.Text)
	if a.Redacted {
		fmt.Fprintln(w, "The secret scan redacted part of the answer.")
	}
}

type answerOpts struct {
	option             int
	text               string
	hasOption, hasText bool
	json               bool
}

func newQuestionAnswerCmd(d Deps, project *string) *cobra.Command {
	var o answerOpts
	cmd := &cobra.Command{
		Use:   "answer ID [--option N | --text TEXT]",
		Short: "Answer an open question",
		Long: `Answer an open question with one of its options or with free text. The
agent that asked gets the answer on its next tool call.

Without --option or --text, zt shows the question and reads one line from the
terminal: a number picks that option, anything else is the free answer. With
no terminal, or with --json, pass --option or --text.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			o.hasOption, o.hasText = cmd.Flags().Changed("option"), cmd.Flags().Changed("text")
			return d.answer(cmd.Context(), *project, args[0], o)
		},
	}
	f := cmd.Flags()
	f.IntVar(&o.option, "option", 0, "answer with option `N`, counted from 1")
	f.StringVar(&o.text, "text", "", "answer with free `TEXT`")
	f.BoolVar(&o.json, "json", false, "print the answered question as JSON and never ask")
	cmd.MarkFlagsMutuallyExclusive("option", "text")
	return cmd
}

func (d Deps) answer(ctx context.Context, project, arg string, o answerOpts) error {
	if !o.hasOption && !o.hasText && (o.json || !d.IsTTY()) {
		return decisionNeeded("no answer given; rerun with --option N or --text TEXT (zt asks only on a terminal, and never with --json)")
	}
	if o.hasText && strings.TrimSpace(o.text) == "" {
		return errors.New("--text is empty")
	}
	c, err := d.connect()
	if err != nil {
		return err
	}
	q, err := d.question(ctx, c, project, arg)
	if err != nil {
		return err
	}
	if q.Status != client.QuestionOpen {
		return fmt.Errorf("question %s is %s, not open; zt questions show %s shows it", short(q.ID), client.Clean(q.Status), short(q.ID))
	}
	var in client.AnswerInput
	switch {
	case o.hasOption && len(q.Options) == 0:
		return fmt.Errorf("question %s has no options; answer with --text", short(q.ID))
	case o.hasOption && (o.option < 1 || o.option > len(q.Options)):
		return fmt.Errorf("--option %d is out of range; question %s has options 1-%d", o.option, short(q.ID), len(q.Options))
	case o.hasOption:
		in.Option = o.option
	case o.hasText:
		in.Text = o.text
	default:
		if in, err = d.askAnswer(q); err != nil {
			return err
		}
	}
	done, err := c.api.AnswerQuestion(ctx, q.ID, in)
	if client.HasCode(err, client.CodeQuestionClosed) {
		return fmt.Errorf("answer question %s: %w; zt questions show %s shows its answer", short(q.ID), err, short(q.ID))
	}
	if err != nil {
		return fmt.Errorf("answer question %s: %w", short(q.ID), err)
	}
	if o.json {
		return writeJSON(d.Stdout, done)
	}
	text := in.Text
	if done.Answer != nil {
		text = done.Answer.Text
	}
	fmt.Fprintf(d.Stdout, "Answered question %s: %s\n", short(q.ID), truncate(text, 200))
	fmt.Fprintln(d.Stdout, "The agent that asked gets the answer on its next tool call.")
	return nil
}

// askAnswer shows q on stderr and reads an answer from the terminal. A
// number picks an option and anything else is free text.
func (d Deps) askAnswer(q client.Question) (client.AnswerInput, error) {
	d.writeQuestion(d.Stderr, q)
	r := bufio.NewReader(d.Stdin)
	for {
		if len(q.Options) > 0 {
			fmt.Fprintf(d.Stderr, "Answer with 1-%d, or type a free answer: ", len(q.Options))
		} else {
			fmt.Fprint(d.Stderr, "Your answer: ")
		}
		line, err := r.ReadString('\n')
		answer := strings.TrimSpace(line)
		if err != nil && answer == "" {
			if errors.Is(err, io.EOF) {
				return client.AnswerInput{}, decisionNeeded("no answer given; rerun with --option N or --text TEXT")
			}
			return client.AnswerInput{}, err
		}
		n, nerr := strconv.Atoi(answer)
		switch {
		case answer == "":
		case nerr == nil && len(q.Options) > 0 && n >= 1 && n <= len(q.Options):
			return client.AnswerInput{Option: n}, nil
		case nerr == nil && len(q.Options) > 0:
			fmt.Fprintf(d.Stderr, "There is no option %d.\n", n)
		default:
			return client.AnswerInput{Text: answer}, nil
		}
	}
}
