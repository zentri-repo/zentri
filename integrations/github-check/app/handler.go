// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

const (
	// MaxBodyBytes caps a webhook body. GitHub caps its payloads at 25 MiB.
	MaxBodyBytes = 25 << 20

	defaultMaxInFlight = 4
	// jobTimeout bounds listing files and running the check.
	jobTimeout = 2 * time.Minute
	// postTimeout bounds creating the check run. It starts after the job,
	// so a slow coordinator cannot use it up.
	postTimeout   = 30 * time.Second
	maxTitleBytes = 255
)

// HandlerConfig configures NewHandler.
type HandlerConfig struct {
	WebhookSecret Secret
	Repos         RepoMap
	GitHub        GitHub
	Coordinator   Coordinator
	Logger        *slog.Logger
	// MaxInFlight caps checks that run at once. A delivery past the cap gets
	// 503. Zero means 4.
	MaxInFlight int
	// Automerge turns on the auto-merge eligibility check run (ADR-0022).
	Automerge bool
	// AppID, when set, is the only App whose check runs a Re-run reruns.
	AppID int64
	// Events, when set, takes what happens to run pull requests: their
	// state and human reviews (ADR-0025). It needs the runs:pr token.
	Events PREvents
}

// Handler serves GitHub webhooks. It answers within GitHub's 10-second
// delivery timeout and runs each check in the background.
type Handler struct {
	secret      []byte
	repos       RepoMap
	github      GitHub
	coordinator Coordinator
	log         *slog.Logger
	slots       chan struct{}
	jobs        sync.WaitGroup
	automerge   bool
	appID       int64
	events      PREvents
}

// NewHandler returns a webhook handler.
func NewHandler(cfg HandlerConfig) *Handler {
	log := cfg.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	n := cfg.MaxInFlight
	if n <= 0 {
		n = defaultMaxInFlight
	}
	return &Handler{
		secret:      []byte(cfg.WebhookSecret.Reveal()),
		repos:       cfg.Repos,
		github:      cfg.GitHub,
		coordinator: cfg.Coordinator,
		log:         log,
		slots:       make(chan struct{}, n),
		automerge:   cfg.Automerge,
		appID:       cfg.AppID,
		events:      cfg.Events,
	}
}

// Wait blocks until every background check has finished.
func (h *Handler) Wait() { h.jobs.Wait() }

// ServeHTTP verifies the signature over the raw body before it parses
// anything. It never logs the body or a header value it has not validated.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		reply(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	log := h.log.With("remote", r.RemoteAddr)
	if id := r.Header.Get("X-GitHub-Delivery"); isUUID(id) {
		log = log.With("delivery", id)
	}

	// Two signature headers are refused, so no proxy can choose which one
	// counts.
	sigs := r.Header.Values(SignatureHeader)
	if len(sigs) > 1 {
		h.refuse(w, log, ErrSignatureMalformed)
		return
	}
	sig, err := parseSignature(r.Header.Get(SignatureHeader))
	if err != nil {
		h.refuse(w, log, err)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxBodyBytes))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			log.Warn("webhook refused", "reason", "body over the cap", "max_bytes", MaxBodyBytes)
			reply(w, http.StatusRequestEntityTooLarge, "body too large")
			return
		}
		log.Warn("webhook refused", "reason", "body read failed")
		reply(w, http.StatusBadRequest, "body read failed")
		return
	}
	if err := checkSignature(h.secret, body, sig); err != nil {
		h.refuse(w, log, err)
		return
	}

	event := r.Header.Get("X-GitHub-Event")
	switch event {
	case "ping":
		log.Info("webhook ping")
		reply(w, http.StatusOK, "pong")
	case "pull_request":
		h.pullRequest(w, log, body)
	case "pull_request_review":
		h.review(w, log, body)
	case "check_run":
		h.checkRun(w, log, body)
	default:
		log.Debug("webhook ignored", "event", cleanLine(event, 64))
		reply(w, http.StatusOK, "ignored")
	}
}

func (h *Handler) refuse(w http.ResponseWriter, log *slog.Logger, err error) {
	log.Warn("webhook refused", "reason", err.Error())
	reply(w, http.StatusUnauthorized, "signature refused")
}

