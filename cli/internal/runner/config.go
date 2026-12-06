// SPDX-License-Identifier: Apache-2.0

// Package runner is the factory runner's loop (ADR-0019): it leases
// dispatched intents from the coordinator, runs each in an OpenShell
// sandbox, pushes the session's branch from a push sandbox of its own, and
// reports how the run ended.
package runner

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// maxConfig bounds the config file.
const maxConfig = 1 << 20

var (
	uuidPattern     = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	providerPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)
)

// Config is the runner's config file, JSON. It holds no secret: the
// runner's token is in TokenFile, and the provider credentials stay in the
// OpenShell gateway.
type Config struct {
	// Server is the coordinator's URL.
	Server string `json:"server"`
	// RunnerID is the ID that zt runner register printed.
	RunnerID string `json:"runner_id"`
	// TokenFile holds the runner's zt_r_ token. Only its owner may read it.
	TokenFile string `json:"token_file"`
	// Projects maps a project's ID or name to the absolute path of the
	// project's clone on this host. A run branches from the clone's HEAD.
	Projects map[string]string `json:"projects"`
	// Providers are the gateway's provider names, as openshell provider
	// list shows them; the runner reports them to the coordinator.
	Providers []string `json:"providers"`
	// AgentCommands overrides the agent's program per agent kind, such as
	// {"claude": ["/opt/claude/bin/claude"]}. Its arguments go before the
	// headless ones.
	AgentCommands map[string][]string `json:"agent_commands,omitempty"`
}

// LoadConfig reads and checks the config file at path.
func LoadConfig(path string) (Config, error) {
	f, err := os.Open(path) //nolint:gosec // G304: the operator's own config file.
	if err != nil {
		return Config{}, fmt.Errorf("runner config: %w", err)
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, maxConfig+1))
	if err != nil {
		return Config{}, fmt.Errorf("runner config: %w", err)
	}
	if len(b) > maxConfig {
		return Config{}, fmt.Errorf("runner config: %s is over %d bytes", path, maxConfig)
	}
	var c Config
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return Config{}, fmt.Errorf("runner config %s: %w", path, err)
	}
	if err := c.check(); err != nil {
		return Config{}, fmt.Errorf("runner config %s: %w", path, err)
	}
	return c, nil
}

func (c Config) check() error {
	var errs []error
	if c.Server == "" {
		errs = append(errs, errors.New("server is missing"))
	}
	if !uuidPattern.MatchString(c.RunnerID) {
		errs = append(errs, fmt.Errorf("runner_id %q is not a runner ID", c.RunnerID))
	}
	if !filepath.IsAbs(c.TokenFile) {
		errs = append(errs, errors.New("token_file must be an absolute path"))
	}
	if len(c.Projects) == 0 {
		errs = append(errs, errors.New("projects maps no project to a clone"))
	}
	for _, k := range slices.Sorted(mapsKeys(c.Projects)) {
		if p := c.Projects[k]; !filepath.IsAbs(p) {
			errs = append(errs, fmt.Errorf("projects[%q] = %q is not an absolute path", k, p))
		}
	}
	for _, p := range c.Providers {
		if !providerPattern.MatchString(p) {
			errs = append(errs, fmt.Errorf("provider %q must match %s", p, providerPattern))
		}
	}
	for _, k := range slices.Sorted(mapsKeys(c.AgentCommands)) {
		if argv := c.AgentCommands[k]; len(argv) == 0 || argv[0] == "" {
			errs = append(errs, fmt.Errorf("agent_commands[%q] is empty", k))
		}
	}
	return errors.Join(errs...)
}

// Clone returns the clone for a project, by ID first, then by name.
func (c Config) Clone(projectID, projectName string) (string, bool) {
	if p, ok := c.Projects[projectID]; ok {
		return p, true
	}
	p, ok := c.Projects[projectName]
	return p, ok && projectName != ""
}

func mapsKeys[V any](m map[string]V) func(func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}
