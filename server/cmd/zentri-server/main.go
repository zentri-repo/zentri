// SPDX-License-Identifier: Apache-2.0

// Command zentri-server runs the Zentri coordinator.
package main

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	lic "zentri.dev/zentri/pkg/license"
	"zentri.dev/zentri/pkg/version"
	"zentri.dev/zentri/server/internal/api"
	"zentri.dev/zentri/server/internal/audit"
	"zentri.dev/zentri/server/internal/auth"
	"zentri.dev/zentri/server/internal/automerge"
	"zentri.dev/zentri/server/internal/claims"
	"zentri.dev/zentri/server/internal/clock"
	"zentri.dev/zentri/server/internal/decisions"
	"zentri.dev/zentri/server/internal/intents"
	"zentri.dev/zentri/server/internal/kb"
	"zentri.dev/zentri/server/internal/license"
	"zentri.dev/zentri/server/internal/mergecheck"
	"zentri.dev/zentri/server/internal/notices"
	"zentri.dev/zentri/server/internal/notify"
	"zentri.dev/zentri/server/internal/plans"
	"zentri.dev/zentri/server/internal/prd"
	"zentri.dev/zentri/server/internal/projects"
	"zentri.dev/zentri/server/internal/questions"
	"zentri.dev/zentri/server/internal/report"
	"zentri.dev/zentri/server/internal/router"
	"zentri.dev/zentri/server/internal/runners"
	"zentri.dev/zentri/server/internal/sessions"
	"zentri.dev/zentri/server/internal/slack"
	"zentri.dev/zentri/server/internal/stats"
	"zentri.dev/zentri/server/internal/store"
	"zentri.dev/zentri/server/internal/telemetry"
	"zentri.dev/zentri/server/internal/triggers"
)

// Environment variables the coordinator reads.
const (
	envAddr        = "ZENTRI_ADDR"
	envDatabaseURL = "ZENTRI_DATABASE_URL"
	envMigrateURL  = "ZENTRI_MIGRATE_DATABASE_URL"
	envAdminToken  = "ZENTRI_BOOTSTRAP_ADMIN_TOKEN_FILE" //nolint:gosec // A variable name, not a credential.
)

// envSlackRetryBase sets the first retry delay of a Slack delivery
// (ADR-0010 section 6).
const envSlackRetryBase = "ZENTRI_SLACK_RETRY_BASE"

// exitError ends the process with code after printing nothing more.
type exitError struct{ code int }

func (e exitError) Error() string { return fmt.Sprintf("exit %d", e.code) }

func main() {
	err := run(os.Args[1:], os.Stdout, os.Stderr)
	var ee exitError
	switch {
	case err == nil:
	case errors.As(err, &ee):
		os.Exit(ee.code)
	default:
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(args []string, stdout, stderr io.Writer) error {
	// M0 shipped -version as a flag. Keep it working next to the subcommand.
	if len(args) == 1 && (args[0] == "-version" || args[0] == "--version") {
		fmt.Fprintln(stdout, version.String("zentri-server"))
		return nil
	}
	root := newRootCmd(stdout)
	root.SetArgs(args)
	root.SetOut(stdout)
	root.SetErr(stderr)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return root.ExecuteContext(ctx)
}

func newRootCmd(stdout io.Writer) *cobra.Command {
	root := &cobra.Command{
		Use:           "zentri-server",
		Short:         "The Zentri coordinator",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.CompletionOptions.DisableDefaultCmd = true
	root.AddCommand(newServeCmd(stdout), newMigrateCmd(stdout), newAuditCmd(), newIntentsCmd(stdout), newOverlapCmd(), newVersionCmd())
	return root
}

func newVersionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print version information",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, _ []string) {
			fmt.Fprintln(cmd.OutOrStdout(), version.String("zentri-server"))
		},
	}
}

func newServeCmd(stdout io.Writer) *cobra.Command {
	var (
		addr            string
		noMigrate       bool
		sweepInterval   time.Duration
		reembedInterval time.Duration
	)
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Run the coordinator HTTP API",
		Long: `Run the coordinator HTTP API.

Environment:
  ZENTRI_DATABASE_URL                Postgres URL the coordinator serves with (required)
  ZENTRI_MIGRATE_DATABASE_URL        Postgres URL of the schema owner, for migrations (default ZENTRI_DATABASE_URL)
  ZENTRI_ADDR                        Listen address (default :8080)
  ZENTRI_BOOTSTRAP_ADMIN_TOKEN_FILE  File holding the first admin token. Without it, the token is generated and printed once.
  ZENTRI_SLACK_RETRY_BASE            First retry delay of a Slack delivery, doubling up to 15m (default 10s)
  OTEL_EXPORTER_OTLP_ENDPOINT        Turns on OpenTelemetry trace export
` + modelEnvHelpText,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return serve(cmd.Context(), stdout, serveConfig{
				addr: addr, noMigrate: noMigrate, sweepInterval: sweepInterval, reembedInterval: reembedInterval,
			})
		},
	}
	cmd.Flags().StringVar(&addr, "addr", envOr(envAddr, ":8080"), "listen address (env "+envAddr+")")
	cmd.Flags().BoolVar(&noMigrate, "no-migrate", false, "skip applying migrations at start")
	cmd.Flags().DurationVar(&sweepInterval, "sweep-interval", time.Minute, "how often to abandon stale sessions, expire claims, prune idle claim rate buckets, run the question and decision sweeps, and prune Slack deliveries older than 30 days")
	cmd.Flags().DurationVar(&reembedInterval, "reembed-interval", time.Minute, "how often to embed intents stored while the embedder was down")
	return cmd
}