func (h *Handler) pullRequest(w http.ResponseWriter, log *slog.Logger, body []byte) {
	report, err := h.runPREvent(log, "pull_request", body)
	if err != nil {
		// The check may still run; only the report is dropped.
		log.Warn("pull request event not reported", "reason", err.Error())
	}
	pr, handled, err := parsePullRequest(body)
	if err != nil {
		log.Warn("pull_request refused", "reason", err.Error())
		reply(w, http.StatusBadRequest, "invalid pull_request event")
		return
	}
	if !handled {
		if report != nil {
			h.spawn(w, log, report)
			return
		}
		log.Debug("pull_request ignored", "action", cleanLine(pr.Action, 64))
		reply(w, http.StatusOK, "ignored")
		return
	}
	checks := []string{CheckName}
	if h.automerge {
		checks = append(checks, AutomergeCheckName)
	}
	h.start(w, log, pr, checks, report)
}

// review reports a person's review of a run pull request.
func (h *Handler) review(w http.ResponseWriter, log *slog.Logger, body []byte) {
	report, err := h.runPREvent(log, "pull_request_review", body)
	switch {
	case err != nil:
		log.Warn("pull_request_review refused", "reason", err.Error())
		reply(w, http.StatusBadRequest, "invalid pull_request_review event")
	case report == nil:
		log.Debug("pull_request_review ignored")
		reply(w, http.StatusOK, "ignored")
	default:
		h.spawn(w, log, report)
	}
}

// runPREvent returns the job that reports a run pull request event, or nil
// when the App does not report it: reporting is off, the event is not about
// a run pull request, or the repository maps to no project.
func (h *Handler) runPREvent(log *slog.Logger, event string, body []byte) (func(), error) {
	if h.events == nil {
		return nil, nil
	}
	d, ok, err := parseRunPREvent(event, body)
	if err != nil || !ok {
		return nil, err
	}
	project, mapped := h.repos.Project(d.Repo)
	if !mapped {
		return nil, nil
	}
	d.Event.ProjectID = project
	log = log.With("repo", d.Repo.String(), "pull_request", d.Event.Number, "action", cleanLine(d.Action, 64), "project_id", project)
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), postTimeout)
		defer cancel()
		err := h.events.RecordPullRequestEvent(ctx, d.Event)
		var refused *RefusedError
		switch {
		case errors.As(err, &refused) && refused.Status == http.StatusNotFound:
			log.Info("pull request event not reported: the coordinator did not queue this pull request")
		case err != nil:
			log.Error("pull request event not reported", "error", err)
		default:
			log.Info("pull request event reported", "event", event)
		}
	}, nil
}

// spawn runs job in the background, within the in-flight cap.
func (h *Handler) spawn(w http.ResponseWriter, log *slog.Logger, job func()) {
	select {
	case h.slots <- struct{}{}:
	default:
		log.Warn("too many jobs in flight; redeliver the webhook to run this one")
		reply(w, http.StatusServiceUnavailable, "busy")
		return
	}
	h.jobs.Add(1)
	go func() {
		defer h.jobs.Done()
		defer func() { <-h.slots }()
		job()
	}()
	reply(w, http.StatusAccepted, "accepted")
}

// checkRun handles Re-run on one of the App's check runs. It runs that one
// check again for the pull request at the check run's commit.
func (h *Handler) checkRun(w http.ResponseWriter, log *slog.Logger, body []byte) {
	rr, handled, err := parseCheckRun(body)
	switch {
	case errors.Is(err, errNoPullRequest):
		log.Info("check_run rerequested for no pull request at its commit; nothing to rerun", "check", rr.Check)
		reply(w, http.StatusOK, "no pull request")
		return
	case err != nil:
		log.Warn("check_run refused", "reason", err.Error())
		reply(w, http.StatusBadRequest, "invalid check_run event")
		return
	case !handled:
		log.Debug("check_run ignored", "action", cleanLine(rr.PullRequest.Action, 64))
		reply(w, http.StatusOK, "ignored")
		return
	}
	if h.appID != 0 && rr.AppID != h.appID {
		log.Debug("check_run of another App ignored", "check", rr.Check)
		reply(w, http.StatusOK, "ignored")
		return
	}
	if rr.Check == AutomergeCheckName && !h.automerge {
		log.Info("auto-merge check is off; rerun ignored")
		reply(w, http.StatusOK, "ignored")
		return
	}
	h.start(w, log, rr.PullRequest, []string{rr.Check}, nil)
}

