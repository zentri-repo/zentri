// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"context"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"zentri.dev/zentri/pkg/version"
)

const (
	// CheckName names the check run. Branch protection requires it by name.
	CheckName = "zentri/merge-check"
	// AutomergeCheckName names the auto-merge eligibility check run
	// (ADR-0022). A team makes it required to let GitHub auto-merge.
	AutomergeCheckName = "zentri/automerge-eligible"
	// MaxFiles is GitHub's cap on the files it lists for one pull request,
	// and the merge check's cap on the files it takes (ADR-0008, 4.2).
	MaxFiles = 3000

	filesPerPage      = 100
	maxFilesPageBytes = 32 << 20
	maxGitHubReply    = 1 << 20
	maxTokenBytes     = 16 << 10
	// tokenMargin is how long before it expires a cached installation token
	// is replaced.
	tokenMargin   = 5 * time.Minute
	githubTimeout = 20 * time.Second
	apiVersion    = "2022-11-28"
)

// ErrTooManyFiles means the pull request reached GitHub's cap on listed
// files, so the list may be incomplete.
var ErrTooManyFiles = fmt.Errorf("pull request reaches the cap of %d files", MaxFiles)

// tokenScope names the permissions an installation token is narrowed to.
// Each use gets its own token, so the check's token cannot write pull
// requests and the opener's cannot write checks.
type tokenScope string

const (
	scopeCheck  tokenScope = "check"
	scopeOpener tokenScope = "opener"
)

var tokenPermissions = map[tokenScope]map[string]string{
	scopeCheck: {"checks": "write", "pull_requests": "read", "metadata": "read"},
	// GitHub answers 422 to a pull request whose head branch the token
	// cannot read, so the opener needs contents read.
	scopeOpener: {"pull_requests": "write", "contents": "read", "metadata": "read"},
}

var userAgent = "zentri-github-check/" + version.Version

// Conclusion is a check run conclusion. The App sets only these two. GitHub
// counts neutral and skipped as passing a required check, so the App never
// sets them.
type Conclusion string

// Conclusions the App sets.
const (
	Success Conclusion = "success"
	Failure Conclusion = "failure"
)

// CheckRun is a completed check run on one commit.
type CheckRun struct {
	// Name is CheckName or AutomergeCheckName. Empty means CheckName.
	Name       string
	HeadSHA    string
	Conclusion Conclusion
	Title      string
	Summary    string
	Text       string
}

// GitHub is the part of the GitHub API the App uses.
type GitHub interface {
	// PullRequestFiles returns every path the pull request changes, with the
	// old path of a renamed file, each once. It returns ErrTooManyFiles when
	// the list reaches MaxFiles.
	PullRequestFiles(ctx context.Context, installationID int64, repo Repo, number int) ([]string, error)
	// CreateCheckRun creates a completed check run named run.Name.
	CreateCheckRun(ctx context.Context, installationID int64, repo Repo, run CheckRun) error
}

// GitHubClient is GitHub over HTTP, authenticated as an App installation.
// It is safe for concurrent use.
type GitHubClient struct {
	base  *url.URL
	appID int64
	key   *rsa.PrivateKey
	http  *http.Client

	mu     sync.Mutex
	tokens map[tokenKey]cachedToken
}

type tokenKey struct {
	installation int64
	repo         string
	scope        tokenScope
}

type cachedToken struct {
	token     Secret
	refreshAt time.Time
}

// NewGitHubClient returns a client for the REST API at base, such as
// https://api.github.com or a GitHub Enterprise Server's /api/v3.
func NewGitHubClient(base *url.URL, appID int64, key *rsa.PrivateKey) *GitHubClient {
	return &GitHubClient{
		base:   base,
		appID:  appID,
		key:    key,
		http:   newHTTPClient(githubTimeout),
		tokens: map[tokenKey]cachedToken{},
	}
}

