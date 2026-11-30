// SPDX-License-Identifier: Apache-2.0

package main

import (
	"cmp"
	"encoding/json"
	"errors"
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
	"zentri.dev/zentri/server/internal/modelclient"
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
			svc := intents.NewService(pool, clock.Real{}, models.Config, telemetry.NewMetrics(), log)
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
		dataset, embedder, cacheDir      string
		heldout                          []string
		text, judgeExisting, embedPrefix string
		extract, judge, asJSON           bool
		judgeFloor, judgeCeiling         float64
		judgeTop                         int
	)
	cmd := &cobra.Command{
		Use:   "calibrate",
		Short: "Score the classifier on a labeled dataset",
		Long: `Replay a labeled dataset of prompt pairs (examples/intents/pairs.jsonl)
through extraction, embedding, and classification, and print precision and
recall for each class. It reports the shipped defaults for the embedder,
the best thresholds a sweep finds on the set, and a two-fold held-out score
that shows how much the sweep overfits. With --heldout it also scores a
separate set with the defaults and the swept thresholds, and fits nothing on
it. It needs no database.

The embedder comes from ZENTRI_EMBEDDER and its variables, or --embedder.
--extract and --judge use the chat model from ZENTRI_LLM_BASE_URL and its
variables. --cache keeps model answers on disk so a rerun is fast; latency
is only meaningful without it.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			getenv := func(k string) string {
				switch {
				case k == envEmbedder && embedder != "":
					return embedder
				case k == envLLMSteps && os.Getenv(envLLMBaseURL) != "":
					return "extract,judge"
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
			if cmd.Flags().Changed("embed-prefix") {
				if strings.ToLower(getenv(envEmbedder)) != "ollama" {
					return errors.New("--embed-prefix needs the ollama embedder")
				}
				if models.Embedder, err = modelclient.NewOllama(modelclient.OllamaConfig{
					BaseURL: getenv(envEmbedBaseURL), Model: getenv(envEmbedModel), Prefix: &embedPrefix,
					Timeout: models.Timeout, Cache: cache,
				}); err != nil {
					return err
				}
			}
			opt := intents.CalibrateOptions{ScoreOptions: intents.ScoreOptions{
				Text: text, JudgeFloor: judgeFloor, JudgeCeiling: judgeCeiling, JudgeTop: judgeTop, JudgeExisting: judgeExisting,
				Budget: intents.CheckModelBudget,
			}}
			if (extract || judge) && models.Judge == nil {
				return fmt.Errorf("--extract and --judge need %s", envLLMBaseURL)
			}
			if extract {
				opt.Extractor = models.LLM
			}
			if judge {
				opt.Judge = models.Judge
			}
			pairs, err := loadPairs(dataset)
			if err != nil {
				return err
			}
			for _, path := range heldout {
				ps, err := loadPairs(path)
				if err != nil {
					return err
				}
				opt.HeldOut = append(opt.HeldOut, intents.HeldOutSet{Name: heldOutName(path), Pairs: ps})
			}
			rep, err := intents.CalibrateWith(cmd.Context(), pairs, models.Embedder, opt)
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
	f := cmd.Flags()
	f.StringVar(&dataset, "dataset", "examples/intents/pairs.jsonl", "labeled pairs, JSON Lines")
	f.StringArrayVar(&heldout, "heldout", nil, "a labeled set to score without fitting on it; repeat for more sets")
	f.StringVar(&embedder, "embedder", "", "hash, ollama, or openai (default "+envEmbedder+")")
	f.StringVar(&embedPrefix, "embed-prefix", "", "text put before each prompt the ollama embedder reads (an experiment)")
	f.StringVar(&text, "text", intents.TextNormalized, "what is embedded: normalized, raw, or summary")
	f.BoolVar(&extract, "extract", false, "run the LLM extractor on both prompts")
	f.BoolVar(&judge, "judge", false, "ask the LLM judge about each pair at or above --judge-floor")
	f.Float64Var(&judgeFloor, "judge-floor", 0.3, "lowest cosine the judge reads; the sweep places judge_cosine at or above it")
	f.Float64Var(&judgeCeiling, "judge-ceiling", 0, "cosine from which the judge is not asked, as duplicate_cosine is in a check; 0 asks at any cosine")
	f.IntVar(&judgeTop, "judge-top", 0, "score each pair as a check: the judge reads the closest N of the set's existing tasks and the most blocking class wins; 0 judges only the pair's own task")
	f.StringVar(&judgeExisting, "judge-existing", intents.JudgeSeesRaw, "what the judge reads of the existing task: raw or stored")
	f.StringVar(&cacheDir, "cache", "", "directory that keeps model answers between runs")
	f.BoolVar(&asJSON, "json", false, "print the full report as JSON")
	return cmd
}

// heldOutName names a held-out set by its directory, such as "heldout-v2"
// for examples/intents/heldout-v2/pairs.jsonl, or by its file name.
func heldOutName(path string) string {
	clean := filepath.Clean(path)
	if base := filepath.Base(clean); base != "pairs.jsonl" {
		return strings.TrimSuffix(base, filepath.Ext(base))
	}
	return filepath.Base(filepath.Dir(clean))
}

func loadPairs(path string) ([]intents.Pair, error) {
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	pairs, err := intents.LoadPairs(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return pairs, nil
}

func printReport(w io.Writer, rep intents.Report) {
	fmt.Fprintf(w, "embedder %s, text %s, %d pairs\n", rep.Embedder, rep.Text, rep.Pairs)
	if rep.Extractor != "" || rep.Judge != "" {
		fmt.Fprintf(w, "extractor %s, judge %s\n", cmp.Or(rep.Extractor, "none"), cmp.Or(rep.Judge, "none"))
	}
	printStats(w, rep.Stats, rep.Latency, rep.Retrieval)
	fmt.Fprintln(w)
	printResult(w, "shipped defaults", rep.Defaults)
	printResult(w, "best on this set", rep.Best)
	fmt.Fprintf(w, "two-fold macro F1 (fit on one half, scored on the other): %.3f, %.3f\n\n", rep.HeldOutF1[0], rep.HeldOutF1[1])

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
	for _, h := range rep.HeldOut {
		fmt.Fprintf(w, "\nheld-out set %s, %d pairs, nothing fitted on it\n", h.Name, h.Pairs)
		printStats(w, h.Stats, h.Latency, h.Retrieval)
		fmt.Fprintln(w)
		printResult(w, "held-out at the shipped defaults", h.Defaults)
		printResult(w, "held-out at the thresholds fitted above", h.Fitted)
	}
}

func printStats(w io.Writer, st intents.ScoreStats, l intents.Latency, r intents.Retrieval) {
	fmt.Fprintf(w, "model time per check: p50 %.0f ms, p95 %.0f ms, max %.0f ms over %d checks\n", l.P50MS, l.P95MS, l.MaxMS, l.Samples)
	fmt.Fprintf(w, "duplicates without a shared ticket whose own task is the closest 1, 3, 5: %d, %d, %d of %d\n", r.Top1, r.Top3, r.Top5, r.Pairs)
	if st.Judged > 0 || st.ExtractFailures > 0 {
		fmt.Fprintf(w, "%d judge calls, %d judge failures (%d checks stopped), %d extractor failures\n",
			st.Judged, st.JudgeFailures, st.CheckFailures, st.ExtractFailures)
	}
}

func printResult(w io.Writer, title string, r intents.Result) {
	t := r.Thresholds
	fmt.Fprintf(w, "%s: duplicate_cosine %.2f, partial_cosine %.2f, area_jaccard %.1f, judge_cosine %.2f\n",
		title, t.DuplicateCosine, t.PartialCosine, t.AreaJaccard, t.JudgeCosine)
	fmt.Fprintf(w, "  accuracy %.3f, macro F1 %.3f\n", r.Accuracy, r.MacroF1)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', tabwriter.AlignRight)
	fmt.Fprintln(tw, "  class\tsupport\tpredicted\tprecision\t95% CI\trecall\t95% CI\tF1\t")
	for _, c := range domain.IntentClasses {
		st := r.Classes[c]
		fmt.Fprintf(tw, "  %s\t%d\t%d\t%.3f\t%.2f-%.2f\t%.3f\t%.2f-%.2f\t%.3f\t\n", c, st.Support, st.Predicted,
			st.Precision, st.PrecisionCI[0], st.PrecisionCI[1], st.Recall, st.RecallCI[0], st.RecallCI[1], st.F1)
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