// start runs checks for pr in the background, within the in-flight cap,
// after report when there is one.
func (h *Handler) start(w http.ResponseWriter, log *slog.Logger, pr PullRequest, checks []string, report func()) {
	log = log.With("repo", pr.Repo.String(), "pull_request", pr.Number, "head_sha", pr.HeadSHA, "action", pr.Action)
	project, ok := h.repos.Project(pr.Repo)
	if !ok {
		log.Warn("repository not mapped to a project; no check run", "installation_id", pr.InstallationID)
		reply(w, http.StatusOK, "repository not mapped")
		return
	}
	log = log.With("project_id", project)
	h.spawn(w, log, func() {
		if report != nil {
			report()
		}
		h.check(log, pr, project, checks)
	})
}

// check lists the pull request's files once, runs each check, and creates
// its check run. It never passes a pull request it could not check.
func (h *Handler) check(log *slog.Logger, pr PullRequest, project string, checks []string) {
	ctx, cancel := context.WithTimeout(context.Background(), jobTimeout)
	files, blocked := h.files(ctx, log, pr)
	cancel()
	for _, name := range checks {
		var run CheckRun
		if blocked != nil {
			run = blocked(name)
		} else {
			ctx, cancel := context.WithTimeout(context.Background(), jobTimeout)
			run = h.verdict(ctx, log, pr, project, name, files)
			cancel()
		}
		run.Name = name
		run.HeadSHA = pr.HeadSHA
		run.Title = cleanLine(run.Title, maxTitleBytes)
		run.Summary = truncateOutput(run.Summary)

		ctx, cancel := context.WithTimeout(context.Background(), postTimeout)
		err := h.github.CreateCheckRun(ctx, pr.InstallationID, pr.Repo, run)
		cancel()
		if err != nil {
			log.Error("check run not created", "check", name, "conclusion", run.Conclusion, "error", err)
			continue
		}
		log.Info("check run created", "check", name, "conclusion", run.Conclusion)
	}
}

const retryHint = "Push a commit, press Re-run on the check, or redeliver the webhook from the App's advanced settings, to run the check again."

// checkLabel names a check in a check run's text.
func checkLabel(name string) string {
	if name == AutomergeCheckName {
		return "Zentri auto-merge eligibility"
	}
	return "Zentri merge check"
}

// files lists the pull request's changed paths. When a check cannot run on
// them, it returns instead the failing check run for each check.
func (h *Handler) files(ctx context.Context, log *slog.Logger, pr PullRequest) ([]string, func(name string) CheckRun) {
	if pr.FromFork && strings.HasPrefix(pr.HeadRef, sessionBranchPrefix) {
		return nil, func(string) CheckRun {
			return CheckRun{
				Conclusion: Failure,
				Title:      "Fork branch has a Zentri session name",
				Summary: "The head branch comes from a fork but starts with `zentri/`, like a Zentri session branch. " +
					"A fork cannot stand in for a session. Rename the branch, or push it to this repository.",
			}
		}
	}
	files, err := h.github.PullRequestFiles(ctx, pr.InstallationID, pr.Repo, pr.Number)
	if errors.Is(err, ErrTooManyFiles) || len(files) > MaxFiles {
		return nil, func(name string) CheckRun {
			return CheckRun{
				Conclusion: Failure,
				Title:      "Pull request is too large to check",
				Summary: fmt.Sprintf("This pull request changes %d paths or more. GitHub lists at most %d files, "+
					"so the %s cannot see every change. Split the pull request.", MaxFiles, MaxFiles, strings.TrimPrefix(checkLabel(name), "Zentri ")),
			}
		}
	}
	if err != nil {
		log.Error("pull request files not listed", "error", err)
		return nil, func(name string) CheckRun {
			return CheckRun{
				Conclusion: Failure,
				Title:      checkLabel(name) + " could not run",
				Summary:    "The App could not list this pull request's files from GitHub. " + retryHint,
			}
		}
	}
	return files, nil
}

