// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"log/slog"
	"regexp"
	"time"

	"github.com/google/uuid"
)

// Poll settings for the pull request opener (ADR-0019, D3).
const (
	DefaultPollInterval = 20 * time.Second
	MinPollInterval     = 5 * time.Second
	MaxPollInterval     = 10 * time.Minute

	prLeaseMax     = 10
	prLeaseSeconds = 300
	// prItemTimeout bounds one pull request, GitHub calls and ack included.
	// prLeaseMax of them fit inside the lease.
	prItemTimeout = 25 * time.Second
)

// runBranch is a runner's session branch (ADR-0019, T86). The App opens a
// pull request from no other head.
var runBranch = regexp.MustCompile(`^zentri/[a-z0-9-]{1,200}-[0-9a-f]{8}$`)

// RunPullRequest is a leased pull request of a runner run.
type RunPullRequest struct {
	SessionID string `json:"session_id"`
	LeaseID   string `json:"lease_id"`
	Attempt   int    `json:"attempt"`
	ProjectID string `json:"project_id"`
	IntentID  string `json:"intent_id"`
	Branch    string `json:"branch"`
	Outcome   string `json:"outcome"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	Draft     bool   `json:"draft"`
}

// Ack outcomes.
const (
	AckOpened = "opened"
	AckRetry  = "retry"
	AckFailed = "failed"
)

// RunPRAck reports how one leased pull request went.
type RunPRAck struct {
	LeaseID string `json:"lease_id"`
	Outcome string `json:"outcome"`
	Number  int    `json:"number,omitempty"`
	URL     string `json:"url,omitempty"`
}

// RunPullRequests is the coordinator's queue of runner pull requests.
type RunPullRequests interface {
	LeasePullRequests(ctx context.Context, maxRows, leaseSeconds int) ([]RunPullRequest, error)
	AckPullRequest(ctx context.Context, sessionID string, ack RunPRAck) error
}

// LeasePullRequests implements RunPullRequests. The client's token needs
// runs:pr.
func (c *CoordinatorClient) LeasePullRequests(ctx context.Context, maxRows, leaseSeconds int) ([]RunPullRequest, error) {
	var out struct {
		PullRequests []RunPullRequest `json:"pull_requests"`
	}
	u := c.base.JoinPath("v1", "integrations", "github", "pull-requests", "lease")
	if err := c.post(ctx, u, map[string]int{"max": maxRows, "lease_seconds": leaseSeconds}, &out); err != nil {
		return nil, err
	}
	return out.PullRequests, nil
}

// AckPullRequest implements RunPullRequests.
func (c *CoordinatorClient) AckPullRequest(ctx context.Context, sessionID string, ack RunPRAck) error {
	id, err := uuid.Parse(sessionID)
	if err != nil {
		return errors.New("ack: session ID is not a UUID")
	}
	var out struct {
		Status string `json:"status"`
	}
	u := c.base.JoinPath("v1", "integrations", "github", "pull-requests", id.String(), "ack")
	return c.post(ctx, u, ack, &out)
}

// OpenerConfig configures NewOpener.
type OpenerConfig struct {
	Repos       RepoMap
	GitHub      PullRequestOpener
	Coordinator RunPullRequests
	Logger      *slog.Logger
	// Interval is the wait between polls. Zero means DefaultPollInterval.
	Interval time.Duration
}

// Opener opens the pull requests of runner runs. It polls the coordinator,
// which makes no outbound call (ADR-0019, D3).
type Opener struct {
	repos       RepoMap
	github      PullRequestOpener
	coordinator RunPullRequests
	log         *slog.Logger
	interval    time.Duration
}

// NewOpener returns an Opener.
func NewOpener(cfg OpenerConfig) *Opener {
	log := cfg.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	interval := cfg.Interval
	if interval <= 0 {
		interval = DefaultPollInterval
	}
	return &Opener{repos: cfg.Repos, github: cfg.GitHub, coordinator: cfg.Coordinator, log: log, interval: interval}
}

// Run polls until ctx ends. A full lease polls again at once.
func (o *Opener) Run(ctx context.Context) {
	for {
		n, err := o.PollOnce(ctx)
		if err != nil && ctx.Err() == nil {
			o.log.Warn("lease pull requests", "error", err.Error())
		}
		wait := o.interval
		if n == prLeaseMax {
			wait = 0
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// PollOnce leases due pull requests, opens each, and acks it. It returns
// how many it leased.
func (o *Opener) PollOnce(ctx context.Context) (int, error) {
	prs, err := o.coordinator.LeasePullRequests(ctx, prLeaseMax, prLeaseSeconds)
	if err != nil {
		return 0, err
	}
	for _, pr := range prs {
		if ctx.Err() != nil {
			// The leases run out and the rows come back.
			break
		}
		o.handle(ctx, pr)
	}
	return len(prs), nil
}

func (o *Opener) handle(ctx context.Context, pr RunPullRequest) {
	ctx, cancel := context.WithTimeout(ctx, prItemTimeout)
	defer cancel()
	log := o.log.With("session_id", cleanLine(pr.SessionID, 64), "attempt", pr.Attempt)
	ack := RunPRAck{LeaseID: pr.LeaseID, Outcome: AckRetry}
	repo, opened, err := o.open(ctx, pr)
	switch {
	case err == nil:
		ack.Outcome, ack.Number, ack.URL = AckOpened, opened.Number, opened.URL
		log.Info("pull request open", "repository", repo.String(), "number", opened.Number, "existing", opened.Existing)
	case errors.Is(err, errBadRow), errors.Is(err, ErrPullRequestRejected):
		ack.Outcome = AckFailed
		log.Warn("pull request not opened", "error", err.Error())
	default:
		log.Warn("pull request not opened yet", "error", err.Error())
	}
	if err := o.coordinator.AckPullRequest(ctx, pr.SessionID, ack); err != nil {
		// An unacked lease runs out, and the row comes back.
		log.Warn("ack pull request", "outcome", ack.Outcome, "error", err.Error())
	}
}

// errBadRow marks a leased row the App can never open: no retry helps.
var errBadRow = errors.New("leased row is not a runner pull request")

// errUnmapped means no single repository maps to the row's project. A
// repo map change may fix it, so the row is retried.
var errUnmapped = errors.New("no single repository maps to the project")

func (o *Opener) open(ctx context.Context, pr RunPullRequest) (Repo, OpenedPullRequest, error) {
	if !runBranch.MatchString(pr.Branch) {
		return Repo{}, OpenedPullRequest{}, errBadRow
	}
	if sid, err := uuid.Parse(pr.SessionID); err != nil || pr.Branch[len(pr.Branch)-8:] != sid.String()[28:] {
		return Repo{}, OpenedPullRequest{}, errBadRow
	}
	repo, ok := o.repos.Repo(pr.ProjectID)
	if !ok {
		return Repo{}, OpenedPullRequest{}, errUnmapped
	}
	title := cleanTitle(pr.Title, maxPRTitleBytes)
	if title == "" {
		title = pr.Branch
	}
	opened, err := o.github.OpenPullRequest(ctx, repo, NewPullRequest{Head: pr.Branch, Title: title, Body: pr.Body, Draft: pr.Draft})
	return repo, opened, err
}
