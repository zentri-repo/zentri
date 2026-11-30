// SPDX-License-Identifier: Apache-2.0

// Package forge opens pull requests on the host that serves a git remote,
// with the user's own login. A forge token stays on the user's machine: it
// never reaches the Zentri coordinator, and nothing here puts it in argv,
// an error or output (THREAT_MODEL T8, T17).
package forge

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"zentri.dev/zentri/cli/internal/client"
)

// PR is a pull request to open, from a branch of the repository into
// another branch of it.
type PR struct {
	Head string // the branch to merge
	// Base is the branch to merge into. Empty means the repository's
	// default branch.
	Base  string
	Title string
	Body  string
}

// Forge opens pull requests on one repository.
type Forge interface {
	// Repo names the repository, such as "acme/app on GitHub".
	Repo() string
	// Open opens pr and returns its web address.
	Open(ctx context.Context, pr PR) (string, error)
}

// ErrUnknown is the error of For for a remote that no forge here serves.
var ErrUnknown = errors.New("zt opens pull requests only on GitHub (github.com)")

// Env is what For takes from the outside world.
type Env struct {
	Getenv   func(string) string
	LookPath func(string) (string, error)
	HTTP     *http.Client // nil means a client with a 30 s timeout
}

// For returns the forge that serves remoteURL, a URL that git remote
// get-url printed.
func For(remoteURL string, env Env) (Forge, error) {
	host, path := splitRemote(remoteURL)
	owner, repo, ok := gitHubRepo(host, path)
	if !ok {
		where := "a local path"
		if host != "" {
			where = client.Clean(host)
		}
		return nil, fmt.Errorf("%w, and the remote is at %s", ErrUnknown, where)
	}
	g := &GitHub{owner: owner, repo: repo, api: gitHubAPI, http: env.HTTP}
	if g.http == nil {
		g.http = &http.Client{Timeout: 30 * time.Second}
	}
	if p, err := env.LookPath("gh"); err == nil {
		g.gh = p
	}
	g.token = env.Getenv("GH_TOKEN")
	if g.token == "" {
		g.token = env.Getenv("GITHUB_TOKEN")
	}
	return g, nil
}

// splitRemote returns the host and the path of a git remote URL: a URL
// with a scheme, or the scp-like [user@]host:path. A local path has no
// host. The user part, which can hold a password, is dropped.
func splitRemote(s string) (host, path string) {
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil {
			return "", ""
		}
		return u.Hostname(), u.Path
	}
	// git takes a colon before any slash as scp-like syntax.
	colon := strings.IndexByte(s, ':')
	if colon < 0 || strings.Contains(s[:colon], "/") {
		return "", s
	}
	host = s[:colon]
	if at := strings.LastIndexByte(host, '@'); at >= 0 {
		host = host[at+1:]
	}
	return host, s[colon+1:]
}

var (
	// GitHub logins are letters, digits and inner hyphens.
	gitHubOwner = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})$`)
	gitHubName  = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)
)

// gitHubRepo returns the owner and the name of a repository on GitHub.
func gitHubRepo(host, path string) (owner, repo string, ok bool) {
	switch strings.ToLower(host) {
	case "github.com", "www.github.com", "ssh.github.com":
	default:
		return "", "", false
	}
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	owner, repo, found := strings.Cut(path, "/")
	if !found || !gitHubOwner.MatchString(owner) || !gitHubName.MatchString(repo) || repo == "." || repo == ".." {
		return "", "", false
	}
	return owner, repo, true
}