func (h *Handler) verdict(ctx context.Context, log *slog.Logger, pr PullRequest, project, name string, files []string) CheckRun {
	req := MergeCheckRequest{
		HeadRef:     pr.HeadRef,
		HeadSHA:     pr.HeadSHA,
		BaseRef:     pr.BaseRef,
		PullRequest: pr.Number,
		Files:       files,
	}
	if name == AutomergeCheckName {
		res, err := h.coordinator.AutomergeCheck(ctx, project, req)
		if err != nil {
			log.Error("auto-merge check did not run", "error", err)
			return coordinatorFailure(name, err)
		}
		return automergeRun(res)
	}
	res, err := h.coordinator.MergeCheck(ctx, project, req)
	if err != nil {
		log.Error("merge check did not run", "error", err)
		return coordinatorFailure(name, err)
	}
	return resultRun(res)
}

// coordinatorFailure fails the check when the coordinator gave no verdict.
// A neutral conclusion would pass a required check, so the App never sets
// one.
func coordinatorFailure(name string, err error) CheckRun {
	label := checkLabel(name)
	run := CheckRun{Conclusion: Failure, Title: label + " could not run"}
	switch {
	case errors.Is(err, ErrCoordinatorRefused):
		run.Summary = "The Zentri coordinator refused the check: " + escapeMarkdown(cleanLine(err.Error(), 1024)) + "\n\n" + retryHint
	case errors.Is(err, ErrCoordinatorBadResponse):
		run.Summary = "The Zentri coordinator sent a reply that is not a " + strings.TrimPrefix(label, "Zentri ") + " result. " + retryHint
	default:
		run.Summary = "The Zentri coordinator did not answer. The check fails closed, " +
			"because GitHub counts a neutral check as passing. " + retryHint
	}
	return run
}

func resultRun(res MergeCheckResult) CheckRun {
	run := CheckRun{Conclusion: res.Conclusion}
	if res.Conclusion == Success {
		run.Title = "Zentri merge check passed"
	} else {
		run.Title = fmt.Sprintf("Zentri merge check failed with %d findings", len(res.Findings))
		if len(res.Findings) == 1 {
			run.Title = "Zentri merge check failed with 1 finding"
		}
	}
	var summary strings.Builder
	summary.WriteString(escapeMarkdown(cleanText(res.Summary)))
	if res.SessionID != "" {
		summary.WriteString("\n\nSession: " + escapeMarkdown(cleanLine(res.SessionID, 64)))
	}
	run.Summary = summary.String()
	run.Text = findingsText(res.Findings)
	return run
}

// findingsText lists the findings in a code block, so a path renders as
// written and cannot inject Markdown. It stays under GitHub's cap and keeps
// the closing fence.
func findingsText(findings []Finding) string {
	if len(findings) == 0 {
		return ""
	}
	var lines strings.Builder
	for i, f := range findings {
		if i > 0 {
			lines.WriteByte('\n')
		}
		subject := cleanLine(f.Path, 4096)
		if f.DecisionID != "" {
			subject = "decision " + cleanLine(f.DecisionID, 64)
		}
		fmt.Fprintf(&lines, "%s: %s (session %s, intent %s)",
			cleanLine(f.Rule, 64), subject, cleanLine(f.SessionID, 64), cleanLine(f.IntentID, 64))
	}
	return codeBlock(lines.String())
}

// codeBlock fences body so it renders as written and cannot inject
// Markdown. It stays under GitHub's cap and keeps the closing fence.
func codeBlock(body string) string {
	fence := codeFence(body)
	room := maxOutputBytes - 2*len(fence) - 2
	if len(body) > room {
		body = truncateBytes(body, room-len(truncatedMarker)) + truncatedMarker
	}
	return fence + "\n" + body + "\n" + fence
}

func isUUID(s string) bool {
	_, err := uuid.Parse(s)
	return err == nil && len(s) == 36
}

func reply(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, msg+"\n")
}
