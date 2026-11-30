// SPDX-License-Identifier: Apache-2.0

package forge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	"zentri.dev/zentri/cli/internal/client"
)

const (
	gitHubAPI = "https://api.github.com"
	// gitHubAPIVersion is the REST API version that the requests target.
	gitHubAPIVersion = "2022-11-28"
	// maxReply bounds what zt reads of an answer from GitHub or gh.
	maxReply = 1 << 20
)

// GitHub opens pull requests on a repository on github.com. It uses the
// user's gh when gh is logged in, and otherwise GH_TOKEN or GITHUB_TOKEN
// with the REST API.
type GitHub struct {
	owner, repo string
	gh          string // the path of gh, or "" when it is not installed
	token       string
	api         string // the REST API's base URL; tests point it elsewhere
	http        *http.Client
}

// Repo implements Forge.
func (g *GitHub) Repo() string { return g.owner + "/" + g.repo + " on GitHub" }

// Open implements Forge.
func (g *GitHub) Open(ctx context.Context, pr PR) (string, error) {
	if g.gh != "" && g.ghLoggedIn(ctx) {
		return g.openWithGh(ctx, pr)
	}
	if g.token != "" {
		return g.openWithAPI(ctx, pr)
	}
	return "", errors.New("zt has no GitHub login to open the pull request with: run gh auth login, or set GH_TOKEN or GITHUB_TOKEN")
}

// ghLoggedIn reports whether gh's active account on github.com works.
// --active leaves out the other accounts, whose problems would fail it too.
func (g *GitHub) ghLoggedIn(ctx context.Context) bool {
	_, err := g.runGh(ctx, "auth", "status", "--active", "--hostname", "github.com")
	return err == nil
}

func (g *GitHub) openWithGh(ctx context.Context, pr PR) (string, error) {
	// --flag=value keeps a value that starts with "-" a value.
	args := []string{"pr", "create", "--repo=" + g.owner + "/" + g.repo, "--head=" + pr.Head, "--title=" + pr.Title, "--body=" + pr.Body}
	if pr.Base != "" {
		args = append(args, "--base="+pr.Base)
	}
	out, err := g.runGh(ctx, args...)
	if err != nil {
		return "", fmt.Errorf("gh pr create: %w", err)
	}
	// gh prints the pull request's address last.
	words := strings.Fields(out)
	if len(words) == 0 || !strings.HasPrefix(words[len(words)-1], "https://") {
		return "", errors.New("gh pr create printed no pull request address")
	}
	return client.Clean(words[len(words)-1]), nil
}

// runGh runs gh with no prompts and returns its standard output. Its error
// carries the first line of gh's standard error.
func (g *GitHub) runGh(ctx context.Context, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, g.gh, args...) //nolint:gosec // G204: the user's gh, and no shell.
	cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1", "NO_COLOR=1")
	cmd.Stdout, cmd.Stderr = &limited{w: &stdout}, &limited{w: &stderr}
	if err := cmd.Run(); err != nil {
		if line, _, _ := strings.Cut(strings.TrimSpace(stderr.String()), "\n"); line != "" {
			return "", fmt.Errorf("%w: %s", err, client.Clean(line))
		}
		return "", err
	}
	return stdout.String(), nil
}

func (g *GitHub) openWithAPI(ctx context.Context, pr PR) (string, error) {
	base := pr.Base
	if base == "" {
		var repo struct {
			DefaultBranch string `json:"default_branch"`
		}
		if err := g.call(ctx, http.MethodGet, "", nil, http.StatusOK, &repo); err != nil {
			return "", err
		}
		if repo.DefaultBranch == "" {
			return "", fmt.Errorf("GitHub named no default branch for %s/%s", g.owner, g.repo)
		}
		base = repo.DefaultBranch
	}
	body := map[string]string{"title": pr.Title, "head": pr.Head, "base": base, "body": pr.Body}
	var created struct {
		HTMLURL string `json:"html_url"`
	}
	if err := g.call(ctx, http.MethodPost, "/pulls", body, http.StatusCreated, &created); err != nil {
		return "", err
	}
	if !strings.HasPrefix(created.HTMLURL, "https://") {
		return "", errors.New("GitHub created the pull request but named no address for it")
	}
	return client.Clean(created.HTMLURL), nil
}

// call sends one request about the repository, at /repos/OWNER/REPO plus
// sub, and decodes the answer into out. Its errors never hold the token.
func (g *GitHub) call(ctx context.Context, method, sub string, in any, want int, out any) error {
	path := "/repos/" + g.owner + "/" + g.repo + sub
	err := g.send(ctx, method, path, in, want, out)
	if err == nil {
		return nil
	}
	// The error is rebuilt as text, so nothing it wrapped can carry the
	// token out.
	msg := err.Error()
	if g.token != "" {
		msg = strings.ReplaceAll(msg, g.token, "[redacted]")
	}
	return fmt.Errorf("GitHub %s %s: %s", method, path, msg)
}

func (g *GitHub) send(ctx context.Context, method, path string, in any, want int, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, g.api+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Authorization", "Bearer "+g.token)
	req.Header.Set("X-GitHub-Api-Version", gitHubAPIVersion)
	req.Header.Set("User-Agent", "zentri-cli")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := g.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxReply))
	if err != nil {
		return err
	}
	if resp.StatusCode != want {
		return fmt.Errorf("%s: %s", resp.Status, gitHubMessage(b))
	}
	if err := json.Unmarshal(b, out); err != nil {
		return fmt.Errorf("GitHub's answer is not JSON: %w", err)
	}
	return nil
}

// gitHubMessage returns what an error answer from GitHub says, cleaned for
// a terminal.
func gitHubMessage(b []byte) string {
	var e struct {
		Message string `json:"message"`
		Errors  []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if json.Unmarshal(b, &e) != nil || e.Message == "" {
		return "no message"
	}
	msg := e.Message
	for _, d := range e.Errors {
		if d.Message != "" {
			msg += "; " + d.Message
		}
	}
	if len(msg) > 500 {
		msg = strings.ToValidUTF8(msg[:500], "") + "..."
	}
	return client.Clean(msg)
}

// limited keeps at most maxReply bytes and drops the rest.
type limited struct {
	w *bytes.Buffer
}

func (l *limited) Write(p []byte) (int, error) {
	if room := maxReply - l.w.Len(); room < len(p) {
		l.w.Write(p[:max(room, 0)])
		return len(p), nil
	}
	return l.w.Write(p)
}
