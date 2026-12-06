// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"zentri.dev/zentri/cli/internal/client"
)

func newTriggerCmd(d Deps) *cobra.Command {
	var project string
	cmd := &cobra.Command{
		Use:     "trigger",
		Aliases: []string{"triggers"},
		Short:   "Manage the project's triggers",
		Long: `A trigger registers an intent for you on a cron schedule, on a signed
webhook delivery, or on a message in a Slack channel. The intent goes
through the same duplicate check as zt start and waits as queued until
the project's start policy lets it run; a duplicate of open work joins
that work. Leads define triggers; anyone in the org may read them.`,
		Args: cobra.NoArgs,
	}
	cmd.PersistentFlags().StringVar(&project, "project", "", projectHelp)

	var asJSON bool
	ls := &cobra.Command{
		Use:     "ls",
		Aliases: []string{"list"},
		Short:   "List the project's triggers",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return d.listTriggers(cmd.Context(), project, asJSON)
		},
	}
	ls.Flags().BoolVar(&asJSON, "json", false, "print the API's triggers as JSON")

	var showJSON bool
	show := &cobra.Command{
		Use:   "show TRIGGER",
		Short: "Show a trigger and its latest firings",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.showTrigger(cmd.Context(), project, args[0], showJSON)
		},
	}
	show.Flags().BoolVar(&showJSON, "json", false, "print the API's trigger as JSON")

	var in createOpts
	create := &cobra.Command{
		Use:   "create NAME --prompt TEXT (--schedule CRON | --webhook | --slack-channel ID)",
		Short: "Define a trigger (leads only)",
		Long: `Define a trigger. Exactly one of --schedule, --webhook and --slack-channel
says what fires it.

  --schedule "0 3 * * 1-5"   five-field cron, in UTC
  --webhook                  a signed webhook; zt prints its URL and signing
                             key once, for the sender's secret
  --slack-channel C0123      a message in the channel, passed on by the bot

The intent's prompt is --prompt. A webhook or Slack message adds its text
below the prompt, marked as text from outside Zentri. A webhook takes every
event unless --event or --label narrows it. Pull requests from Zentri's own
runs never fire a trigger.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			in.name = args[0]
			in.maxSet = cmd.Flags().Changed("max-per-hour")
			return d.createTrigger(cmd.Context(), project, in)
		},
	}
	f := create.Flags()
	f.StringVar(&in.prompt, "prompt", "", "the intent each firing registers")
	f.StringVar(&in.schedule, "schedule", "", "fire on this five-field cron `EXPR`, in UTC")
	f.BoolVar(&in.webhook, "webhook", false, "fire on signed webhook deliveries")
	f.StringVar(&in.channel, "slack-channel", "", "fire on messages in this Slack channel `ID`")
	f.StringSliceVar(&in.events, "event", nil, "webhook only: take only this `EVENT` or EVENT.ACTION (repeatable)")
	f.StringSliceVar(&in.labels, "label", nil, "webhook only: take only events with this `LABEL` (repeatable)")
	f.IntVar(&in.maxPerHour, "max-per-hour", 0, "fire at most `N` times an hour (default: the server's)")
	f.BoolVar(&in.disabled, "disabled", false, "create the trigger turned off")
	_ = create.MarkFlagRequired("prompt")

	var up updateOpts
	set := &cobra.Command{
		Use:   "set TRIGGER",
		Short: "Change a trigger (leads only; you become its owner)",
		Long: `Change a trigger's prompt, schedule, filters or hourly cap. Firings run as
the trigger's owner, and the lead who changes a trigger becomes its owner.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var u client.TriggerUpdate
			fl := cmd.Flags()
			if fl.Changed("prompt") {
				u.Prompt = &up.prompt
			}
			if fl.Changed("schedule") {
				u.Schedule = &up.schedule
			}
			if fl.Changed("event") {
				u.Events = &up.events
			}
			if fl.Changed("label") {
				u.Labels = &up.labels
			}
			if fl.Changed("max-per-hour") {
				u.MaxPerHour = &up.maxPerHour
			}
			if u == (client.TriggerUpdate{}) {
				return errors.New("nothing to change; pass --prompt, --schedule, --event, --label or --max-per-hour")
			}
			return d.updateTrigger(cmd.Context(), project, args[0], u, "updated")
		},
	}
	sf := set.Flags()
	sf.StringVar(&up.prompt, "prompt", "", "the intent each firing registers")
	sf.StringVar(&up.schedule, "schedule", "", "the five-field cron `EXPR`, in UTC")
	sf.StringSliceVar(&up.events, "event", nil, "webhook only: the `EVENT` filter; --event= clears it")
	sf.StringSliceVar(&up.labels, "label", nil, "webhook only: the `LABEL` filter; --label= clears it")
	sf.IntVar(&up.maxPerHour, "max-per-hour", 0, "fire at most `N` times an hour")

	toggle := func(use, short string, on bool) *cobra.Command {
		return &cobra.Command{
			Use:   use + " TRIGGER",
			Short: short,
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				return d.updateTrigger(cmd.Context(), project, args[0], client.TriggerUpdate{Enabled: &on}, use+"d")
			},
		}
	}
	rotate := &cobra.Command{
		Use:   "rotate-key TRIGGER",
		Short: "Give a webhook trigger a new signing key (leads only)",
		Long: `Give a webhook trigger a new signing key. The old key stops working at once,
so set the new one as the sender's secret straight away.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.updateTrigger(cmd.Context(), project, args[0], client.TriggerUpdate{RotateKey: true}, "given a new signing key")
		},
	}
	rm := &cobra.Command{
		Use:     "rm TRIGGER",
		Aliases: []string{"delete"},
		Short:   "Delete a trigger (leads only)",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.deleteTrigger(cmd.Context(), project, args[0])
		},
	}
	cmd.AddCommand(ls, show, create, set,
		toggle("enable", "Turn a trigger on (leads only)", true),
		toggle("disable", "Turn a trigger off (leads only)", false),
		rotate, rm)
	return cmd
}

type createOpts struct {
	name, prompt, schedule, channel string
	webhook, disabled, maxSet       bool
	events, labels                  []string
	maxPerHour                      int
}

type updateOpts struct {
	prompt, schedule string
	events, labels   []string
	maxPerHour       int
}

func (o createOpts) input() (client.TriggerInput, error) {
	in := client.TriggerInput{Name: o.name, Prompt: o.prompt}
	n := 0
	if o.schedule != "" {
		n++
		in.Kind, in.Schedule = client.TriggerSchedule, &o.schedule
	}
	if o.webhook {
		n++
		in.Kind, in.Events, in.Labels = client.TriggerWebhook, o.events, o.labels
	}
	if o.channel != "" {
		n++
		in.Kind, in.SlackChannel = client.TriggerSlack, &o.channel
	}
	if n != 1 {
		return in, errors.New("pass exactly one of --schedule, --webhook and --slack-channel")
	}
	if in.Kind != client.TriggerWebhook && (len(o.events) > 0 || len(o.labels) > 0) {
		return in, errors.New("--event and --label filter webhook triggers only")
	}
	if o.maxSet {
		in.MaxPerHour = &o.maxPerHour
	}
	if o.disabled {
		off := false
		in.Enabled = &off
	}
	return in, nil
}

func (d Deps) createTrigger(ctx context.Context, project string, o createOpts) error {
	in, err := o.input()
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
	t, err := c.api.CreateTrigger(ctx, p.ID, in)
	if client.HasStatus(err, http.StatusForbidden) {
		return fmt.Errorf("only a lead of %s may define its triggers: %w", client.Clean(p.Name), err)
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(d.Stdout, "Created trigger %s.\n", client.Clean(t.Name))
	d.printTrigger(c, t)
	return nil
}

func (d Deps) listTriggers(ctx context.Context, project string, asJSON bool) error {
	c, err := d.connect()
	if err != nil {
		return err
	}
	p, err := d.project(ctx, c, project)
	if err != nil {
		return err
	}
	list, err := c.api.Triggers(ctx, p.ID)
	if err != nil {
		return err
	}
	if asJSON {
		return writeJSON(d.Stdout, list)
	}
	if len(list) == 0 {
		fmt.Fprintf(d.Stdout, "%s has no triggers.\n", client.Clean(p.Name))
		return nil
	}
	for _, t := range list {
		state := "on "
		if !t.Enabled {
			state = "off"
		}
		fmt.Fprintf(d.Stdout, "%s  %s  %-8s %-20s %s\n", short(t.ID), state, client.Clean(t.Kind), truncate(t.Name, 20), firesOn(t))
	}
	return nil
}

func (d Deps) showTrigger(ctx context.Context, project, arg string, asJSON bool) error {
	c, err := d.connect()
	if err != nil {
		return err
	}
	id, err := d.triggerID(ctx, c, project, arg)
	if err != nil {
		return err
	}
	t, err := c.api.Trigger(ctx, id)
	if err != nil {
		return err
	}
	if asJSON {
		return writeJSON(d.Stdout, t)
	}
	d.printTrigger(c, t)
	if len(t.RecentEvents) == 0 {
		fmt.Fprintln(d.Stdout, "  fired     never")
		return nil
	}
	fmt.Fprintln(d.Stdout, "  latest firings:")
	for _, e := range t.RecentEvents {
		what := client.Clean(e.Outcome)
		if e.Reason != nil {
			what += " (" + client.Clean(*e.Reason) + ")"
		}
		if e.IntentID != nil {
			what += " intent " + short(*e.IntentID)
		}
		fmt.Fprintf(d.Stdout, "    %s  %s\n", e.CreatedAt.UTC().Format(time.DateTime), what)
	}
	return nil
}

func (d Deps) updateTrigger(ctx context.Context, project, arg string, u client.TriggerUpdate, done string) error {
	c, err := d.connect()
	if err != nil {
		return err
	}
	id, err := d.triggerID(ctx, c, project, arg)
	if err != nil {
		return err
	}
	t, err := c.api.UpdateTrigger(ctx, id, u)
	if client.HasStatus(err, http.StatusForbidden) {
		return fmt.Errorf("only a lead may change a trigger: %w", err)
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(d.Stdout, "Trigger %s %s.\n", client.Clean(t.Name), done)
	d.printTrigger(c, t)
	return nil
}

func (d Deps) deleteTrigger(ctx context.Context, project, arg string) error {
	c, err := d.connect()
	if err != nil {
		return err
	}
	id, err := d.triggerID(ctx, c, project, arg)
	if err != nil {
		return err
	}
	err = c.api.DeleteTrigger(ctx, id)
	if client.HasStatus(err, http.StatusForbidden) {
		return fmt.Errorf("only a lead may delete a trigger: %w", err)
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(d.Stdout, "Deleted trigger %s.\n", client.Clean(arg))
	return nil
}

// triggerID resolves a trigger ID, or a trigger name in the project.
func (d Deps) triggerID(ctx context.Context, c connection, project, arg string) (string, error) {
	if uuidPattern.MatchString(arg) {
		return arg, nil
	}
	p, err := d.project(ctx, c, project)
	if err != nil {
		return "", err
	}
	list, err := c.api.Triggers(ctx, p.ID)
	if err != nil {
		return "", err
	}
	for _, t := range list {
		if t.Name == arg {
			return t.ID, nil
		}
	}
	return "", fmt.Errorf("no trigger %q in %s; zt trigger ls lists them", client.Clean(arg), client.Clean(p.Name))
}

// firesOn says what fires a trigger.
func firesOn(t client.Trigger) string {
	switch {
	case t.Schedule != nil:
		return "cron " + client.Clean(*t.Schedule) + " UTC"
	case t.SlackChannel != nil:
		return "Slack channel " + client.Clean(*t.SlackChannel)
	case t.Kind == client.TriggerWebhook:
		var f []string
		if len(t.Events) > 0 {
			f = append(f, "events "+client.Clean(strings.Join(t.Events, ", ")))
		}
		if len(t.Labels) > 0 {
			f = append(f, "labels "+client.Clean(strings.Join(t.Labels, ", ")))
		}
		if len(f) == 0 {
			return "every webhook delivery"
		}
		return "webhook " + strings.Join(f, "; ")
	}
	return client.Clean(t.Kind)
}

func (d Deps) printTrigger(c connection, t client.Trigger) {
	w := d.Stdout
	state := "on"
	if !t.Enabled {
		state = "off"
	}
	fmt.Fprintf(w, "  trigger   %s (%s, %s)\n", client.Clean(t.Name), t.ID, state)
	fmt.Fprintf(w, "  fires on  %s\n", firesOn(t))
	if t.NextRunAt != nil && t.Enabled {
		fmt.Fprintf(w, "  next run  %s UTC\n", t.NextRunAt.UTC().Format(time.DateTime))
	}
	fmt.Fprintf(w, "  owner     %s, at most %d an hour\n", client.Clean(t.OwnerHandle), t.MaxPerHour)
	fmt.Fprintf(w, "  prompt    %s\n", truncate(t.Prompt, 70))
	if t.WebhookPath != "" {
		fmt.Fprintf(w, "  url       %s%s\n", strings.TrimRight(c.cfg.Server, "/"), t.WebhookPath)
	}
	if t.SigningKey != "" {
		fmt.Fprintf(w, "  signing key  %s\n", t.SigningKey)
		fmt.Fprintln(w, "Set the signing key as the sender's webhook secret now: it is not shown again.")
	}
}