// newHTTPClient returns a client that never follows a redirect and ignores
// proxy variables, so a token reaches only the configured host.
func newHTTPClient(timeout time.Duration) *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil
	return &http.Client{
		Transport:     t,
		Timeout:       timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// PullRequestFiles implements GitHub.
func (c *GitHubClient) PullRequestFiles(ctx context.Context, installationID int64, repo Repo, number int) ([]string, error) {
	token, err := c.installationToken(ctx, installationID, repo, scopeCheck)
	if err != nil {
		return nil, err
	}
	paths := []string{}
	seen := map[string]bool{}
	add := func(p string) {
		if p != "" && !seen[p] {
			seen[p] = true
			paths = append(paths, p)
		}
	}
	for page := 1; page <= MaxFiles/filesPerPage; page++ {
		u := c.base.JoinPath("repos", repo.Owner, repo.Name, "pulls", strconv.Itoa(number), "files")
		u.RawQuery = url.Values{"per_page": {strconv.Itoa(filesPerPage)}, "page": {strconv.Itoa(page)}}.Encode()
		var files []struct {
			Filename         string `json:"filename"`
			PreviousFilename string `json:"previous_filename"`
		}
		if err := c.do(ctx, http.MethodGet, u, token.Reveal(), nil, http.StatusOK, &files, maxFilesPageBytes); err != nil {
			return nil, fmt.Errorf("github: list pull request files: %w", err)
		}
		for _, f := range files {
			add(f.Filename)
			add(f.PreviousFilename)
		}
		if len(files) < filesPerPage {
			return paths, nil
		}
	}
	return nil, ErrTooManyFiles
}

type checkRunRequest struct {
	Name        string         `json:"name"`
	HeadSHA     string         `json:"head_sha"`
	Status      string         `json:"status"`
	Conclusion  Conclusion     `json:"conclusion"`
	CompletedAt string         `json:"completed_at"`
	Output      checkRunOutput `json:"output"`
}

type checkRunOutput struct {
	Title   string `json:"title"`
	Summary string `json:"summary"`
	Text    string `json:"text,omitempty"`
}

// CreateCheckRun implements GitHub.
func (c *GitHubClient) CreateCheckRun(ctx context.Context, installationID int64, repo Repo, run CheckRun) error {
	token, err := c.installationToken(ctx, installationID, repo, scopeCheck)
	if err != nil {
		return err
	}
	name := run.Name
	if name == "" {
		name = CheckName
	}
	if name != CheckName && name != AutomergeCheckName {
		return errors.New("github: create check run: unknown check name")
	}
	body := checkRunRequest{
		Name:        name,
		HeadSHA:     run.HeadSHA,
		Status:      "completed",
		Conclusion:  run.Conclusion,
		CompletedAt: time.Now().UTC().Format(time.RFC3339),
		Output:      checkRunOutput{Title: run.Title, Summary: run.Summary, Text: run.Text},
	}
	u := c.base.JoinPath("repos", repo.Owner, repo.Name, "check-runs")
	if err := c.do(ctx, http.MethodPost, u, token.Reveal(), body, http.StatusCreated, nil, 0); err != nil {
		return fmt.Errorf("github: create check run: %w", err)
	}
	return nil
}

// installationToken returns a token for one repository of an installation,
// narrowed to the scope's permissions. It caches the token until
// tokenMargin before it expires.
func (c *GitHubClient) installationToken(ctx context.Context, installationID int64, repo Repo, scope tokenScope) (Secret, error) {
	key := tokenKey{installation: installationID, repo: strings.ToLower(repo.String()), scope: scope}
	now := time.Now()
	c.mu.Lock()
	cached, ok := c.tokens[key]
	c.mu.Unlock()
	if ok && now.Before(cached.refreshAt) {
		return cached.token, nil
	}

	jwt, err := appJWT(c.appID, c.key, now)
	if err != nil {
		return Secret{}, err
	}
	req := struct {
		Repositories []string          `json:"repositories"`
		Permissions  map[string]string `json:"permissions"`
	}{Repositories: []string{repo.Name}, Permissions: tokenPermissions[scope]}
	var reply struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	u := c.base.JoinPath("app", "installations", strconv.FormatInt(installationID, 10), "access_tokens")
	if err := c.do(ctx, http.MethodPost, u, jwt, req, http.StatusCreated, &reply, maxGitHubReply); err != nil {
		return Secret{}, fmt.Errorf("github: create installation token: %w", err)
	}
	if reply.Token == "" || len(reply.Token) > maxTokenBytes ||
		strings.ContainsFunc(reply.Token, func(r rune) bool { return r <= ' ' || r >= 0x7f }) {
		return Secret{}, errors.New("github: create installation token: reply holds no usable token")
	}
	token := NewSecret(reply.Token)
	if refreshAt := reply.ExpiresAt.Add(-tokenMargin); now.Before(refreshAt) {
		c.mu.Lock()
		c.tokens[key] = cachedToken{token: token, refreshAt: refreshAt}
		c.mu.Unlock()
	}
	return token, nil
}

// do sends one request with bearer and decodes a reply of at most maxBytes
// into out. An error carries the status and GitHub's request ID, never a
// header or the body.
func (c *GitHubClient) do(ctx context.Context, method string, u *url.URL, bearer string, in any, want int, out any, maxBytes int64) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", apiVersion)
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Authorization", "Bearer "+bearer)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != want {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return &statusError{code: resp.StatusCode, requestID: cleanLine(resp.Header.Get("X-GitHub-Request-Id"), 64)}
	}
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBytes)).Decode(out); err != nil {
		return fmt.Errorf("decode reply: %w", err)
	}
	return nil
}
