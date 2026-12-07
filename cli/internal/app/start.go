// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"zentri.dev/zentri/adapters"
	"zentri.dev/zentri/cli/internal/client"
	"zentri.dev/zentri/cli/internal/kit"
	"zentri.dev/zentri/cli/internal/local"
	"zentri.dev/zentri/pkg/launcher"
)

// codexTrustNote tells the person the one step Zentri leaves to them in Codex.
const codexTrustNote = "Codex runs new hooks only once you trust them. Trust the Zentri hooks in /hooks when Codex asks."

// choiceHelp says what each resolution does, in the words the prompt shows.
var choiceHelp = map[string]string{
	"merge":           "join the matching work instead of starting new work",
	"queue":           "wait until the matching work ends",
	"run_anyway":      "start a separate session anyway",
	"fork":            "start a competing attempt next to it",
	"join_as_watcher": "watch the owner's work; the owner is told",
	"escalate":        "ask the project leads to decide",
}

type startOpts struct {
	agent, fork, resolution, project, repo, queued, launcher, credential string
	yes, json                                                            bool
}

// credentials maps --credential to the auth the model router hears.
var credentials = map[string]string{"api-key": client.AuthAPIKey, "subscription": client.AuthSubscription}

// skipReasons say why a route applied no model, in the words zt start prints.
var skipReasons = map[string]string{
	"disabled":     "the project's router is off",
	"subscription": "the agent runs on a subscription; --credential api-key routes an API key session",
	"no_model":     "the router has no models for this agent",
	"no_prompt":    "the coordinator holds no prompt to classify",
}

