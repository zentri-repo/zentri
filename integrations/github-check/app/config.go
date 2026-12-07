// SPDX-License-Identifier: Apache-2.0

package app

import (
	"crypto/rsa"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Environment variables LoadConfig reads. A flag wins over its variable.
const (
	EnvAddr                 = "ZENTRI_GITHUB_CHECK_ADDR"
	EnvAppID                = "ZENTRI_GITHUB_APP_ID"
	EnvPrivateKeyFile       = "ZENTRI_GITHUB_APP_PRIVATE_KEY_FILE"
	EnvWebhookSecretFile    = "ZENTRI_GITHUB_WEBHOOK_SECRET_FILE" //nolint:gosec // A variable name, not a credential.
	EnvGitHubAPIURL         = "ZENTRI_GITHUB_API_URL"
	EnvServer               = "ZENTRI_SERVER"
	EnvIntegrationTokenFile = "ZENTRI_INTEGRATION_TOKEN_FILE" //nolint:gosec // A variable name, not a credential.
	EnvRepoMapFile          = "ZENTRI_GITHUB_REPO_MAP_FILE"
	EnvPRTokenFile          = "ZENTRI_GITHUB_PR_TOKEN_FILE" //nolint:gosec // A variable name, not a credential.
	EnvPollInterval         = "ZENTRI_GITHUB_POLL_INTERVAL"
	EnvAutomergeCheck       = "ZENTRI_GITHUB_AUTOMERGE_CHECK"
)

// Defaults for the optional settings.
const (
	DefaultAddr         = "127.0.0.1:8090"
	DefaultGitHubAPIURL = "https://api.github.com"
)

const (
	maxKeyFileBytes    = 64 << 10
	maxSecretFileBytes = 8 << 10
	minWebhookSecret   = 16
)

// ErrVersion means -version was given. LoadConfig checks nothing else.
var ErrVersion = errors.New("version requested")

var integrationTokenPattern = regexp.MustCompile(`^zt_i_[0-9A-Za-z]+$`)

// Config is the App's validated configuration.
type Config struct {
	Addr             string
	AppID            int64
	PrivateKey       *rsa.PrivateKey
	WebhookSecret    Secret
	GitHubAPIURL     *url.URL
	ServerURL        *url.URL
	IntegrationToken Secret
	Repos            RepoMap
	// PRToken is the runs:pr integration token. Set, it turns on the pull
	// request opener (ADR-0019, D3).
	PRToken      Secret
	PollInterval time.Duration
	// AutomergeCheck turns on the auto-merge eligibility check run
	// (ADR-0022). Off, the App posts the merge check only.
	AutomergeCheck bool
}

type setting struct {
	flag, env, def, usage string
	value                 string
}

// LoadConfig reads flags from args and, for each flag not given, its
// environment variable through getenv. It reads every secret from a file,
// refuses a secret file that others can read, and reports every problem at
// once. Errors never include a secret.
func LoadConfig(args []string, getenv func(string) string, output io.Writer) (Config, error) {
	settings := []*setting{
		{flag: "addr", env: EnvAddr, def: DefaultAddr, usage: "address to listen on"},
		{flag: "app-id", env: EnvAppID, usage: "GitHub App ID"},
		{flag: "private-key-file", env: EnvPrivateKeyFile, usage: "file holding the App's PEM private key"},
		{flag: "webhook-secret-file", env: EnvWebhookSecretFile, usage: "file holding the App's webhook secret"},
		{flag: "github-api-url", env: EnvGitHubAPIURL, def: DefaultGitHubAPIURL, usage: "GitHub REST API base URL"},
		{flag: "server", env: EnvServer, usage: "Zentri coordinator URL"},
		{flag: "integration-token-file", env: EnvIntegrationTokenFile, usage: "file holding a zt_i_ integration token with checks:read"},
		{flag: "repo-map-file", env: EnvRepoMapFile, usage: "JSON file mapping owner/name repositories to project IDs"},
		{flag: "pr-token-file", env: EnvPRTokenFile, usage: "file holding a zt_i_ integration token with runs:pr; set, the App opens runner pull requests"},
		{flag: "poll-interval", env: EnvPollInterval, def: DefaultPollInterval.String(), usage: "wait between polls for runner pull requests"},
		{flag: "automerge-check", env: EnvAutomergeCheck, def: "false", usage: "true to also post the zentri/automerge-eligible check run"},
	}
	fs := flag.NewFlagSet("zentri-github-check", flag.ContinueOnError)
	fs.SetOutput(output)
	showVersion := fs.Bool("version", false, "print the version and exit")
	for _, s := range settings {
		usage := fmt.Sprintf("%s (env %s)", s.usage, s.env)
		if s.def != "" {
			usage += fmt.Sprintf(" (default %s)", s.def)
		}
		fs.StringVar(&s.value, s.flag, "", usage)
	}
	if err := fs.Parse(args); err != nil {
		return Config{}, err
	}
	if *showVersion {
		return Config{}, ErrVersion
	}
	if fs.NArg() > 0 {
		return Config{}, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	byFlag := map[string]*setting{}
	for _, s := range settings {
		s.value = strings.TrimSpace(s.value)
		if s.value == "" {
			s.value = strings.TrimSpace(getenv(s.env))
		}
		if s.value == "" {
			s.value = s.def
		}
		byFlag[s.flag] = s
	}
	get := func(name string) string { return byFlag[name].value }
	required := func(name string) (string, error) {
		s := byFlag[name]
		if s.value == "" {
			return "", fmt.Errorf("-%s or %s is required", s.flag, s.env)
		}
		return s.value, nil
	}

	var cfg Config
	var errs []error
	fail := func(err error) { errs = append(errs, err) }

	cfg.Addr = get("addr")
	if _, _, err := net.SplitHostPort(cfg.Addr); err != nil {
		fail(fmt.Errorf("-addr %q is not host:port", cfg.Addr))
	}
	if v, err := required("app-id"); err != nil {
		fail(err)
	} else if id, perr := strconv.ParseInt(v, 10, 64); perr != nil || id <= 0 {
		fail(errors.New("-app-id must be a positive integer"))
	} else {
		cfg.AppID = id
	}
	if path, err := required("private-key-file"); err != nil {
		fail(err)
	} else if b, rerr := readSecretFile(path, maxKeyFileBytes); rerr != nil {
		fail(fmt.Errorf("private key: %w", rerr))
	} else if key, kerr := ParsePrivateKey(b); kerr != nil {
		fail(fmt.Errorf("private key %s: %w", path, kerr))
	} else {
		cfg.PrivateKey = key
	}
	if path, err := required("webhook-secret-file"); err != nil {
		fail(err)
	} else if v, rerr := readSecretValue(path); rerr != nil {
		fail(fmt.Errorf("webhook secret: %w", rerr))
	} else if len(v) < minWebhookSecret {
		fail(fmt.Errorf("webhook secret %s is under %d bytes", path, minWebhookSecret))
	} else {
		cfg.WebhookSecret = NewSecret(v)
	}
	if u, err := checkURL("github-api-url", get("github-api-url")); err != nil {
		fail(err)
	} else {
		cfg.GitHubAPIURL = u
	}
	if v, err := required("server"); err != nil {
		fail(err)
	} else if u, uerr := checkURL("server", v); uerr != nil {
		fail(uerr)
	} else {
		cfg.ServerURL = u
	}
	if path, err := required("integration-token-file"); err != nil {
		fail(err)
	} else if v, rerr := readSecretValue(path); rerr != nil {
		fail(fmt.Errorf("integration token: %w", rerr))
	} else if !integrationTokenPattern.MatchString(v) {
		fail(fmt.Errorf("integration token %s is not a zt_i_ integration token", path))
	} else {
		cfg.IntegrationToken = NewSecret(v)
	}
	if path, err := required("repo-map-file"); err != nil {
		fail(err)
	} else if m, merr := LoadRepoMap(path); merr != nil {
		fail(merr)
	} else {
		cfg.Repos = m
	}
	if path := get("pr-token-file"); path != "" {
		if v, rerr := readSecretValue(path); rerr != nil {
			fail(fmt.Errorf("pull request token: %w", rerr))
		} else if !integrationTokenPattern.MatchString(v) {
			fail(fmt.Errorf("pull request token %s is not a zt_i_ integration token", path))
		} else {
			cfg.PRToken = NewSecret(v)
		}
	}
	if d, err := time.ParseDuration(get("poll-interval")); err != nil || d < MinPollInterval || d > MaxPollInterval {
		fail(fmt.Errorf("-poll-interval must be a duration from %s to %s", MinPollInterval, MaxPollInterval))
	} else {
		cfg.PollInterval = d
	}
	switch get("automerge-check") {
	case "true":
		cfg.AutomergeCheck = true
	case "false":
	default:
		fail(errors.New("-automerge-check must be true or false"))
	}
	if err := errors.Join(errs...); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// readSecretValue reads a one-line secret file. It trims surrounding space
// and refuses a control character inside the value.
func readSecretValue(path string) (string, error) {
	b, err := readSecretFile(path, maxSecretFileBytes)
	if err != nil {
		return "", err
	}
	v := strings.TrimSpace(string(b))
	if v == "" {
		return "", fmt.Errorf("%s is empty", path)
	}
	if strings.ContainsFunc(v, func(r rune) bool { return r < ' ' || r == 0x7f }) {
		return "", fmt.Errorf("%s holds a control character", path)
	}
	return v, nil
}

// checkURL accepts https, or http to a loopback host. Errors never echo the
// value, because someone may have pasted a credential into it.
func checkURL(name, raw string) (*url.URL, error) {
	shape := fmt.Errorf("-%s must look like https://host[:port][/path], with no user, query, or fragment", name)
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Host == "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" {
		return nil, shape
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !isLoopback(u.Hostname()) {
			return nil, fmt.Errorf("-%s uses plain http to a host that is not loopback; use https", name)
		}
	default:
		return nil, shape
	}
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	return u, nil
}

func isLoopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
