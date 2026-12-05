// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v4"

	"zentri.dev/zentri/cli/internal/client"
)

// maxBudgetsFile caps what zt reads from a budgets file.
const maxBudgetsFile = 1 << 20

func newAutomergeCmd(d Deps) *cobra.Command {
	var project string
	cmd := &cobra.Command{
		Use:   "automerge",
		Short: "Show or set the project's auto-merge eligibility check",
		Long: `The zentri/automerge-eligible check passes when a pull request needs no
person: the merge check passes, the session's report says risk: low, nothing
is left to settle, no overlap was reported, and every budget holds for the
values CI reported. Zentri never merges; make the check required and turn on
GitHub's auto-merge. Leads turn the check on and set the budgets; anyone in
the org may read them.`,
		Args: cobra.NoArgs,
	}
	cmd.PersistentFlags().StringVar(&project, "project", "", projectHelp)

	var asJSON bool
	show := &cobra.Command{
		Use:   "show",
		Short: "Show whether the check is on, and the budgets",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return d.showAutomerge(cmd.Context(), project, asJSON)
		},
	}
	show.Flags().BoolVar(&asJSON, "json", false, "print the API's settings as JSON")

	toggle := func(use, short string, on bool) *cobra.Command {
		return &cobra.Command{
			Use:   use,
			Short: short,
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				return d.updateAutomerge(cmd.Context(), project, client.AutomergeUpdate{Enabled: &on})
			},
		}
	}

	var clearAll bool
	budgets := &cobra.Command{
		Use:   "budgets [FILE]",
		Short: "Replace the budgets with those in a zentri.budgets.yml file (leads only)",
		Long: `Replace the project's budgets with those in FILE, by default
zentri.budgets.yml. The coordinator keeps them; a pull request that edits
the file changes nothing until a lead runs this again. The file looks like:

  budgets:
    - metric: bundle_kb
      max: 250
    - metric: coverage_pct
      min: 80

Each budget names a metric CI reports and exactly one of max and min.
--clear removes every budget.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var list []client.Budget
			if clearAll {
				if len(args) > 0 {
					return errors.New("pass a FILE or --clear, not both")
				}
				list = []client.Budget{}
			} else {
				path := "zentri.budgets.yml"
				if len(args) > 0 {
					path = args[0]
				}
				var err error
				if list, err = readBudgets(path); err != nil {
					return err
				}
			}
			return d.updateAutomerge(cmd.Context(), project, client.AutomergeUpdate{Budgets: &list})
		},
	}
	budgets.Flags().BoolVar(&clearAll, "clear", false, "remove every budget")

	cmd.AddCommand(show,
		toggle("enable", "Turn the eligibility check on (leads only)", true),
		toggle("disable", "Turn the eligibility check off; it then always fails (leads only)", false),
		budgets)
	return cmd
}

// readBudgets reads a budgets file. Unknown keys are refused, so a typo
// such as "maximum" never leaves a budget without a limit unnoticed.
func readBudgets(path string) ([]client.Budget, error) {
	f, err := os.Open(path) //nolint:gosec // The lead names the file.
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, maxBudgetsFile+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxBudgetsFile {
		return nil, fmt.Errorf("%s is over 1 MiB", path)
	}
	var doc struct {
		Budgets []client.Budget `yaml:"budgets"`
	}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	for i, b := range doc.Budgets {
		if (b.Max == nil) == (b.Min == nil) {
			return nil, fmt.Errorf("%s: budget %d (%s) needs exactly one of max and min", path, i+1, client.Clean(b.Metric))
		}
	}
	if doc.Budgets == nil {
		doc.Budgets = []client.Budget{}
	}
	return doc.Budgets, nil
}

func (d Deps) showAutomerge(ctx context.Context, project string, asJSON bool) error {
	c, err := d.connect()
	if err != nil {
		return err
	}
	p, err := d.project(ctx, c, project)
	if err != nil {
		return err
	}
	s, err := c.api.Automerge(ctx, p.ID)
	if err != nil {
		return err
	}
	if asJSON {
		return writeJSON(d.Stdout, s)
	}
	d.printAutomerge(client.Clean(p.Name), s)
	return nil
}

func (d Deps) updateAutomerge(ctx context.Context, project string, u client.AutomergeUpdate) error {
	c, err := d.connect()
	if err != nil {
		return err
	}
	p, err := d.project(ctx, c, project)
	if err != nil {
		return err
	}
	s, err := c.api.UpdateAutomerge(ctx, p.ID, u)
	if client.HasStatus(err, http.StatusForbidden) {
		return fmt.Errorf("only a lead of %s may change auto-merge eligibility: %w", client.Clean(p.Name), err)
	}
	if err != nil {
		return err
	}
	d.printAutomerge(client.Clean(p.Name), s)
	return nil
}

func (d Deps) printAutomerge(name string, s client.AutomergeSettings) {
	state := "off: the check always fails"
	if s.Enabled {
		state = "on"
	}
	fmt.Fprintf(d.Stdout, "Auto-merge eligibility for %s is %s.\n", name, state)
	if s.UpdatedBy != nil && s.UpdatedAt != nil {
		fmt.Fprintf(d.Stdout, "  changed   %s by %s\n", s.UpdatedAt.UTC().Format(time.DateTime), client.Clean(*s.UpdatedBy))
	}
	if len(s.Budgets) == 0 {
		fmt.Fprintln(d.Stdout, "  budgets   none")
		return
	}
	fmt.Fprintln(d.Stdout, "  budgets:")
	for _, b := range s.Budgets {
		limit := "?"
		switch {
		case b.Max != nil:
			limit = "max " + strconv.FormatFloat(*b.Max, 'g', -1, 64)
		case b.Min != nil:
			limit = "min " + strconv.FormatFloat(*b.Min, 'g', -1, 64)
		}
		fmt.Fprintf(d.Stdout, "    %-24s %s\n", client.Clean(b.Metric), limit)
	}
}