func newStartCmd(d Deps) *cobra.Command {
	var o startOpts
	cmd := &cobra.Command{
		Use:   "start <prompt> | start --queued <intent-id> [prompt]",
		Short: "Register a task and launch an agent for it",
		Long: `Register a task with the coordinator, which compares it with active,
queued and finished work first.

New work launches an agent in its own git worktree and tmux session. When the
task matches existing work, zt shows the match and the choices. On a terminal
it asks, and Enter takes the marked default. Elsewhere it exits 2 so a script
can rerun with --resolution or --yes.

The agent command comes from --agent, then ZENTRI_AGENT, then the config's
"agent", then "claude". zt passes the prompt as its last argument.

The launcher comes from --launcher, then ZENTRI_LAUNCHER, then the config's
"launcher", then local-dev. local-dev runs the agent on this machine with
your permissions. openshell runs it in an OpenShell sandbox, through the
openshell CLI and a gateway you run, from a zentri-agent image you built.
The sandbox clones the branch, and zt done brings the branch home and
deletes the sandbox.

Every worktree gets a git pre-commit hook that warns when a staged file is
held by another session. When the agent is claude, codex or opencode, zt
also gives it the Zentri MCP server and hooks that claim each file before
the agent edits it. Codex reads the shared "zentri" profile, which zt
keeps in $CODEX_HOME (default ~/.codex).

When a lead turns on the project's model router, the coordinator picks a
cheap or a frontier model for the task and zt passes it as the agent's model
flag. It routes only an agent that runs on an API key: pass --credential
api-key, or set ZENTRI_CREDENTIAL. The default, subscription, keeps the
agent's own model. zt reads no credential, only what you declare.

--queued starts an intent of yours that waits in the queue, once zt ls says
the work it waited for ended. It launches the same way; the agent gets the
prompt you pass, else the intent's summary.`,
		Example: `  zt start "add CSV export to the reports page"
  zt start --resolution run_anyway "fix the flaky login test"
  zt start --fork 1a2b3c4d "try the export with streaming instead"
  zt start --queued 01900000-0000-7000-8000-00000000cc01`,
		Args: func(cmd *cobra.Command, args []string) error {
			if o.queued != "" {
				return nil
			}
			return cobra.MinimumNArgs(1)(cmd, args)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if o.queued != "" {
				return d.startQueued(cmd.Context(), strings.Join(args, " "), o)
			}
			return d.start(cmd.Context(), strings.Join(args, " "), o)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.agent, "agent", "", `agent command line (default "claude")`)
	f.StringVar(&o.fork, "fork", "", "start a competing attempt at this intent, or at this session's intent (full ID)")
	f.StringVar(&o.resolution, "resolution", "", "answer to a match: "+strings.Join(client.Resolutions, ", "))
	f.BoolVar(&o.yes, "yes", false, "take the coordinator's default answer to a match without asking")
	f.StringVar(&o.project, "project", "", "project name or ID (default $ZENTRI_PROJECT, then the config)")
	f.StringVar(&o.repo, "repo", "", "git repository to branch the worktree from (default the current directory)")
	f.BoolVar(&o.json, "json", false, "print the registration result as JSON and never ask")
	f.StringVar(&o.queued, "queued", "", "start this queued intent of yours (full ID) instead of registering a new task")
	f.StringVar(&o.launcher, "launcher", "", `where the agent runs: "local-dev" or "openshell" (default "local-dev")`)
	f.StringVar(&o.credential, "credential", "", `what the agent authenticates with: "api-key" or "subscription" (default $ZENTRI_CREDENTIAL, then "subscription")`)
	return cmd
}

// launchPlan is everything a launch needs that can be checked before the
// coordinator hears about the task, so a bad flag never leaves a session
// behind.
type launchPlan struct {
	launcher  launcher.Launcher
	agent     []string
	kind      string // kit.AgentKind of agent
	codexHome string // set for Codex on the host
	repo      string
	exe       string
	store     local.Store
	// route asks the model router for a model. It is nil for an agent
	// without a kit, which the router does not know.
	route *client.RouteRequest
	// skillsVersion is the skill version of the kit the agent will run
	// (ADR-0023), or empty for a kit without skills.
	skillsVersion string
}

// skills sets plan.skillsVersion. A local Claude Code or OpenCode kit
// carries the repository's skills, so a bad override fails here, before
// the coordinator registers anything. A sandbox image carries the
// TemplateSkills. Local Codex and other agents get no skills.
func (plan *launchPlan) skills(ctx context.Context) error {
	var err error
	switch {
	case sandboxed(plan.launcher):
		var name string
		if name, err = launcher.SandboxKit(plan.agent[0]); err == nil && name != "stub" {
			plan.skillsVersion, err = adapters.TemplateSkillsVersion()
		}
	case plan.kind == kit.Claude || plan.kind == kit.OpenCode:
		var set []adapters.File
		if set, err = kit.Skills(ctx, plan.repo); err == nil {
			plan.skillsVersion = adapters.SkillsVersion(set)
		}
	}
	return err
}

func (d Deps) start(ctx context.Context, prompt string, o startOpts) error {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return errors.New("the prompt is empty")
	}
	if o.resolution != "" && !slices.Contains(client.Resolutions, o.resolution) {
		return fmt.Errorf("--resolution %q is not one of %s", o.resolution, strings.Join(client.Resolutions, ", "))
	}
	if o.fork != "" && !uuidPattern.MatchString(o.fork) {
		return fmt.Errorf("--fork %q is not a full intent or session ID", o.fork)
	}
	c, err := d.connect()
	if err != nil {
		return err
	}
	plan, err := d.plan(c.cfg.Config, o)
	if err != nil {
		return err
	}
	if err := plan.skills(ctx); err != nil {
		return err
	}
	p, err := d.project(ctx, c, o.project)
	if err != nil {
		return err
	}
	in := client.RegisterInput{Prompt: prompt, Resolution: o.resolution, AcceptDefault: o.yes, Route: plan.route,
		SkillsVersion: plan.skillsVersion}
	if o.fork != "" {
		parent, err := forkParent(ctx, c.api, o.fork)
		if err != nil {
			return err
		}
		in.ForkOf = &parent
	}

	res, err := d.register(ctx, c.api, p.ID, in, o)
	if err != nil {
		return err
	}
	if res.Intent.Status == client.IntentActive {
		return d.launch(ctx, c, p, prompt, plan, client.IntentStarted{IntentRegistered: res}, o.json)
	}
	if o.json {
		return writeJSON(d.Stdout, stripToken(res))
	}
	d.printOutcome(res)
	return nil
}

