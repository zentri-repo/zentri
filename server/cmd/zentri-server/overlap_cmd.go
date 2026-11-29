// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"zentri.dev/zentri/server/internal/overlap"
	"zentri.dev/zentri/server/internal/store"
)

func newOverlapCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "overlap",
		Short: "Maintain symbol overlap matching",
	}
	cmd.AddCommand(newOverlapCalibrateCmd())
	return cmd
}

func newOverlapCalibrateCmd() *cobra.Command {
	var dataset string
	var heldOut []string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "calibrate",
		Short: "Pick the near-duplicate symbol threshold from labeled name pairs",
		Long: `Score labeled symbol name pairs with Postgres pg_trgm similarity(), the
function the coordinator matches with, and pick the threshold with the best
F0.5 from 0.30 to 0.95 in steps of 0.01 on --dataset alone; a tie goes to
the higher threshold. Each --heldout set is then scored at that threshold
and at the shipped one, with 95% Wilson intervals on precision and recall.

Connects with ZENTRI_DATABASE_URL and only runs SELECT similarity($1, $2);
any Postgres with pg_trgm installed will do.`,
		Example: `  zentri-server overlap calibrate --dataset examples/symbols/pairs.jsonl \
    --heldout examples/symbols/heldout/pairs.jsonl`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			dsn, err := databaseURL()
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			pool, err := store.Open(ctx, dsn)
			if err != nil {
				return err
			}
			defer pool.Close()
			sim := func(ctx context.Context, a, b string) (float64, error) {
				var s float64
				err := pool.QueryRow(ctx, `SELECT similarity($1, $2)::float8`, a, b).Scan(&s)
				return s, err
			}
			tuning, err := scoreSet(ctx, dataset, sim)
			if err != nil {
				return err
			}
			var held []overlap.Set
			for _, p := range heldOut {
				s, err := scoreSet(ctx, p, sim)
				if err != nil {
					return err
				}
				held = append(held, s)
			}
			rep := overlap.Calibrate(tuning, held)
			if asJSON {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(rep)
			}
			printOverlapReport(cmd.OutOrStdout(), rep)
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&dataset, "dataset", "examples/symbols/pairs.jsonl", "labeled pairs that pick the threshold")
	f.StringArrayVar(&heldOut, "heldout", nil, "labeled pairs scored at the picked threshold only (repeatable)")
	f.BoolVar(&asJSON, "json", false, "print the report, with the whole sweep, as JSON")
	return cmd
}

func scoreSet(ctx context.Context, path string, sim overlap.Similarity) (overlap.Set, error) {
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return overlap.Set{}, err
	}
	defer func() { _ = f.Close() }()
	pairs, err := overlap.LoadPairs(f)
	if err != nil {
		return overlap.Set{}, fmt.Errorf("%s: %w", path, err)
	}
	scored, err := overlap.Score(ctx, pairs, sim)
	if err != nil {
		return overlap.Set{}, fmt.Errorf("%s: %w", path, err)
	}
	return overlap.Set{Name: heldOutName(path), Pairs: scored}, nil
}

func printOverlapReport(w io.Writer, rep overlap.Report) {
	fmt.Fprintf(w, "picked threshold %.2f on %s (shipped %.2f)\n\n", rep.Threshold, rep.Tuning.Name, rep.Shipped)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "set\tpairs\tthreshold\tTP\tFP\tFN\tTN\tprecision [95% CI]\trecall [95% CI]\tF0.5")
	for _, s := range append([]overlap.SetReport{rep.Tuning}, rep.HeldOut...) {
		for _, p := range []overlap.Point{s.Chosen, s.Shipped} {
			fmt.Fprintf(tw, "%s\t%d\t%.2f\t%d\t%d\t%d\t%d\t%s\t%s\t%.3f\n", s.Name, s.Pairs, p.Threshold,
				p.TP, p.FP, p.FN, p.TN, interval(p.Precision), interval(p.Recall), p.F05)
		}
	}
	_ = tw.Flush()
	for _, s := range append([]overlap.SetReport{rep.Tuning}, rep.HeldOut...) {
		fmt.Fprintf(w, "\nmisses on %s at %.2f (%d):\n", s.Name, rep.Threshold, len(s.Misses))
		for _, m := range s.Misses {
			fmt.Fprintf(w, "  %s %s %q %q %.3f\n", m.ID, m.Label, m.A, m.B, m.Similarity)
		}
	}
}

func interval(i overlap.Interval) string {
	return fmt.Sprintf("%.3f [%.3f, %.3f]", i.Value, i.Low, i.High)
}
