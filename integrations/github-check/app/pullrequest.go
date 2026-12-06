// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// Caps GitHub puts on a pull request (ADR-0019, D3).
const (
	maxPRTitleBytes = 256
	maxPRBodyBytes  = 65536
)

// ErrPullRequestRejected means GitHub refused the pull request with 422,
// such as for a branch it does not have or a draft the plan does not allow.
// Trying again does not help.
var ErrPullRequestRejected = errors.New("github rejected the pull request")

// NewPullRequest is a pull request to open from Head onto the repository's
// default branch.
type NewPullRequest struct {
	Head  string
	Title string
	Body  string
	Draft bool
}

// OpenedPullRequest is the pull request for a head branch. Existing is set
// when one was already there, open or closed, so none was created.
type OpenedPullRequest struct {
	Number   int
	URL      string
	Existing bool
}

// PullRequestOpener opens a runner's pull request.
type PullRequestOpener interface {
	// OpenPullRequest returns the pull request for pr.Head, creating it
	// when the branch has none.
	OpenPullRequest(ctx context.Context, repo Repo, pr NewPullRequest) (OpenedPullRequest, error)
}

// OpenPullRequest implements PullRequestOpener. Its installation token has
// pull_requests: write and metadata: read only.
func (c *GitHubClient) OpenPullRequest(ctx context.Context, repo Repo, pr NewPullRequest) (OpenedPullRequest, error) {
	installationID, err := c.repoInstallation(ctx, repo)
	if err != nil {
		return OpenedPullRequest{}, err
	}
	token, err := c.installationToken(ctx, installationID, repo, scopeOpener)
	if err != nil {
		return OpenedPullRequest{}, err
	}
	bearer := token.Reveal()

	// A pull request for the branch, from an earlier attempt whose ack was
	// lost or from a person, is the one to report.
	u := c.base.JoinPath("repos", repo.Owner, repo.Name, "pulls")
	u.RawQuery = url.Values{"head": {repo.Owner + ":" + pr.Head}, "state": {"all"}, "per_page": {"1"}}.Encode()
	var found []pullRequestReply
	if err := c.do(ctx, http.MethodGet, u, bearer, nil, http.StatusOK, &found, maxGitHubReply); err != nil {
		return OpenedPullRequest{}, fmt.Errorf("github: list pull requests: %w", err)
	}
	if len(found) > 0 {
		out, err := found[0].opened()
		out.Existing = true
		return out, err
	}

	var meta struct {
		DefaultBranch string `json:"default_branch"`
	}
	if err := c.do(ctx, http.MethodGet, c.base.JoinPath("repos", repo.Owner, repo.Name), bearer, nil, http.StatusOK, &meta, maxGitHubReply); err != nil {
		return OpenedPullRequest{}, fmt.Errorf("github: read repository: %w", err)
	}
	if meta.DefaultBranch == "" || meta.DefaultBranch != cleanLine(meta.DefaultBranch, 255) {
		return OpenedPullRequest{}, errors.New("github: read repository: no usable default branch")
	}
	body := map[string]any{
		"title":                 cleanTitle(pr.Title, maxPRTitleBytes),
		"head":                  pr.Head,
		"base":                  meta.DefaultBranch,
		"body":                  truncateBytes(cleanText(pr.Body), maxPRBodyBytes),
		"draft":                 pr.Draft,
		"maintainer_can_modify": false,
	}
	var created pullRequestReply
	err = c.do(ctx, http.MethodPost, c.base.JoinPath("repos", repo.Owner, repo.Name, "pulls"), bearer, body,
		http.StatusCreated, &created, maxGitHubReply)
	var st *statusError
	if errors.As(err, &st) && st.code == http.StatusUnprocessableEntity {
		return OpenedPullRequest{}, fmt.Errorf("%w: %w", ErrPullRequestRejected, err)
	}
	if err != nil {
		return OpenedPullRequest{}, fmt.Errorf("github: create pull request: %w", err)
	}
	return created.opened()
}

type pullRequestReply struct {
	Number  int    `json:"number"`
	HTMLURL string `json:"html_url"`
}

func (r pullRequestReply) opened() (OpenedPullRequest, error) {
	u, err := url.Parse(r.HTMLURL)
	if r.Number < 1 || err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil ||
		len(r.HTMLURL) > 2048 || r.HTMLURL != cleanLine(r.HTMLURL, 2048) {
		return OpenedPullRequest{}, errors.New("github: pull request reply has no usable number or https URL")
	}
	return OpenedPullRequest{Number: r.Number, URL: r.HTMLURL}, nil
}

// repoInstallation returns the ID of the App's installation on repo.
func (c *GitHubClient) repoInstallation(ctx context.Context, repo Repo) (int64, error) {
	jwt, err := appJWT(c.appID, c.key, time.Now())
	if err != nil {
		return 0, err
	}
	var reply struct {
		ID int64 `json:"id"`
	}
	u := c.base.JoinPath("repos", repo.Owner, repo.Name, "installation")
	if err := c.do(ctx, http.MethodGet, u, jwt, nil, http.StatusOK, &reply, maxGitHubReply); err != nil {
		return 0, fmt.Errorf("github: find installation of %s: %w", repo, err)
	}
	if reply.ID <= 0 {
		return 0, fmt.Errorf("github: find installation of %s: no installation ID", repo)
	}
	return reply.ID, nil
}

// statusError is a GitHub reply with an unexpected status. It carries the
// status and GitHub's request ID, never a header or the body.
type statusError struct {
	code      int
	requestID string
}

func (e *statusError) Error() string {
	return "status " + strconv.Itoa(e.code) + ", request ID " + strconv.Quote(e.requestID)
}
