// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"zentri.dev/zentri/cli/internal/client"
)

// maxRouterFile bounds the settings file zt router set reads.
const maxRouterFile = 64 << 10

func newRouterCmd(d Deps) *cobra.Command {
	var project string
	cmd := &cobra.Command{
		Use:   "router",
		Short: "Show or set the project's model router",
		Long: `The model router picks a cheap or a frontier model for each task zt start
launches, by rules on the prompt, and zt passes it as the agent's model flag.
It is off until a lead turns it on, and it routes only sessions started with
--credential api-key. Zentri never sees the agent's model traffic.`,
		Args: cobra.NoArgs,
	}
	cmd.PersistentFlags().StringVar(&project, "project", "", projectHelp)
	var asJSON bool
	show := &cobra.Command{
		Use:   "show",
		Short: "Show the project's router settings",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return d.showRouter(cmd.Context(), project, asJSON)
		},
	}
	show.Flags().BoolVar(&asJSON, "json", false, "print the API's router settings as JSON")
	var file string
	set := &cobra.Command{
		Use:   "set --file FILE",
		Short: "Replace the project's router settings (leads only)",
		Long: `Replace the project's router settings with the JSON in FILE, or on stdin
with --file -. A field left out is off or empty, and an unknown one is
refused:

  {
    "enabled": true,
    "models": {
      "claude":   {"cheap": "claude-haiku-4-5", "frontier": "claude-opus-4-1"},
      "codex":    {"cheap": "gpt-5.1-codex-mini", "frontier": "gpt-5.1-codex"},
      "opencode": {"cheap": "anthropic/claude-haiku-4-5", "frontier": "anthropic/claude-opus-4-1"}
    },
    "frontier_terms": ["billing"],
    "cheap_terms": ["copy"],
    "llm": false
  }

An agent missing from models keeps its own model. The terms add to the
built-in ones, which zt router show lists. With "llm": true, a prompt no rule
decides asks the coordinator's LLM, when it has one. OpenCode models are
provider/model.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return d.setRouter(cmd.Context(), project, file)
		},
	}
	set.Flags().StringVar(&file, "file", "", "read the settings from `FILE`, or stdin for -")
	_ = set.MarkFlagRequired("file")
	cmd.AddCommand(show, set)
	return cmd
}

func (d Deps) showRouter(ctx context.Context, project string, asJSON bool) error {
	c, err := d.connect()
	if err != nil {
		return err
	}
	p, err := d.project(ctx, c, project)
	if err != nil {
		return err
	}
	v, err := c.api.Router(ctx, p.ID)
	if err != nil {
		return err
	}
	if asJSON {
		return writeJSON(d.Stdout, v)
	}
	d.printRouter(p, v)
	return nil
}

func (d Deps) setRouter(ctx context.Context, project, file string) error {
	cfg, err := d.readRouterFile(file)
	if err != nil {
		return err
	}
	c, err := d.connect()
	if err != nil {
		return err
	}
	p, err := d.project(ctx, c, project)
	if err != nil {
		return err
	}
	v, err := c.api.SetRouter(ctx, p.ID, cfg)
	if client.HasStatus(err, http.StatusForbidden) {
		return fmt.Errorf("only a lead of %s may set its router: %w", client.Clean(p.Name), err)
	}
	if err != nil {
		return err
	}
	d.printRouter(p, v)
	return nil
}

// readRouterFile parses the settings strictly, so a misspelled field fails
// here instead of turning a setting off.
func (d Deps) readRouterFile(file string) (client.RouterConfig, error) {
	r := d.Stdin
	if file != "-" {
		f, err := os.Open(file) //nolint:gosec // G304: the person names the file.
		if err != nil {
			return client.RouterConfig{}, err
		}
		defer f.Close()
		r = f
	}
	b, err := io.ReadAll(io.LimitReader(r, maxRouterFile+1))
	if err != nil {
		return client.RouterConfig{}, err
	}
	if len(b) > maxRouterFile {
		return client.RouterConfig{}, fmt.Errorf("%s is over %d bytes", file, maxRouterFile)
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var cfg client.RouterConfig
	if err := dec.Decode(&cfg); err != nil {
		return client.RouterConfig{}, fmt.Errorf("read the router settings in %s: %w", file, err)
	}
	if dec.More() {
		return client.RouterConfig{}, errors.New("the router settings hold more than one JSON value")
	}
	return cfg, nil
}

func (d Deps) printRouter(p client.Project, v client.RouterView) {
	w := d.Stdout
	state := "off"
	if v.Enabled {
		state = "on, for sessions started with --credential api-key"
	}
	fmt.Fprintf(w, "Model router of %s: %s\n", client.Clean(p.Name), state)
	if len(v.Models) == 0 {
		fmt.Fprintln(w, "  models    none; every agent keeps its own")
	}
	for _, agent := range slices.Sorted(maps.Keys(v.Models)) {
		m := v.Models[agent]
		fmt.Fprintf(w, "  %-9s cheap %s, frontier %s\n", client.Clean(agent), client.Clean(m.Cheap), client.Clean(m.Frontier))
	}
	llm := "off"
	switch {
	case v.LLM && v.LLMAvailable:
		llm = "on"
	case v.LLM:
		llm = "on, but the coordinator has no LLM, so the rules decide alone"
	}
	fmt.Fprintf(w, "  LLM tiebreak  %s\n", llm)
	fmt.Fprintf(w, "  frontier terms  %s\n", terms(v.Defaults.FrontierTerms, v.FrontierTerms))
	fmt.Fprintf(w, "  cheap terms     %s\n", terms(v.Defaults.CheapTerms, v.CheapTerms))
	if v.UpdatedAt != nil {
		fmt.Fprintf(w, "Last set %s.\n", stamp(*v.UpdatedAt))
	}
}

// terms lists the built-in terms, then the project's own.
func terms(defaults, own []string) string {
	clean := func(ts []string) string {
		out := make([]string, len(ts))
		for i, t := range ts {
			out[i] = client.Clean(t)
		}
		return strings.Join(out, ", ")
	}
	s := clean(defaults)
	if len(own) > 0 {
		s += "; the project adds " + clean(own)
	}
	return s
}