// startQueued starts the caller's queued intent and launches its agent the
// way start launches an active registration. Everything that can fail
// before the coordinator creates the session is checked first.
func (d Deps) startQueued(ctx context.Context, prompt string, o startOpts) error {
	if !uuidPattern.MatchString(o.queued) {
		return fmt.Errorf("--queued %q is not a full intent ID", o.queued)
	}
	if o.fork != "" || o.resolution != "" || o.yes || o.project != "" {
		return errors.New("--queued starts an intent that is already registered; --fork, --resolution, --yes and --project do not apply to it")
	}
	c, err := d.connect()
	if err != nil {
		return err
	}
	plan, err := d.plan(c.cfg.Config, o)
	if err != nil {
		return err
	}
	if err := plan.skills(ctx); err != nil {
		return err
	}
	in, err := c.api.Intent(ctx, o.queued)
	if client.HasStatus(err, http.StatusNotFound) {
		return fmt.Errorf("--queued %s names no intent", o.queued)
	}
	if err != nil {
		return err
	}
	if in.Status != client.IntentQueued {
		return notQueued(in.ID, in.Status)
	}
	if prompt = strings.TrimSpace(prompt); prompt == "" {
		prompt = summaryOf(in)
	}
	if prompt == "" {
		return fmt.Errorf("intent %s has no summary to give the agent; pass the prompt after the intent ID", short(in.ID))
	}
	p, err := d.project(ctx, c, in.ProjectID)
	if err != nil {
		return err
	}
	res, err := c.api.StartIntent(ctx, in.ID, plan.route, plan.skillsVersion)
	if client.HasCode(err, client.CodeIntentNotQueued) {
		return notQueued(in.ID, "")
	}
	if err != nil {
		return err
	}
	if w := res.WaitedOn; w != nil && !slices.Contains([]string{client.IntentDone, client.IntentAbandoned, client.IntentMerged}, w.Status) {
		fmt.Fprintf(d.Stderr, "zentri: intent %s waited on intent %s, which is still %s; starting it anyway.\n", short(in.ID), short(w.IntentID), client.Clean(w.Status))
	}
	return d.launch(ctx, c, p, prompt, plan, res, o.json)
}

func notQueued(id, status string) error {
	if status == "" {
		return fmt.Errorf("intent %s is no longer queued; zt ls shows your sessions", short(id))
	}
	return fmt.Errorf("intent %s is %s, not queued; only a queued intent can be started", short(id), client.Clean(status))
}

func (d Deps) plan(cfg local.Config, o startOpts) (launchPlan, error) {
	line := o.agent
	for _, s := range []string{d.Getenv("ZENTRI_AGENT"), cfg.Agent, "claude"} {
		if line == "" {
			line = s
		}
	}
	agent, err := splitWords(line)
	if err != nil {
		return launchPlan{}, err
	}
	name := o.launcher
	for _, s := range []string{d.Getenv("ZENTRI_LAUNCHER"), cfg.Launcher} {
		if name == "" {
			name = s
		}
	}
	l, err := d.launcherNamed(name)
	if err != nil {
		return launchPlan{}, err
	}
	if sandboxed(l) {
		if _, err := launcher.SandboxKit(agent[0]); err != nil {
			return launchPlan{}, err
		}
	}
	cred := o.credential
	for _, s := range []string{d.Getenv("ZENTRI_CREDENTIAL"), "subscription"} {
		if cred == "" {
			cred = s
		}
	}
	auth, ok := credentials[cred]
	if !ok {
		return launchPlan{}, fmt.Errorf("--credential %q is not api-key or subscription", cred)
	}
	kind := kit.AgentKind(agent)
	// A model the person put on the agent's command line wins, so zt asks
	// for no route then.
	var route *client.RouteRequest
	if (kind == kit.Claude || kind == kit.Codex || kind == kit.OpenCode) && !slices.ContainsFunc(agent[1:], namesModel) {
		route = &client.RouteRequest{Agent: kind, Auth: auth}
	}
	var codexHome string
	if kind == kit.Codex && !sandboxed(l) {
		if codexHome, err = d.codexHome(); err != nil {
			return launchPlan{}, err
		}
	}
	repo := o.repo
	if repo == "" {
		if repo, err = d.Getwd(); err != nil {
			return launchPlan{}, err
		}
	}
	if repo, err = filepath.Abs(repo); err != nil {
		return launchPlan{}, err
	}
	if fi, err := os.Stat(repo); err != nil || !fi.IsDir() {
		return launchPlan{}, fmt.Errorf("--repo %s is not a directory", repo)
	}
	exe, err := d.Executable()
	if err != nil {
		return launchPlan{}, fmt.Errorf("find the zt binary for the heartbeat: %w", err)
	}
	if !filepath.IsAbs(exe) {
		return launchPlan{}, fmt.Errorf("the zt binary path %q is not absolute", exe)
	}
	store, err := local.NewStore(d.Getenv)
	if err != nil {
		return launchPlan{}, err
	}
	return launchPlan{launcher: l, agent: agent, kind: kind, codexHome: codexHome, repo: repo, exe: exe, store: store, route: route}, nil
}

