// SPDX-License-Identifier: Apache-2.0

// Command zentri-github-check runs the Zentri merge check as a GitHub App.
// It serves GitHub webhooks on /webhook and creates a zentri/merge-check
// check run on each pull request it can map to a project.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"zentri.dev/zentri/integrations/github-check/app"
	"zentri.dev/zentri/pkg/version"
)

const shutdownTimeout = 30 * time.Second

func main() {
	err := run(os.Args[1:], os.Getenv, os.Stdout, os.Stderr)
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp):
	default:
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(args []string, getenv func(string) string, stdout, stderr io.Writer) error {
	cfg, err := app.LoadConfig(args, getenv, stderr)
	if errors.Is(err, app.ErrVersion) {
		_, err = fmt.Fprintln(stdout, version.String("zentri-github-check"))
		return err
	}
	if err != nil {
		return err
	}
	log := slog.New(slog.NewJSONHandler(stderr, nil))

	h := app.NewHandler(app.HandlerConfig{
		WebhookSecret: cfg.WebhookSecret,
		Repos:         cfg.Repos,
		GitHub:        app.NewGitHubClient(cfg.GitHubAPIURL, cfg.AppID, cfg.PrivateKey),
		Coordinator:   app.NewCoordinatorClient(cfg.ServerURL, cfg.IntegrationToken),
		Logger:        log,
	})
	mux := http.NewServeMux()
	mux.Handle("/webhook", h)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, "ok\n")
	})
	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	served := make(chan error, 1)
	go func() { served <- srv.ListenAndServe() }()
	log.Info("listening", "addr", cfg.Addr, "app_id", cfg.AppID, "repositories", cfg.Repos.Len(),
		"version", version.Version)

	select {
	case err := <-served:
		return err
	case <-ctx.Done():
	}
	log.Info("shutting down")
	sctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	err = srv.Shutdown(sctx)
	h.Wait()
	return err
}
