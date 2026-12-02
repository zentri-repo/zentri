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

	"zentri.dev/zentri/server/internal/modelclient"
	"zentri.dev/zentri/server/internal/overlap"
	"zentri.dev/zentri/server/internal/store"
)

func newOverlapCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "overlap",
		Short: "Maintain symbol overlap matching",
	}
	cmd.AddCommand(newOverlapCalibrateCmd(), newOverlapCalibrateDocsCmd())
	return cmd
}

// nameSimilarity opens ZENTRI_DATABASE_URL and returns Postgres pg_trgm
// similarity(), the function the coordinator matches names with.
func nameSimilarity(ctx context.Context) (overlap.Similarity, func(), error) {
	dsn, err := databaseURL()
	if err != nil {
		return nil, nil, err
	}
	pool, err := store.Open(ctx, dsn)
	if err != nil {
		return nil, nil, err
	}
	sim := func(ctx context.Context, a, b string) (float64, error) {
		var s float64
		err := pool.QueryRow(ctx, `SELECT similarity($1, $2)::float8`, a, b).Scan(&s)
		return s, err
	}
	return sim, pool.Close, nil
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
			ctx := cmd.Context()
			sim, closeDB, err := nameSimilarity(ctx)
			if err != nil {
				return err
			}
			defer closeDB()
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

func newOverlapCalibrateDocsCmd() *cobra.Command {
	var dataset, embedder, cacheDir string
	var heldOut []string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "calibrate-docs",
		Short: "Pick the doc-text threshold for near-duplicate symbols from labeled pairs",
		Long: `Score labeled symbol pairs with doc comments as the coordinator matches a
snapshot (ADR-0017). A pair is flagged when its names match, by
Normalize or by pg_trgm similarity() at the shipped name threshold, or
when the cosine of its two doc texts reaches a threshold. The doc
threshold with the best F0.5 from 0.30 to 0.99 in steps of 0.01 on
--dataset alone is picked, among those that flag at most 0.1% of the
dataset's unlabeled pairs (two symbols of one kind from different labeled
pairs); a tie goes to the higher threshold. Each
--heldout set is then scored by names alone, at the picked threshold, and
at the shipped one, with 95% Wilson intervals on precision and recall.

The doc scorer follows the embedder, from ZENTRI_EMBEDDER and its
variables or --embedder: the offline hash embedder gets the lexical scorer,
and any other embedder reads the docs itself. Name similarity comes from
the Postgres at ZENTRI_DATABASE_URL, which only runs SELECT similarity().
--cache keeps embedder answers on disk so a rerun is fast.`,
		Example: `  ZENTRI_EMBEDDER=ollama ZENTRI_EMBED_MODEL=embeddinggemma:300m \
  zentri-server overlap calibrate-docs --dataset examples/symbols/docs/pairs.jsonl \
    --heldout examples/symbols/docs/heldout/pairs.jsonl`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			getenv := func(k string) string {
				if k == envEmbedder && embedder != "" {
					return embedder
				}
				return os.Getenv(k)
			}
			var cache modelclient.Cache
			if cacheDir != "" {
				cache = dirCache{dir: filepath.Clean(cacheDir)}
			}
			models, err := modelsFromEnvCached(getenv, false, cache)
			if err != nil {
				return err
			}
			scorer := overlap.CalibrationScorer(models.Embedder)
			sim, closeDB, err := nameSimilarity(ctx)
			if err != nil {
				return err
			}
			defer closeDB()
			tuning, err := scoreDocSet(ctx, dataset, sim, scorer)
			if err != nil {
				return err
			}
			var held []overlap.DocSet
			for _, p := range heldOut {
				s, err := scoreDocSet(ctx, p, sim, scorer)
				if err != nil {
					return err
				}
				held = append(held, s)
			}
			rep := overlap.CalibrateDocs(scorer, tuning, held)
			if asJSON {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(rep)
			}
			printDocReport(cmd.OutOrStdout(), rep)
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&dataset, "dataset", "examples/symbols/docs/pairs.jsonl", "labeled doc pairs that pick the threshold")
	f.StringArrayVar(&heldOut, "heldout", nil, "labeled doc pairs scored at the picked threshold only (repeatable)")
	f.StringVar(&embedder, "embedder", "", "hash, ollama, or openai (default "+envEmbedder+")")
	f.StringVar(&cacheDir, "cache", "", "directory that keeps embedder answers between runs")
	f.BoolVar(&asJSON, "json", false, "print the report, with the whole sweep, as JSON")
	return cmd
}

func scoreDocSet(ctx context.Context, path string, sim overlap.Similarity, scorer overlap.DocScorer) (overlap.DocSet, error) {
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return overlap.DocSet{}, err
	}
	defer func() { _ = f.Close() }()
	pairs, err := overlap.LoadDocPairs(f)
	if err != nil {
		return overlap.DocSet{}, fmt.Errorf("%s: %w", path, err)
	}
	set, err := overlap.ScoreDocs(ctx, heldOutName(path), pairs, sim, scorer)
	if err != nil {
		return overlap.DocSet{}, fmt.Errorf("%s: %w", path, err)
	}
	return set, nil
}

func printDocReport(w io.Writer, rep overlap.DocReport) {
	shipped := "none"
	if rep.Shipped > 0 {
		shipped = fmt.Sprintf("%.2f", rep.Shipped)
	}
	fmt.Fprintf(w, "doc scorer %s: picked threshold %.2f on %s (shipped %s)\n\n", rep.Model, rep.Threshold,
		rep.Tuning.Name, shipped)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "set\tpairs\twith docs\trule\tTP\tFP\tFN\tTN\tprecision [95% CI]\trecall [95% CI]\tF0.5\tunlabeled flagged")
	for _, s := range append([]overlap.DocSetReport{rep.Tuning}, rep.HeldOut...) {
		fmt.Fprintf(tw, "%s\t%d\t%d\tnames only\t%d\t%d\t%d\t%d\t%s\t%s\t%.3f\t-\n", s.Name, s.Pairs, s.WithDocs,
			s.NameOnly.TP, s.NameOnly.FP, s.NameOnly.FN, s.NameOnly.TN, interval(s.NameOnly.Precision),
			interval(s.NameOnly.Recall), s.NameOnly.F05)
		points := []overlap.DocPoint{s.Chosen}
		if s.Shipped != nil {
			points = append(points, *s.Shipped)
		}
		for i, p := range points {
			rule := fmt.Sprintf("names or doc >= %.2f", p.Threshold)
			if i == 1 {
				rule += " (shipped)"
			}
			fmt.Fprintf(tw, "%s\t%d\t%d\t%s\t%d\t%d\t%d\t%d\t%s\t%s\t%.3f\t%d of %d\n", s.Name, s.Pairs, s.WithDocs, rule,
				p.TP, p.FP, p.FN, p.TN, interval(p.Precision), interval(p.Recall), p.F05, p.Background, s.BackgroundPairs)
		}
	}
	_ = tw.Flush()
	for _, s := range append([]overlap.DocSetReport{rep.Tuning}, rep.HeldOut...) {
		fmt.Fprintf(w, "\nmisses on %s at %.2f (%d):\n", s.Name, rep.Threshold, len(s.Misses))
		for _, m := range s.Misses {
			doc := "none"
			if m.DocSimilarity != nil {
				doc = fmt.Sprintf("%.3f", *m.DocSimilarity)
			}
			fmt.Fprintf(w, "  %s %s %s %q %q name %.3f doc %s\n", m.ID, m.Label, m.Category, m.A, m.B, m.NameSimilarity, doc)
		}
	}
}