// namesModel reports whether an agent argument sets the agent's model.
func namesModel(arg string) bool {
	return arg == "--model" || arg == "-m" || strings.HasPrefix(arg, "--model=")
}

// codexHome is where Codex reads its profiles: $CODEX_HOME, else ~/.codex.
func (d Deps) codexHome() (string, error) {
	home := d.Getenv("CODEX_HOME")
	if home == "" && d.Getenv("HOME") != "" {
		home = filepath.Join(d.Getenv("HOME"), ".codex")
	}
	if !filepath.IsAbs(home) {
		return "", errors.New("zt writes the Zentri profile for Codex to $CODEX_HOME or ~/.codex; set CODEX_HOME or HOME to an absolute path")
	}
	return filepath.Clean(home), nil
}

// forkParent turns --fork into an intent ID: the ID itself if it names an
// intent, else the intent of the session it names.
func forkParent(ctx context.Context, api *client.Client, id string) (string, error) {
	in, err := api.Intent(ctx, id)
	if err == nil {
		return in.ID, nil
	}
	if !client.HasStatus(err, http.StatusNotFound) {
		return "", fmt.Errorf("--fork: %w", err)
	}
	s, err := api.Session(ctx, id)
	if client.HasStatus(err, http.StatusNotFound) {
		return "", fmt.Errorf("--fork %s names no intent or session", id)
	}
	if err != nil {
		return "", fmt.Errorf("--fork: %w", err)
	}
	if s.IntentID == nil {
		return "", fmt.Errorf("--fork: session %s has no intent to fork", short(id))
	}
	return *s.IntentID, nil
}

// register posts the task until the coordinator stores it. A match asks the
// person on a terminal and otherwise fails with ExitDecision.
func (d Deps) register(ctx context.Context, api *client.Client, projectID string, in client.RegisterInput, o startOpts) (client.IntentRegistered, error) {
	var answers *bufio.Reader
	for {
		res, err := api.RegisterIntent(ctx, projectID, in)
		if err != nil {
			return client.IntentRegistered{}, err
		}
		if res.Registered {
			return res, nil
		}
		ch := res.Check
		if o.json {
			if err := writeJSON(d.Stdout, stripToken(res)); err != nil {
				return client.IntentRegistered{}, err
			}
		} else {
			d.describeMatch(res)
		}
		if res.Reason == client.ReasonResolutionNotAllowed {
			fmt.Fprintf(d.Stderr, "%q is not allowed for this match. Allowed: %s.\n", in.Resolution, strings.Join(ch.Choices, ", "))
		}
		if o.json || o.yes || !d.IsTTY() {
			return client.IntentRegistered{}, unresolved(res, in, o)
		}
		if answers == nil {
			answers = bufio.NewReader(d.Stdin)
		}
		pick, err := d.ask(answers, ch)
		if err != nil {
			return client.IntentRegistered{}, err
		}
		in.Resolution, in.AcceptDefault = pick, false
	}
}

func unresolved(res client.IntentRegistered, in client.RegisterInput, o startOpts) error {
	choices := strings.Join(res.Check.Choices, ", ")
	switch {
	case res.Reason == client.ReasonResolutionNotAllowed:
		return decisionNeeded("--resolution %s is not allowed here; rerun with --resolution set to one of %s", in.Resolution, choices)
	case o.yes && res.Check.DefaultChoice == nil:
		return decisionNeeded("--yes found no default for this match; rerun with --resolution set to one of %s", choices)
	case res.Check.DefaultChoice != nil:
		return decisionNeeded("a decision is needed; rerun with --resolution set to one of %s, or --yes to take %s", choices, *res.Check.DefaultChoice)
	}
	return decisionNeeded("a decision is needed; rerun with --resolution set to one of %s", choices)
}