type serveConfig struct {
	addr            string
	noMigrate       bool
	sweepInterval   time.Duration
	reembedInterval time.Duration
}

func serve(ctx context.Context, stdout io.Writer, cfg serveConfig) error {
	log := telemetry.NewLogger(stdout, slog.LevelInfo)
	dsn, err := databaseURL()
	if err != nil {
		return err
	}
	if cfg.sweepInterval <= 0 || cfg.reembedInterval <= 0 {
		return errors.New("--sweep-interval and --reembed-interval must be positive")
	}
	models, err := modelsFromEnv(os.Getenv, true)
	if err != nil {
		return err
	}
	retryBase, err := slackRetryBase(os.Getenv)
	if err != nil {
		return err
	}
	if !cfg.noMigrate {
		if err := store.Migrate(ctx, migrateURL(dsn), log); err != nil {
			return err
		}
	}
	pool, err := store.Open(ctx, dsn)
	if err != nil {
		return err
	}
	defer pool.Close()

	tracing, err := telemetry.SetupTracing(ctx, version.Version)
	if err != nil {
		return fmt.Errorf("tracing: %w", err)
	}
	defer func() {
		shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = tracing.Shutdown(shutdown)
	}()

	clk := clock.Real{}
	metrics := telemetry.NewMetrics()
	authSvc := auth.NewService(pool, clk, log)
	claimSvc := claims.NewService(pool, clk, metrics)
	sessionSvc := sessions.NewService(pool, clk, claimSvc, metrics, log)
	if err := checkEmbedder(ctx, models.Embedder, models.Timeout, log); err != nil {
		return err
	}
	if models.Sealer == nil {
		log.Info("raw prompts are not stored", "reason", envDataKeyFile+" is unset")
		if models.Judge != nil {
			log.Warn("the LLM judge is off", "reason", "it reads raw prompts, and "+envDataKeyFile+" is unset")
		}
	}
	routerSvc := router.NewService(pool, clk, models.Tiebreaker)
	models.Router = routerSvc
	intentSvc := intents.NewService(pool, clk, models.Config, metrics, log)
	// The in-app notices are the record (ADR-0009, section 7). Each one for a
	// Slack-linked user also writes a Slack outbox row in its own
	// transaction, and the bot leases those (ADR-0010), so no external
	// channel registers here.
	notifier := notify.New(log)
	questionSvc := questions.NewService(pool, clk, questions.Config{Intents: intentSvc, Phraser: models.Phraser,
		Notifier: notifier}, log)
	decisionSvc := decisions.NewService(pool, clk, decisions.Config{Intents: intentSvc, Notifier: notifier}, log)
	slackSvc := slack.NewService(pool, clk, metrics, log, retryBase)
	projectSvc := projects.NewService(pool, clk)
	// Triggers register as their owner, queued (ADR-0021). Webhook triggers
	// need the data key to seal their HMAC keys.
	triggerSvc := triggers.NewService(pool, clk, intentSvc, projectSvc, models.Sealer, log)
	// Runners lease dispatched intents (ADR-0019); a lead may let some
	// triggers dispatch their intents with no person.
	runnerSvc := runners.NewService(pool, clk, intentSvc, routerSvc, sessionSvc, log)
	triggerSvc.SetDispatcher(runnerSvc)

	if _, err := authSvc.Bootstrap(ctx, os.Getenv(envAdminToken), stdout); err != nil {
		return err
	}
	// The license only turns on ee/ features (ADR-0013), so a failed read
	// logs and the hourly reload tries again.
	keys, err := lic.TrustedKeys()
	if err != nil {
		return err
	}
	licenseSvc := license.NewService(license.NewStore(pool), clk, keys, log)
	if err := licenseSvc.Load(ctx); err != nil {
		log.Error("license: load", "error", err)
	}

	mergeSvc, reportSvc := mergecheck.NewService(pool, clk), report.NewService(pool)
	srv := &http.Server{
		Addr: cfg.addr,
		Handler: api.New(api.Deps{
			DB:       pool,
			Auth:     authSvc,
			Projects: projectSvc,
			Sessions: sessionSvc,
			Claims:   claimSvc,
			Notices:  notices.NewService(pool, clk),
			Intents:  intentSvc,
			Plans:    plans.NewService(pool, clk, intentSvc, log),
			// The merge check reads and writes nothing (ADR-0008).
			MergeCheck: mergeSvc,
			// The report reads and writes nothing either (ADR-0020).
			Report:    reportSvc,
			Automerge: automerge.NewService(pool, clk, mergeSvc, reportSvc, sessionSvc),
			Questions: questionSvc,
			Decisions: decisionSvc,
			PRD:       prd.NewService(pool, clk, intentSvc, log),
			Context:   kb.NewService(pool, clk, intentSvc, log),
			Stats:     stats.NewService(pool, clk),
			Router:    routerSvc,
			Metrics:   metrics,
			// Beyond loopback, /metrics needs a token (ADR-0008).
			MetricsPublic: api.LoopbackAddr(cfg.addr),
			EmbedderModel: models.Embedder.Model(),
			Tracing:       tracing,
			Log:           log,
			Clock:         clk,
			// Identity links and the delivery outbox (ADR-0010).
			Slack:    slackSvc,
			License:  licenseSvc,
			Triggers: triggerSvc,
			Runners:  runnerSvc,
		}),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    64 << 10,
	}

	sweepCtx, stopSweep := context.WithCancel(ctx)
	defer stopSweep()
	go sessionSvc.Run(sweepCtx, cfg.sweepInterval)
	go intentSvc.Run(sweepCtx, cfg.reembedInterval)
	go questionSvc.Run(sweepCtx, cfg.sweepInterval)
	go decisionSvc.Run(sweepCtx, cfg.sweepInterval)
	go licenseSvc.Run(sweepCtx, time.Hour)
	go slackSvc.Run(sweepCtx, cfg.sweepInterval)
	go authSvc.RunJoinPrune(sweepCtx, cfg.sweepInterval)
	// Schedules have minute precision, so they are checked at least twice a
	// minute.
	go triggerSvc.Run(sweepCtx, min(cfg.sweepInterval, 30*time.Second))
	go runnerSvc.Run(sweepCtx, cfg.sweepInterval)

	go func() {
		<-ctx.Done()
		// ctx is already done, so the drain gets its own deadline.
		shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()
	log.Info("listening", "addr", cfg.addr, "version", version.Version, "tracing", tracing.Enabled(),
		"embedding_model", intentSvc.EmbeddingModel(), "llm", models.LLM != nil, "license", licenseSvc.Status().Phase())
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	// Let sends already handed to channels finish.
	notifier.Wait()
	log.Info("stopped")
	return nil
}

func newMigrateCmd(stdout io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "migrate",
		Short: "Manage the database schema",
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "up",
		Short: "Apply every pending migration",
		Long: `Apply every pending migration.

Connects with ZENTRI_MIGRATE_DATABASE_URL, or ZENTRI_DATABASE_URL when that is unset.
Migrations are forward-only.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			dsn, err := databaseURL()
			if err != nil {
				return err
			}
			log := telemetry.NewLogger(stdout, slog.LevelInfo)
			if err := store.Migrate(cmd.Context(), migrateURL(dsn), log); err != nil {
				return err
			}
			log.Info("migrations up to date")
			return nil
		},
	})
	return cmd
}

func newAuditCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "audit",
		Short: "Inspect the audit log",
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "verify",
		Short: "Check the audit log's hash chain",
		Long: `Walk the audit log in order and recompute every hash.

Prints the number of rows checked and the hash of the last one. Keep that
head hash somewhere else: comparing it later shows whether rows were removed
from the end, which the chain alone cannot show. Exits 1 when the chain is
broken. Connects with ZENTRI_DATABASE_URL.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			dsn, err := databaseURL()
			if err != nil {
				return err
			}
			pool, err := store.Open(cmd.Context(), dsn)
			if err != nil {
				return err
			}
			defer pool.Close()
			rep, err := audit.Verify(cmd.Context(), pool)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if !rep.OK() {
				fmt.Fprintf(out, "audit chain BROKEN at seq %d: %s (%d rows verified before it)\n", rep.BrokenSeq, rep.Reason, rep.Rows)
				return exitError{code: 1}
			}
			fmt.Fprintf(out, "audit chain ok: %d rows, head %s\n", rep.Rows, hex.EncodeToString(rep.Head))
			return nil
		},
	})
	return cmd
}

func databaseURL() (string, error) {
	dsn := os.Getenv(envDatabaseURL)
	if dsn == "" {
		return "", errors.New(envDatabaseURL + " is required")
	}
	return dsn, nil
}

func migrateURL(fallback string) string { return envOr(envMigrateURL, fallback) }

// slackRetryBase reads ZENTRI_SLACK_RETRY_BASE. Unset means the default,
// and anything but a positive duration is an error.
func slackRetryBase(getenv func(string) string) (time.Duration, error) {
	v := getenv(envSlackRetryBase)
	if v == "" {
		return slack.DefaultRetryBase, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("%s must be a positive duration such as 10s, not %q", envSlackRetryBase, v)
	}
	return d, nil
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
