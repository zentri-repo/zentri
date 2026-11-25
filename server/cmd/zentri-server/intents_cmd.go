// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"zentri.dev/zentri/server/internal/clock"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/intents"
	"zentri.dev/zentri/server/internal/store"
	"zentri.dev/zentri/server/internal/telemetry"
)

func newIntentsCmd(stdout io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "intents",
		Short: "Maintain the intent pipeline",
	}
	cmd.AddCommand(newReembedCmd(stdout), newCalibrateCmd())
	return cmd
}

func newReembedCmd(stdout io.Writer) *cobra.Command {
	var all bool
	cmd := &cobra.Command{
		Use:   "reembed",
		Short: "Embed intents that have no vector from the configured embedder",
		Long: `Embed every active, queued, or done intent that has no vector: those
stored while the embedder was down. The coordinator also does this in the
background. With --all, also replace vectors from other embedding models,
which is how a project moves to a new embedder: matching compares only
vectors of the same model.

Connects with ZENTRI_DATABASE_URL and reads the model variables that serve
reads.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			dsn, err := databaseURL()
			if err != nil {
				return err
			}
			models, err := modelsFromEnv(os.Getenv, false)
			if err != nil {
				return err
			}
			log := telemetry.NewLogger(stdout, slog.LevelInfo)
			if err := checkEmbedder(cmd.Context(), models.Embedder, models.Timeout, log); err != nil {
				return err
			}
			pool, err := store.Open(cmd.Context(), dsn)
			if err != nil {
				return err
			}
			defer pool.Close()
			svc := intents.NewService(pool, clock.Real{}, models, telemetry.NewMetrics(), log)
			st, err := svc.Reembed(cmd.Context(), all)
			fmt.Fprintf(cmd.OutOrStdout(), "re-embedded %d intents with %s, %d failed\n", st.Embedded, svc.EmbeddingModel(), st.Failed)
			if err != nil {
				return err
			}
			if st.Failed > 0 {
				return exitError{code: 1}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "also replace vectors from other embedding models")
	return cmd
}

func newCalibrateCmd() *cobra.Command {
	var (
		dataset  string
		embedder string
		asJSON   bool
	)
	cmd := &cobra.Command{
		Use:   "calibrate",
		Short: "Score the classifier on a labeled dataset",
		Long: `Replay a labeled dataset of prompt pairs (examples/intents/pairs.jsonl)
through extraction, embedding, and classification, and print precision and
recall for each class. It reports the shipped defaults for the embedder,
the best thresholds a sweep finds on the set, and a two-fold held-out score
that shows how much the sweep overfits. It needs no database.

The embedder comes from ZENTRI_EMBEDDER and its variables, or --embedder.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			getenv := os.Getenv
			if embedder != "" {
				getenv = func(k string) string {
					if k == envEmbedder {
						return embedder
					}
					return os.Getenv(k)
				}
			}
			models, err := modelsFromEnv(getenv, false)
			if err != nil {
				return err
			}
			f, err := os.Open(filepath.Clean(dataset))
			if err != nil {
				return err
			}
			defer func() { _ = f.Close() }()
			pairs, err := intents.LoadPairs(f)
			if err != nil {
				return fmt.Errorf("%s: %w", dataset, err)
			}
			rep, err := intents.Calibrate(cmd.Context(), pairs, models.Embedder)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if asJSON {
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				return enc.Encode(rep)
			}
			printReport(out, rep)
			return nil
		},
	}
	cmd.Flags().StringVar(&dataset, "dataset", "examples/intents/pairs.jsonl", "labeled pairs, JSON Lines")
	cmd.Flags().StringVar(&embedder, "embedder", "", "hash, ollama, or openai (default "+envEmbedder+")")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the full report as JSON")
	return cmd
}

func printReport(w io.Writer, rep intents.Report) {
	fmt.Fprintf(w, "embedder %s, %d pairs\n\n", rep.Embedder, rep.Pairs)
	printResult(w, "shipped defaults", rep.Defaults)
	printResult(w, "best on this set", rep.Best)
	fmt.Fprintf(w, "held-out macro F1 (fit on one half, scored on the other): %.3f, %.3f\n\n", rep.HeldOutF1[0], rep.HeldOutF1[1])

	fmt.Fprintln(w, "cosine by kind (min, median, max):")
	kinds := make([]string, 0, len(rep.CosineByKind))
	for k := range rep.CosineByKind {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, k := range kinds {
		c := rep.CosineByKind[k]
		fmt.Fprintf(tw, "  %s\t%.3f\t%.3f\t%.3f\n", k, c[0], c[1], c[2])
	}
	_ = tw.Flush()
	fmt.Fprintf(w, "\nmisses at the shipped defaults (%d):\n", len(rep.Defaults.Misses))
	for _, m := range rep.Defaults.Misses {
		fmt.Fprintln(w, "  "+m)
	}
}

func printResult(w io.Writer, title string, r intents.Result) {
	t := r.Thresholds
	fmt.Fprintf(w, "%s: duplicate_cosine %.2f, partial_cosine %.2f, area_jaccard %.1f\n", title, t.DuplicateCosine, t.PartialCosine, t.AreaJaccard)
	fmt.Fprintf(w, "  accuracy %.3f, macro F1 %.3f\n", r.Accuracy, r.MacroF1)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', tabwriter.AlignRight)
	fmt.Fprintln(tw, "  class\tsupport\tpredicted\tprecision\trecall\tF1\t")
	for _, c := range domain.IntentClasses {
		st := r.Classes[c]
		fmt.Fprintf(tw, "  %s\t%d\t%d\t%.3f\t%.3f\t%.3f\t\n", c, st.Support, st.Predicted, st.Precision, st.Recall, st.F1)
	}
	_ = tw.Flush()
	kinds := make([]string, 0, len(r.Kinds))
	for k := range r.Kinds {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	parts := make([]string, 0, len(kinds))
	for _, k := range kinds {
		parts = append(parts, fmt.Sprintf("%s %d/%d", k, r.Kinds[k].Correct, r.Kinds[k].Pairs))
	}
	fmt.Fprintf(w, "  by kind: %s\n\n", strings.Join(parts, ", "))
}