// describeMatch prints the classification, the top candidates and the
// choices, default marked, to stderr.
func (d Deps) describeMatch(res client.IntentRegistered) {
	ch := res.Check
	w := d.Stderr
	fmt.Fprintf(w, "This task matches existing work (%s).\n", client.Clean(ch.Classification))
	for _, c := range topCandidates(ch.Candidates, 3) {
		owner := "@" + client.Clean(c.UserHandle)
		if c.Own {
			owner += " (you)"
		}
		fmt.Fprintf(w, "  intent %s  %s  %s  score %.2f", short(c.IntentID), c.Status, owner, c.Score)
		if c.TicketRef != nil {
			fmt.Fprintf(w, "  ticket %s", client.Clean(*c.TicketRef))
		}
		if c.SessionID != nil {
			fmt.Fprintf(w, "  session %s", short(*c.SessionID))
		}
		fmt.Fprintf(w, "\n    %s\n", truncate(c.Summary, 100))
		// The score is the strongest signal, which may be file overlap
		// rather than text similarity, so say what produced it.
		for _, r := range c.Reasons {
			fmt.Fprintf(w, "    - %s\n", truncate(r, 120))
		}
	}
	if ch.Degraded {
		fmt.Fprintf(w, "  (matching ran degraded: %s)\n", client.Clean(strings.Join(ch.DegradedSteps, ", ")))
	}
	fmt.Fprintln(w, "Choices:")
	for i, c := range ch.Choices {
		mark := ""
		if ch.DefaultChoice != nil && *ch.DefaultChoice == c {
			mark = " (default)"
		}
		fmt.Fprintf(w, "  %d) %-16s %s%s\n", i+1, c, choiceHelp[c], mark)
	}
}

func topCandidates(cs []client.Candidate, n int) []client.Candidate {
	if len(cs) > n {
		return cs[:n]
	}
	return cs
}

// ask reads a choice by name or number. Enter takes the default.
func (d Deps) ask(r *bufio.Reader, ch client.IntentCheck) (string, error) {
	for {
		if ch.DefaultChoice != nil {
			fmt.Fprintf(d.Stderr, "Choose 1-%d or a name [%s]: ", len(ch.Choices), *ch.DefaultChoice)
		} else {
			fmt.Fprintf(d.Stderr, "Choose 1-%d or a name: ", len(ch.Choices))
		}
		line, err := r.ReadString('\n')
		answer := strings.TrimSpace(line)
		if err != nil && answer == "" {
			if errors.Is(err, io.EOF) {
				return "", decisionNeeded("no choice made; rerun with --resolution set to one of %s", strings.Join(ch.Choices, ", "))
			}
			return "", err
		}
		switch n, nerr := strconv.Atoi(answer); {
		case answer == "" && ch.DefaultChoice != nil:
			return *ch.DefaultChoice, nil
		case nerr == nil && n >= 1 && n <= len(ch.Choices):
			return ch.Choices[n-1], nil
		case slices.Contains(ch.Choices, answer):
			return answer, nil
		}
		fmt.Fprintf(d.Stderr, "Pick one of %s.\n", strings.Join(ch.Choices, ", "))
	}
}

