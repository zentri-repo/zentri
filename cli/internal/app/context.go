// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"zentri.dev/zentri/cli/internal/client"
)

func newContextCmd(d Deps) *cobra.Command {
	var project string
	cmd := &cobra.Command{
		Use:   "context",
		Short: "Manage the project's knowledge base",
		Long: `The knowledge base is what agents search with zentri_search_context before
they plan: the project's accepted decisions, answered questions, latest
PRDs, and the documents people add here. Documents are text, at most 64 KiB
each, and the coordinator redacts secrets from them before it stores or
embeds them. Agents read a document as untrusted text by its author.

Anyone in the org may list, show and search. Engineers and above add. A
document's author or a lead removes it.

An ID argument to show and rm is a full ID or the end of one, as the list
prints it.`,
		Args: cobra.NoArgs,
	}
	cmd.PersistentFlags().StringVar(&project, "project", "", projectHelp)

	var title string
	var addJSON bool
	add := &cobra.Command{
		Use:   "add FILE --title TITLE",
		Short: "Add a text document to the knowledge base (- reads stdin)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.addContext(cmd.Context(), project, title, args[0], addJSON)
		},
	}
	add.Flags().StringVar(&title, "title", "", fmt.Sprintf("the document's one-line `TITLE`, at most %d bytes", client.MaxContextTitle))
	add.Flags().BoolVar(&addJSON, "json", false, "print the added document as JSON")
	_ = add.MarkFlagRequired("title")

	var lsJSON bool
	ls := &cobra.Command{
		Use:     "ls",
		Aliases: []string{"list"},
		Short:   "List the project's documents, newest first",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return d.listContext(cmd.Context(), project, lsJSON)
		},
	}
	ls.Flags().BoolVar(&lsJSON, "json", false, "print the API's documents as JSON")

	var showJSON bool
	show := &cobra.Command{
		Use:   "show ID",
		Short: "Show a document",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.showContext(cmd.Context(), project, args[0], showJSON)
		},
	}
	show.Flags().BoolVar(&showJSON, "json", false, "print the API's document as JSON")

	var yes bool
	rm := &cobra.Command{
		Use:     "rm ID",
		Aliases: []string{"remove"},
		Short:   "Remove a document (its author or a lead)",
		Long: `Remove a document from the knowledge base. Its text is deleted; its title
and author stay in the audit trail. zt asks first; --yes skips the question,
and with no terminal, pass --yes.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.removeContext(cmd.Context(), project, args[0], yes)
		},
	}
	rm.Flags().BoolVar(&yes, "yes", false, "remove without asking")

	var q client.ContextQuery
	var searchJSON bool
	search := &cobra.Command{
		Use:   "search QUERY",
		Short: "Search the knowledge base as an agent does",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			q.Q = args[0]
			return d.searchContext(cmd.Context(), project, q, searchJSON)
		},
	}
	sf := search.Flags()
	sf.StringSliceVar(&q.Kinds, "kind", nil, "search only these comma-separated `KINDS`: "+strings.Join(client.ContextKinds, ", "))
	sf.IntVar(&q.Limit, "limit", 0, fmt.Sprintf("show at most `N` results, 1-%d (default 10)", client.MaxContextList))
	sf.BoolVar(&searchJSON, "json", false, "print the API's results as JSON")

	cmd.AddCommand(add, ls, show, rm, search, newContextBudgetCmd(d, &project))
	return cmd
}

func newContextBudgetCmd(d Deps, project *string) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "budget",
		Short: "Show or set how much of the knowledge base each session may receive",
		Long: fmt.Sprintf(`Each session may receive a set number of bytes of knowledge-base results
from zentri_search_context. Once a session has received its budget, a
search tells the agent the budget is spent instead of answering, and zt
status shows what went in. The budget is the project's, and a change
applies to running sessions at their next search.

The default is 64 KiB. A lead sets it from 0 to %d bytes; 0 keeps agents
out of the knowledge base. People searching with zt context search are not
charged.`, client.MaxContextBudget),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return d.showContextBudget(cmd.Context(), *project, asJSON)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the project as JSON")
	show := &cobra.Command{
		Use:   "show",
		Short: "Show the project's context budget",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return d.showContextBudget(cmd.Context(), *project, asJSON)
		},
	}
	show.Flags().BoolVar(&asJSON, "json", false, "print the project as JSON")
	set := &cobra.Command{
		Use:   "set SIZE",
		Short: "Set the project's context budget (lead or admin)",
		Long: `SIZE is bytes, or a number with a KiB or MiB suffix: 65536, 64KiB, 1MiB.
0 keeps agents out of the knowledge base.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.setContextBudget(cmd.Context(), *project, args[0], asJSON)
		},
	}
	set.Flags().BoolVar(&asJSON, "json", false, "print the project as JSON")
	cmd.AddCommand(show, set)
	return cmd
}

