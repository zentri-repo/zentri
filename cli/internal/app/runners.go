// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"zentri.dev/zentri/cli/internal/client"
)

// The factory runner (ADR-0019): zt dispatch approves a queued intent for
// a runner, zt runner manages runners, your provider mappings and the
// project's runner settings.

const maxSettingDays = 90

func newDispatchCmd(d Deps) *cobra.Command {
	var project, agent string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "dispatch INTENT",
		Short: "Approve a queued intent for a factory runner",
		Long: `Approve a queued intent for a factory runner. A runner serving the project
leases it and runs the agent in OpenShell, on your own provider for that
agent (zt runner map) or, if you mapped none, the project's service
provider. INTENT is a full intent ID or a unique suffix of one of the
project's queued intents. The approval lapses after a day unless a runner
leases it.

You may dispatch your own intents if you are an engineer; a lead may
dispatch anyone's.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.dispatch(cmd.Context(), project, args[0], agent, asJSON)
		},
	}
	f := cmd.Flags()
	f.StringVar(&project, "project", "", projectHelp)
	f.StringVar(&agent, "agent", "", "the agent to run: claude, codex or opencode (default claude)")
	f.BoolVar(&asJSON, "json", false, "print the API's answer as JSON")
	return cmd
}

func newRunnerCmd(d Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "runner",
		Aliases: []string{"runners"},
		Short:   "Manage factory runners and your providers on them",
		Long: `A factory runner is a process on your team's host that leases dispatched
intents and runs them in OpenShell. Its OpenShell gateway holds the
provider credentials; Zentri stores only their names. Admins register and
retire runners; you map your own provider per agent; leads set the
project's git provider, service provider and auto-dispatch.`,
		Args: cobra.NoArgs,
	}

	var reg registerOpts
	register := &cobra.Command{
		Use:   "register NAME --agent AGENT --project PROJECT",
		Short: "Register a runner and save its token to a file (admins only)",
		Long: `Register a runner. zt writes the runner's token to --token-file, a new
file only you can read, and never prints it: move the file to the runner's
host. --provider lists the provider names its OpenShell gateway holds; the
runner reports them again when it starts.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			reg.name = args[0]
			return d.registerRunner(cmd.Context(), reg)
		},
	}
	rf := register.Flags()
	rf.StringSliceVar(&reg.agents, "agent", nil, "an agent the runner can run: claude, codex or opencode (repeatable)")
	rf.StringSliceVar(&reg.projects, "project", nil, "a project the runner serves, by name or ID (repeatable)")
	rf.StringSliceVar(&reg.providers, "provider", nil, "a provider `NAME` on the runner's gateway (repeatable)")
	rf.StringVar(&reg.tokenFile, "token-file", "", "write the runner's token to this new `FILE` (mode 0600)")
	_ = register.MarkFlagRequired("agent")
	_ = register.MarkFlagRequired("token-file")
	_ = register.MarkFlagRequired("project")

	var lsJSON bool
	ls := &cobra.Command{
		Use:     "ls",
		Aliases: []string{"list"},
		Short:   "List the org's runners",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return d.listRunners(cmd.Context(), lsJSON)
		},
	}
	ls.Flags().BoolVar(&lsJSON, "json", false, "print the API's runners as JSON")

	retire := &cobra.Command{
		Use:   "retire RUNNER",
		Short: "Retire a runner and revoke its token (admins only)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.retireRunner(cmd.Context(), args[0])
		},
	}

	var clearMap bool
	mapCmd := &cobra.Command{
		Use:   "map RUNNER AGENT [PROVIDER]",
		Short: "Use your own provider for an agent on a runner",
		Long: `Name the provider on RUNNER's gateway that runs AGENT for your dispatched
intents. It must be a name the runner reported (zt runner ls). --clear
removes your mapping; your intents then need the project's service
provider.`,
		Args: cobra.RangeArgs(2, 3),
		RunE: func(cmd *cobra.Command, args []string) error {
			var provider *string
			switch {
			case clearMap && len(args) == 3:
				return errors.New("pass a PROVIDER or --clear, not both")
			case !clearMap && len(args) == 2:
				return errors.New("pass a PROVIDER, or --clear to remove your mapping")
			case len(args) == 3:
				provider = &args[2]
			}
			return d.mapRunner(cmd.Context(), args[0], args[1], provider)
		},
	}
	mapCmd.Flags().BoolVar(&clearMap, "clear", false, "remove your mapping for the agent")

	cmd.AddCommand(register, ls, retire, mapCmd, newRunnerSettingsCmd(d), newRunnerRunCmd(d))
	return cmd
}

func newRunnerSettingsCmd(d Deps) *cobra.Command {
	var project string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "settings",
		Short: "Show the project's runner settings",
		Long: `Show the project's runner settings: the git provider the runner pushes
through, the service provider for intents whose owner mapped none, and the
triggers whose intents dispatch with no person.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return d.showDispatchSettings(cmd.Context(), project, asJSON)
		},
	}
	cmd.PersistentFlags().StringVar(&project, "project", "", projectHelp)
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the API's settings as JSON")

	var o settingsOpts
	set := &cobra.Command{
		Use:   "set",
		Short: "Change the project's runner settings (leads only)",
		Long: `Change the project's runner settings. Each part is replaced whole, and a
part you leave out keeps its value.

  --git-provider NAME          the provider the runner pushes branches with
  --service AGENT=NAME ...     the project's provider per agent, for intents
                               whose owner mapped none; needs --daily-cap
  --auto-trigger TRIGGER ...   the triggers whose intents dispatch with no
                               person, run by --auto-agent (default claude)

The service provider and auto-dispatch expire after --days (default 7, at
most 90). --no-git-provider, --no-service and --no-auto turn a part off.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			fl := cmd.Flags()
			o.gitSet = fl.Changed("git-provider")
			return d.updateDispatchSettings(cmd.Context(), project, o)
		},
	}
	sf := set.Flags()
	sf.StringVar(&o.git, "git-provider", "", "the git provider `NAME` on the runners' gateways")
	sf.BoolVar(&o.noGit, "no-git-provider", false, "clear the git provider")
	sf.StringSliceVar(&o.service, "service", nil, "the service provider for an agent, as `AGENT=NAME` (repeatable)")
	sf.IntVar(&o.dailyCap, "daily-cap", 0, "start at most `N` runs a day on the service provider")
	sf.BoolVar(&o.noService, "no-service", false, "turn the service provider off")
	sf.StringSliceVar(&o.triggers, "auto-trigger", nil, "dispatch this `TRIGGER`'s intents with no person (repeatable)")
	sf.StringVar(&o.autoAgent, "auto-agent", "claude", "the agent auto-dispatched intents run")
	sf.BoolVar(&o.noAuto, "no-auto", false, "turn auto-dispatch off")
	sf.IntVar(&o.days, "days", 7, "the service provider and auto-dispatch expire after `N` days")

	cmd.AddCommand(set)
	return cmd
}

type registerOpts struct {
	name, tokenFile             string
	agents, projects, providers []string
}

type settingsOpts struct {
	git, autoAgent                   string
	gitSet, noGit, noService, noAuto bool
	service, triggers                []string
	dailyCap, days                   int
}

// update builds the PATCH body. resolve turns a trigger name into its ID.
func (o settingsOpts) update(now time.Time, resolve func(string) (string, error)) (client.DispatchUpdate, error) {
	u := client.DispatchUpdate{}
	if o.days < 1 || o.days > maxSettingDays {
		return nil, fmt.Errorf("--days must be 1 to %d", maxSettingDays)
	}
	expires := now.Add(time.Duration(o.days) * 24 * time.Hour).UTC()
	switch {
	case o.noGit && o.gitSet:
		return nil, errors.New("pass --git-provider or --no-git-provider, not both")
	case o.noGit:
		u["git_provider"] = nil
	case o.gitSet:
		u["git_provider"] = o.git
	}
	switch {
	case o.noService && (len(o.service) > 0 || o.dailyCap != 0):
		return nil, errors.New("--no-service takes no --service or --daily-cap")
	case o.noService:
		u["service_provider"] = nil
	case len(o.service) > 0:
		if o.dailyCap < 1 {
			return nil, errors.New("--service needs --daily-cap N")
		}
		providers := map[string]string{}
		for _, s := range o.service {
			agent, name, ok := strings.Cut(s, "=")
			if !ok || agent == "" || name == "" {
				return nil, fmt.Errorf("--service %q is not AGENT=NAME", s)
			}
			providers[agent] = name
		}
		u["service_provider"] = map[string]any{"providers": providers, "daily_cap": o.dailyCap, "expires_at": expires}
	case o.dailyCap != 0:
		return nil, errors.New("--daily-cap needs --service")
	}
	switch {
	case o.noAuto && len(o.triggers) > 0:
		return nil, errors.New("pass --auto-trigger or --no-auto, not both")
	case o.noAuto:
		u["auto_dispatch"] = nil
	case len(o.triggers) > 0:
		ids := make([]string, 0, len(o.triggers))
		for _, t := range o.triggers {
			id, err := resolve(t)
			if err != nil {
				return nil, err
			}
			ids = append(ids, id)
		}
		u["auto_dispatch"] = map[string]any{"triggers": ids, "agent": o.autoAgent, "expires_at": expires}
	}
	if len(u) == 0 {
		return nil, errors.New("nothing to change; pass --git-provider, --service, --auto-trigger or a --no- flag")
	}
	return u, nil
}

func (d Deps) dispatch(ctx context.Context, project, arg, agent string, asJSON bool) error {
	c, err := d.connect()
	if err != nil {
		return err
	}
	id, err := d.queuedIntentID(ctx, c, project, arg)
	if err != nil {
		return err
	}
	out, err := c.api.DispatchIntent(ctx, id, agent)
	if client.HasStatus(err, http.StatusForbidden) {
		return fmt.Errorf("you may dispatch your own intents as an engineer, and anyone's as a lead: %w", err)
	}
	if err != nil {
		return err
	}
	if asJSON {
		return writeJSON(d.Stdout, out)
	}
	whose := "your provider"
	if out.ProviderKind == "service" {
		whose = "the project's service provider"
	}
	fmt.Fprintf(d.Stdout, "Dispatched intent %s: %s on %s %s.\n", short(out.IntentID),
		client.Clean(out.Agent), whose, client.Clean(out.ProviderName))
	fmt.Fprintf(d.Stdout, "A runner must lease it by %s UTC, or the approval lapses.\n", out.ExpiresAt.UTC().Format(time.DateTime))
	return nil
}

// queuedIntentID resolves a full intent ID, or a unique suffix of at least
// 4 characters among the project's queued intents.
func (d Deps) queuedIntentID(ctx context.Context, c connection, project, arg string) (string, error) {
	if uuidPattern.MatchString(arg) {
		return arg, nil
	}
	if len(arg) < 4 {
		return "", fmt.Errorf("intent %q: pass the full ID or at least 4 characters of it", client.Clean(arg))
	}
	p, err := d.project(ctx, c, project)
	if err != nil {
		return "", err
	}
	list, err := c.api.Intents(ctx, p.ID, []string{client.IntentQueued}, false)
	if err != nil {
		return "", err
	}
	var hits []string
	for _, in := range list {
		if strings.HasSuffix(strings.ToLower(in.ID), strings.ToLower(arg)) {
			hits = append(hits, in.ID)
		}
	}
	switch len(hits) {
	case 1:
		return hits[0], nil
	case 0:
		return "", fmt.Errorf("no queued intent in %s ends in %q", client.Clean(p.Name), client.Clean(arg))
	}
	return "", fmt.Errorf("%d queued intents end in %q; pass more of the ID", len(hits), client.Clean(arg))
}

func (d Deps) registerRunner(ctx context.Context, o registerOpts) error {
	// Create the file first, so a bad path fails before a runner exists.
	f, err := os.OpenFile(o.tokenFile, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // The admin names the file.
	if err != nil {
		return fmt.Errorf("--token-file: %w", err)
	}
	written := false
	defer func() {
		_ = f.Close()
		if !written {
			_ = os.Remove(o.tokenFile)
		}
	}()
	c, err := d.connect()
	if err != nil {
		return err
	}
	in := client.RunnerInput{Name: o.name, Agents: o.agents, Providers: o.providers}
	if in.Providers == nil {
		in.Providers = []string{}
	}
	for _, name := range o.projects {
		p, err := d.project(ctx, c, name)
		if err != nil {
			return err
		}
		in.ProjectIDs = append(in.ProjectIDs, p.ID)
	}
	out, err := c.api.RegisterRunner(ctx, in)
	if client.HasStatus(err, http.StatusForbidden) {
		return fmt.Errorf("only an admin may register a runner: %w", err)
	}
	if err != nil {
		return err
	}
	if _, err := f.WriteString(out.Token + "\n"); err != nil {
		return fmt.Errorf("runner %s is registered but its token was not saved (%w); retire it and register again", client.Clean(out.Runner.Name), err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("runner %s is registered but its token was not saved (%w); retire it and register again", client.Clean(out.Runner.Name), err)
	}
	written = true
	fmt.Fprintf(d.Stdout, "Registered runner %s.\n", client.Clean(out.Runner.Name))
	d.printRunner(out.Runner)
	fmt.Fprintf(d.Stdout, "Its token is in %s, and is not shown again. Move the file to the runner's host.\n", o.tokenFile)
	return nil
}

func (d Deps) listRunners(ctx context.Context, asJSON bool) error {
	c, err := d.connect()
	if err != nil {
		return err
	}
	list, err := c.api.Runners(ctx)
	if err != nil {
		return err
	}
	if asJSON {
		return writeJSON(d.Stdout, list)
	}
	if len(list) == 0 {
		fmt.Fprintln(d.Stdout, "The org has no runners; an admin registers one with zt runner register.")
		return nil
	}
	for _, r := range list {
		d.printRunner(r)
	}
	return nil
}

func (d Deps) printRunner(r client.Runner) {
	w := d.Stdout
	state := "never seen"
	if r.LastSeenAt != nil {
		state = "seen " + r.LastSeenAt.UTC().Format(time.DateTime) + " UTC"
	}
	if r.RetiredAt != nil {
		state = "retired"
	}
	fmt.Fprintf(w, "  runner    %s (%s, %s)\n", client.Clean(r.Name), r.ID, state)
	fmt.Fprintf(w, "  agents    %s\n", client.Clean(strings.Join(r.Agents, ", ")))
	providers := "none reported"
	if len(r.Providers) > 0 {
		providers = client.Clean(strings.Join(r.Providers, ", "))
	}
	fmt.Fprintf(w, "  providers %s\n", providers)
}

func (d Deps) retireRunner(ctx context.Context, arg string) error {
	c, err := d.connect()
	if err != nil {
		return err
	}
	id, err := runnerID(ctx, c, arg)
	if err != nil {
		return err
	}
	r, err := c.api.RetireRunner(ctx, id)
	if client.HasStatus(err, http.StatusForbidden) {
		return fmt.Errorf("only an admin may retire a runner: %w", err)
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(d.Stdout, "Retired runner %s; its token no longer works.\n", client.Clean(r.Name))
	return nil
}

func (d Deps) mapRunner(ctx context.Context, arg, agent string, provider *string) error {
	c, err := d.connect()
	if err != nil {
		return err
	}
	id, err := runnerID(ctx, c, arg)
	if err != nil {
		return err
	}
	m, err := c.api.SetRunnerMapping(ctx, id, agent, provider)
	if err != nil {
		return err
	}
	if m.ProviderName == nil {
		fmt.Fprintf(d.Stdout, "Cleared your provider for %s on %s.\n", client.Clean(m.Agent), client.Clean(arg))
		return nil
	}
	fmt.Fprintf(d.Stdout, "Your dispatched %s intents on %s use provider %s.\n",
		client.Clean(m.Agent), client.Clean(arg), client.Clean(*m.ProviderName))
	return nil
}

// runnerID resolves a runner ID, or a runner name in the org.
func runnerID(ctx context.Context, c connection, arg string) (string, error) {
	if uuidPattern.MatchString(arg) {
		return arg, nil
	}
	list, err := c.api.Runners(ctx)
	if err != nil {
		return "", err
	}
	for _, r := range list {
		if r.Name == arg && r.RetiredAt == nil {
			return r.ID, nil
		}
	}
	return "", fmt.Errorf("no runner %q; zt runner ls lists them", client.Clean(arg))
}

func (d Deps) showDispatchSettings(ctx context.Context, project string, asJSON bool) error {
	c, err := d.connect()
	if err != nil {
		return err
	}
	p, err := d.project(ctx, c, project)
	if err != nil {
		return err
	}
	s, err := c.api.DispatchSettings(ctx, p.ID)
	if err != nil {
		return err
	}
	if asJSON {
		return writeJSON(d.Stdout, s)
	}
	d.printDispatchSettings(p.Name, s)
	return nil
}

func (d Deps) updateDispatchSettings(ctx context.Context, project string, o settingsOpts) error {
	c, err := d.connect()
	if err != nil {
		return err
	}
	p, err := d.project(ctx, c, project)
	if err != nil {
		return err
	}
	u, err := o.update(d.Now(), func(t string) (string, error) {
		return d.triggerID(ctx, c, p.ID, t)
	})
	if err != nil {
		return err
	}
	s, err := c.api.UpdateDispatchSettings(ctx, p.ID, u)
	if client.HasStatus(err, http.StatusForbidden) {
		return fmt.Errorf("only a lead of %s may change its runner settings: %w", client.Clean(p.Name), err)
	}
	if err != nil {
		return err
	}
	fmt.Fprintln(d.Stdout, "Runner settings updated.")
	d.printDispatchSettings(p.Name, s)
	return nil
}

func (d Deps) printDispatchSettings(project string, s client.DispatchSettings) {
	w := d.Stdout
	fmt.Fprintf(w, "  project       %s\n", client.Clean(project))
	git := "none"
	if s.GitProvider != nil {
		git = client.Clean(*s.GitProvider)
	}
	fmt.Fprintf(w, "  git provider  %s\n", git)
	if sp := s.ServiceProvider; sp != nil {
		agents := make([]string, 0, len(sp.Providers))
		for a, n := range sp.Providers {
			agents = append(agents, client.Clean(a)+"="+client.Clean(n))
		}
		sort.Strings(agents)
		fmt.Fprintf(w, "  service       %s, at most %d runs a day, until %s UTC\n",
			strings.Join(agents, ", "), sp.DailyCap, sp.ExpiresAt.UTC().Format(time.DateTime))
	} else {
		fmt.Fprintln(w, "  service       off")
	}
	if a := s.AutoDispatch; a != nil {
		ids := make([]string, 0, len(a.Triggers))
		for _, t := range a.Triggers {
			ids = append(ids, short(t))
		}
		fmt.Fprintf(w, "  auto-dispatch triggers %s on %s, until %s UTC\n",
			strings.Join(ids, ", "), client.Clean(a.Agent), a.ExpiresAt.UTC().Format(time.DateTime))
	} else {
		fmt.Fprintln(w, "  auto-dispatch off")
	}
	retro := "off"
	if s.Retro {
		retro = "on"
	}
	fmt.Fprintf(w, "  retro         %s\n", retro)
}