// launch starts the agent for an active intent, from a registration or a
// queued start. Any failure before the agent runs marks the session failed
// and deletes its token file.
func (d Deps) launch(ctx context.Context, c connection, p client.Project, prompt string, plan launchPlan, res client.IntentStarted, asJSON bool) error {
	if res.Session == nil || res.Token == "" {
		return fmt.Errorf("the coordinator registered intent %s as active without a session", short(res.Intent.ID))
	}
	sid := res.Session.ID
	if !uuidPattern.MatchString(sid) {
		return fmt.Errorf("the coordinator returned session ID %q, which is not a UUID", client.Clean(sid))
	}
	fail := func(cause error) error {
		// A canceled ctx must not stop the cleanup.
		ctx := context.WithoutCancel(ctx)
		_, serr := c.api.SetSessionStatus(ctx, sid, client.SessionFailed)
		if serr != nil {
			serr = fmt.Errorf("mark session %s failed: %w", short(sid), serr)
		}
		return errors.Join(cause, serr, plan.store.RemoveSessionFiles(sid))
	}

	// The Claude Code kit needs flags older releases lack. Checking here,
	// not in plan, runs the agent only when it would launch. A sandbox
	// image pins its own release.
	l := plan.launcher
	if plan.kind == kit.Claude && !sandboxed(l) {
		out, err := d.AgentVersion(ctx, plan.agent[0])
		if err == nil {
			err = adapters.CheckClaudeCodeVersion(out)
		}
		if err != nil {
			return fail(err)
		}
	}
	tokenFile, err := plan.store.WriteToken(sid, res.Token)
	if err != nil {
		return fail(fmt.Errorf("write the session token file: %w", err))
	}
	if _, err := plan.store.WriteState(local.SessionState{SessionID: sid, EditsFailOpen: p.EditsFailOpen}); err != nil {
		return fail(fmt.Errorf("write the session state file: %w", err))
	}
	model := d.routedModel(res.Route)
	in := res.Intent
	slug := strings.Join(firstWords(prompt, 6), " ")
	if in.TicketRef != nil && *in.TicketRef != "" {
		slug = *in.TicketRef
	}
	spec := launcher.Spec{
		SessionID:    sid,
		Slug:         slug,
		RepoDir:      plan.repo,
		AgentCommand: slices.Clone(plan.agent),
		Prompt:       prompt,
		Env: map[string]string{
			"ZENTRI_SERVER":             c.cfg.Server,
			"ZENTRI_PROJECT_ID":         p.ID,
			"ZENTRI_SESSION_ID":         sid,
			"ZENTRI_INTENT_ID":          in.ID,
			"ZENTRI_SESSION_TOKEN_FILE": tokenFile,
		},
		TokenFile:     tokenFile,
		EditsFailOpen: p.EditsFailOpen,
		Sidecar:       []string{plan.exe, "heartbeat", "--session", sid},
		Prepare: func(ctx context.Context, worktree string) (map[string]string, []string, error) {
			return kit.Prepare(ctx, worktree, kit.Session{
				SessionID: sid,
				ProjectID: p.ID,
				Server:    c.cfg.Server,
				TokenFile: tokenFile,
				Agent:     plan.kind,
				Exe:       plan.exe,
				CodexHome: plan.codexHome,
				Model:     model,
				Getenv:    d.Getenv,

				SkillsVersion: plan.skillsVersion,
			})
		},
	}
	if sandboxed(l) {
		// The image carries the kit, and the sandbox runs the heartbeat.
		spec.Sidecar, spec.Prepare = nil, nil
		spec.AgentCommand = slices.Concat(spec.AgentCommand, kit.ModelArgs(plan.kind, model), kit.PromptArgs(plan.kind))
		if plan.kind == kit.OpenCode && model != "" {
			cfg, err := kit.OpenCodeModel("", model)
			if err != nil {
				return fail(err)
			}
			spec.Env["OPENCODE_CONFIG_CONTENT"] = cfg
		}
	}
	if w := l.Warning(); w != "" {
		fmt.Fprintln(d.Stderr, w)
	}
	if plan.kind == kit.Codex && !sandboxed(l) {
		fmt.Fprintln(d.Stderr, codexTrustNote)
	}
	h, err := l.Launch(ctx, spec)
	if err != nil {
		return fail(fmt.Errorf("launch the agent: %w", err))
	}
	rec := local.Record{
		SessionID: sid,
		IntentID:  in.ID,
		ProjectID: p.ID,
		Server:    c.cfg.Server,
		Handle:    c.cfg.Handle,
		Summary:   summaryOf(*in),
		TokenFile: tokenFile,
		Launcher:  h,
		State:     local.StateLive,
		CreatedAt: d.Now().UTC(),
	}
	if err := plan.store.Save(rec); err != nil {
		stopErr := l.Stop(context.WithoutCancel(ctx), h)
		return fail(errors.Join(fmt.Errorf("save the local session record: %w", err), stopErr))
	}
	running, err := c.api.SetSessionStatus(ctx, sid, client.SessionRunning)
	if err != nil {
		return fmt.Errorf("the agent runs in session %s, but marking it running failed: %w", short(sid), err)
	}
	res.Session = &running
	if asJSON {
		res.IntentRegistered = stripToken(res.IntentRegistered)
		return writeJSON(d.Stdout, res)
	}
	w := d.Stdout
	fmt.Fprintf(w, "Started session %s for intent %s (%s).\n", short(sid), short(in.ID), client.Clean(in.Class))
	fmt.Fprintf(w, "  branch    %s\n  worktree  %s\n", h.Branch, h.Worktree)
	if r := res.Route; r != nil {
		fmt.Fprintf(w, "  model     %s\n", routeLine(*r, model))
	}
	fmt.Fprintf(w, "Attach with: zt attach %s\n", short(sid))
	return nil
}