// parseSize reads a byte count with an optional KiB or MiB suffix.
func parseSize(arg string) (int64, error) {
	s := strings.TrimSpace(arg)
	mult := int64(1)
	for _, u := range []struct {
		suffix string
		mult   int64
	}{{"KiB", 1 << 10}, {"MiB", 1 << 20}} {
		if n, ok := strings.CutSuffix(s, u.suffix); ok {
			s, mult = strings.TrimSpace(n), u.mult
			break
		}
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 0 || n > client.MaxContextBudget/mult {
		return 0, fmt.Errorf("SIZE %q is not 0 to %d bytes; write bytes or a KiB or MiB size, like 64KiB", client.Clean(arg), client.MaxContextBudget)
	}
	return n * mult, nil
}

// bytesText prints n bytes the way people set them.
func bytesText(n int64) string {
	switch {
	case n >= 1<<20 && n%(1<<20) == 0:
		return fmt.Sprintf("%d MiB", n>>20)
	case n >= 1<<10 && n%(1<<10) == 0:
		return fmt.Sprintf("%d KiB", n>>10)
	}
	return fmt.Sprintf("%d bytes", n)
}

func (d Deps) showContextBudget(ctx context.Context, project string, asJSON bool) error {
	c, err := d.connect()
	if err != nil {
		return err
	}
	p, err := d.project(ctx, c, project)
	if err != nil {
		return err
	}
	if asJSON {
		return writeJSON(d.Stdout, p)
	}
	writeBudget(d.Stdout, p)
	return nil
}

func writeBudget(w io.Writer, p client.Project) {
	if p.ContextBudgetBytes == 0 {
		fmt.Fprintf(w, "%s's context budget is 0: agents may not search its knowledge base.\n", client.Clean(p.Name))
		return
	}
	fmt.Fprintf(w, "Each session in %s may receive %s of knowledge-base results.\n", client.Clean(p.Name), bytesText(p.ContextBudgetBytes))
}

func (d Deps) setContextBudget(ctx context.Context, project, arg string, asJSON bool) error {
	n, err := parseSize(arg)
	if err != nil {
		return err
	}
	c, err := d.connect()
	if err != nil {
		return err
	}
	p, err := d.project(ctx, c, project)
	if err != nil {
		return err
	}
	p, err = c.api.UpdateProject(ctx, p.ID, client.ProjectUpdate{ContextBudgetBytes: &n})
	if client.HasStatus(err, http.StatusForbidden) {
		return fmt.Errorf("only a lead or admin may set the context budget: %w", err)
	}
	if err != nil {
		return err
	}
	if asJSON {
		return writeJSON(d.Stdout, p)
	}
	writeBudget(d.Stdout, p)
	return nil
}

// readDocument reads a document's text from file, or stdin for "-", and
// checks it the way the coordinator does, before anything is sent.
func (d Deps) readDocument(file string) (string, error) {
	r := d.Stdin
	if file != "-" {
		f, err := os.Open(file) //nolint:gosec // G304: the person names the file.
		if err != nil {
			return "", err
		}
		defer f.Close()
		r = f
	}
	b, err := io.ReadAll(io.LimitReader(r, client.MaxContextBody+1))
	if err != nil {
		return "", err
	}
	switch {
	case len(b) > client.MaxContextBody:
		return "", fmt.Errorf("%s is over %d bytes; split it into smaller documents", file, client.MaxContextBody)
	case !utf8.Valid(b) || strings.IndexByte(string(b), 0) >= 0:
		return "", fmt.Errorf("%s is not UTF-8 text; the knowledge base takes text only", file)
	case strings.TrimSpace(string(b)) == "":
		return "", fmt.Errorf("%s is empty", file)
	}
	return string(b), nil
}

func (d Deps) addContext(ctx context.Context, project, title, file string, asJSON bool) error {
	if title == "" || len(title) > client.MaxContextTitle || strings.ContainsAny(title, "\r\n") {
		return fmt.Errorf("--title must be one line of 1 to %d bytes", client.MaxContextTitle)
	}
	body, err := d.readDocument(file)
	if err != nil {
		return err
	}
	c, err := d.connect()
	if err != nil {
		return err
	}
	p, err := d.project(ctx, c, project)
	if err != nil {
		return err
	}
	doc, err := c.api.AddContext(ctx, p.ID, client.ContextInput{Title: title, Body: body})
	if client.HasStatus(err, http.StatusForbidden) {
		return fmt.Errorf("only an engineer or above in %s may add documents: %w", client.Clean(p.Name), err)
	}
	if err != nil {
		return err
	}
	if asJSON {
		return writeJSON(d.Stdout, doc)
	}
	fmt.Fprintf(d.Stdout, "Added document %s to %s: %s (%d bytes)\n", short(doc.ID), client.Clean(p.Name), truncate(doc.Title, 80), doc.Bytes)
	if doc.Redacted {
		fmt.Fprintln(d.Stdout, "The secret scan redacted part of it before it was stored.")
	}
	if !doc.Embedded {
		fmt.Fprintln(d.Stdout, "The embedder was unavailable, so it ranks by its words only.")
	}
	return nil
}

func (d Deps) listContext(ctx context.Context, project string, asJSON bool) error {
	c, err := d.connect()
	if err != nil {
		return err
	}
	p, err := d.project(ctx, c, project)
	if err != nil {
		return err
	}
	docs, err := c.api.ContextDocuments(ctx, p.ID)
	if err != nil {
		return err
	}
	if docs == nil {
		docs = []client.ContextDocument{}
	}
	if asJSON {
		return writeJSON(d.Stdout, map[string]any{"documents": docs})
	}
	if len(docs) == 0 {
		fmt.Fprintf(d.Stdout, "%s has no documents; add one with zt context add.\n", client.Clean(p.Name))
		return nil
	}
	tw := tabwriter.NewWriter(d.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tBY\tAGE\tBYTES\tTITLE")
	for _, doc := range docs {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%s\n", short(doc.ID), who(doc.Author), span(d.Now().Sub(doc.CreatedAt)), doc.Bytes, truncate(doc.Title, 60))
	}
	return tw.Flush()
}

// document reads the document arg names in the project.
func (d Deps) document(ctx context.Context, c connection, project, arg string) (client.Project, client.ContextDocument, error) {
	p, err := d.project(ctx, c, project)
	if err != nil {
		return client.Project{}, client.ContextDocument{}, err
	}
	id, err := resolveID(arg, "document", func() ([]string, error) {
		docs, err := c.api.ContextDocuments(ctx, p.ID)
		ids := make([]string, len(docs))
		for i, doc := range docs {
			ids[i] = doc.ID
		}
		return ids, err
	})
	if err != nil {
		return p, client.ContextDocument{}, err
	}
	doc, err := c.api.ContextDocument(ctx, p.ID, id)
	if client.HasStatus(err, http.StatusNotFound) {
		return p, client.ContextDocument{}, fmt.Errorf("no document %s in %s; zt context ls lists them", client.Clean(arg), client.Clean(p.Name))
	}
	return p, doc, err
}

func (d Deps) showContext(ctx context.Context, project, arg string, asJSON bool) error {
	c, err := d.connect()
	if err != nil {
		return err
	}
	_, doc, err := d.document(ctx, c, project, arg)
	if err != nil {
		return err
	}
	if asJSON {
		return writeJSON(d.Stdout, doc)
	}
	writeDocument(d.Stdout, doc)
	return nil
}

func writeDocument(w io.Writer, doc client.ContextDocument) {
	fmt.Fprintf(w, "Document %s: %s\n", short(doc.ID), truncate(doc.Title, 200))
	fmt.Fprintf(w, "Added by %s on %s, %d bytes.\n", who(doc.Author), stamp(doc.CreatedAt), doc.Bytes)
	if doc.Redacted {
		fmt.Fprintln(w, "The secret scan redacted part of it.")
	}
	writeBlock(w, "Text:", doc.Body)
}

func (d Deps) removeContext(ctx context.Context, project, arg string, yes bool) error {
	if !yes && !d.IsTTY() {
		return decisionNeeded("zt context rm asks before it removes a document; rerun with --yes (zt asks only on a terminal)")
	}
	c, err := d.connect()
	if err != nil {
		return err
	}
	p, doc, err := d.document(ctx, c, project, arg)
	if err != nil {
		return err
	}
	if !yes {
		writeDocument(d.Stderr, doc)
		if !d.agree(fmt.Sprintf("Remove document %s?", short(doc.ID))) {
			fmt.Fprintln(d.Stderr, "Nothing changed.")
			return nil
		}
	}
	err = c.api.RemoveContext(ctx, p.ID, doc.ID)
	if client.HasStatus(err, http.StatusForbidden) {
		return fmt.Errorf("only its author or a lead may remove document %s: %w", short(doc.ID), err)
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(d.Stdout, "Removed document %s: %s\n", short(doc.ID), truncate(doc.Title, 80))
	return nil
}

func (d Deps) searchContext(ctx context.Context, project string, q client.ContextQuery, asJSON bool) error {
	switch {
	case strings.TrimSpace(q.Q) == "" || len(q.Q) > client.MaxContextQuery:
		return fmt.Errorf("the query must be 1 to %d bytes", client.MaxContextQuery)
	case q.Limit < 0 || q.Limit > client.MaxContextList:
		return fmt.Errorf("--limit %d is out of range 1-%d", q.Limit, client.MaxContextList)
	}
	for i, k := range q.Kinds {
		q.Kinds[i] = strings.TrimSpace(k)
		if !slices.Contains(client.ContextKinds, q.Kinds[i]) {
			return fmt.Errorf("--kind %q is not one of %s", q.Kinds[i], strings.Join(client.ContextKinds, ", "))
		}
	}
	c, err := d.connect()
	if err != nil {
		return err
	}
	p, err := d.project(ctx, c, project)
	if err != nil {
		return err
	}
	res, err := c.api.SearchContext(ctx, p.ID, q)
	if err != nil {
		return err
	}
	if res == nil {
		res = []client.ContextResult{}
	}
	if asJSON {
		return writeJSON(d.Stdout, map[string]any{"results": res})
	}
	if len(res) == 0 {
		fmt.Fprintf(d.Stdout, "Nothing in %s's knowledge base matches.\n", client.Clean(p.Name))
		return nil
	}
	for _, r := range res {
		by := ""
		if r.Author != nil {
			by = " by " + who(*r.Author)
		}
		fmt.Fprintf(d.Stdout, "%.2f  %-8s %s  %s%s\n", r.Score, client.Clean(r.Kind), short(r.ID), truncate(r.Title, 70), by)
		fmt.Fprintf(d.Stdout, "      %s\n", truncate(r.Snippet, 140))
	}
	return nil
}