// routedModel is the model the route applies, checked again here because
// it lands on the agent's command line. A name that fails the check
// launches the agent on its own default.
func (d Deps) routedModel(r *client.Route) string {
	if r == nil || r.Model == "" {
		return ""
	}
	if !kit.ValidModel(r.Model) {
		fmt.Fprintf(d.Stderr, "zentri: the coordinator routed to %q, which is not a model name; the agent keeps its own model.\n", client.Clean(r.Model))
		return ""
	}
	return r.Model
}

// routeLine says which model the router picked and by which rule, or why
// the agent keeps its own.
func routeLine(r client.Route, model string) string {
	if model != "" {
		how := "rule " + client.Clean(r.Rule)
		if r.Classifier == "llm" {
			how += ", LLM tiebreak"
		}
		return fmt.Sprintf("%s (%s tier, %s)", model, client.Clean(r.Tier), how)
	}
	why, ok := skipReasons[r.Skipped]
	switch {
	case r.Model != "":
		why = "the routed name is not a model name"
	case !ok:
		why = client.Clean(r.Skipped)
	}
	return "agent default (not routed: " + why + ")"
}

// printOutcome explains a registration that launched nothing.
func (d Deps) printOutcome(res client.IntentRegistered) {
	in := res.Intent
	w := d.Stdout
	m, hasMatch := matched(res)
	owner := "the owner"
	if hasMatch {
		owner = "@" + client.Clean(m.UserHandle)
	}
	switch in.Status {
	case client.IntentMerged:
		fmt.Fprintf(w, "Merged into intent %s by %s. No new session started.\n", shortPtr(in.MatchedIntentID), owner)
		if hasMatch && m.SessionID != nil {
			fmt.Fprintf(w, "Its session is %s. Attach with: zt attach %s\n", short(*m.SessionID), short(*m.SessionID))
		}
	case client.IntentQueued:
		fmt.Fprintf(w, "Queued as intent %s. No agent runs for it yet.\n", short(in.ID))
		if in.MatchedIntentID != nil {
			fmt.Fprintf(w, "It waits for intent %s by %s.\n", short(*in.MatchedIntentID), owner)
		}
	case client.IntentWatching:
		fmt.Fprintf(w, "You now watch %s's work on intent %s. %s was notified.\n", owner, shortPtr(in.MatchedIntentID), owner)
		if hasMatch {
			fmt.Fprintf(w, "  %s\n", truncate(m.Summary, 100))
		}
	case client.IntentEscalated:
		fmt.Fprintf(w, "Escalated intent %s. The project leads were notified and decide how it proceeds.\n", short(in.ID))
	default:
		fmt.Fprintf(w, "Registered intent %s with status %s.\n", short(in.ID), client.Clean(in.Status))
	}
}

func matched(res client.IntentRegistered) (client.Candidate, bool) {
	if res.Intent.MatchedIntentID == nil {
		return client.Candidate{}, false
	}
	for _, c := range res.Check.Candidates {
		if c.IntentID == *res.Intent.MatchedIntentID {
			return c, true
		}
	}
	return client.Candidate{}, false
}

// stripToken removes the session token and its metadata, whose display
// prefix is the start of the token.
func stripToken(res client.IntentRegistered) client.IntentRegistered {
	res.Token, res.TokenInfo = "", nil
	return res
}

func summaryOf(in client.Intent) string {
	if in.Summary != nil && *in.Summary != "" {
		return truncate(*in.Summary, 100)
	}
	return truncate(in.NormalizedText, 100)
}

func firstWords(s string, n int) []string {
	w := strings.Fields(s)
	if len(w) > n {
		w = w[:n]
	}
	return w
}
