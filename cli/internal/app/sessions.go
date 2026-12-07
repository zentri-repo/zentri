// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/spf13/cobra"

	"zentri.dev/zentri/cli/internal/client"
	"zentri.dev/zentri/cli/internal/local"
	"zentri.dev/zentri/pkg/launcher"
)

func optionalArg(args []string) string {
	if len(args) == 1 {
		return args[0]
	}
	return ""
}

func newAttachCmd(d Deps) *cobra.Command {
	return &cobra.Command{
		Use:   "attach [SESSION]",
		Short: "Attach your terminal to a session started on this machine",
		Long: `Attach your terminal to an agent session started on this machine. SESSION is
the full ID or its last 4 or more characters. Without SESSION, zt picks the
only live session, or lists them when there are several.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.attach(cmd.Context(), optionalArg(args))
		},
	}
}

func (d Deps) attach(ctx context.Context, arg string) error {
	store, err := local.NewStore(d.Getenv)
	if err != nil {
		return err
	}
	recs, err := store.List()
	if err != nil {
		return err
	}
	running := func(r local.Record) bool {
		if !live(r) {
			return false
		}
		l, err := d.launcherFor(r.Launcher)
		if err != nil {
			return false
		}
		ok, err := l.Alive(ctx, r.Launcher)
		return err == nil && ok
	}
	rec, err := pickRecord(recs, arg, running, "attach")
	if err != nil {
		return err
	}
	if !running(rec) {
		return fmt.Errorf("session %s is not running on this machine", short(rec.SessionID))
	}
	l, err := d.launcherFor(rec.Launcher)
	if err != nil {
		return err
	}
	return l.Attach(ctx, rec.Launcher)
}

func newStatusCmd(d Deps) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "status [SESSION]",
		Short: "Show who you are, your sessions on this machine, and your notices",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.status(cmd.Context(), optionalArg(args), asJSON)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print everything as one JSON object")
	return cmd
}

// sessionStatus is one local session with what the coordinator and the
// launcher say about it.
type sessionStatus struct {
	Local  local.Record    `json:"local"`
	Server *client.Session `json:"server,omitempty"`
	Alive  bool            `json:"alive"`
	// Notices are the session's notices its agent has not acknowledged.
	Notices []client.Notice `json:"notices"`
	// Context is what went into the session from the knowledge base.
	Context *client.ContextUsage `json:"context,omitempty"`
	Error   string               `json:"error,omitempty"`
}

// statusItems is how many served items zt status lists for each session
// when it lists them all. Naming a session lists every item.
const statusItems = 5

type statusReport struct {
	Server string    `json:"server"`
	Me     client.Me `json:"me"`
	// TokenStore is where this machine keeps the user token: keychain or
	// file. KeychainError says why it is in the file when the policy
	// prefers the keychain.
	TokenStore    local.TokenStore    `json:"token_store"`
	KeychainError string              `json:"keychain_error,omitempty"`
	Sessions      []sessionStatus     `json:"sessions"`
	Notices       []client.UserNotice `json:"notices"`
}

func (d Deps) status(ctx context.Context, arg string, asJSON bool) error {
	c, err := d.connect()
	if err != nil {
		return err
	}
	me, err := c.api.Me(ctx)
	if err != nil {
		return err
	}
	store, err := local.NewStore(d.Getenv)
	if err != nil {
		return err
	}
	recs, err := store.List()
	if err != nil {
		return err
	}
	if arg != "" {
		rec, err := pickRecord(recs, arg, nil, "status")
		if err != nil {
			return err
		}
		recs = []local.Record{rec}
	}
	rep := statusReport{Server: c.cfg.Server, Me: me, TokenStore: c.cfg.TokenStore, Sessions: []sessionStatus{}}
	if c.cfg.KeychainErr != nil {
		rep.KeychainError = c.cfg.KeychainErr.Error()
	}
	for _, r := range recs {
		if arg == "" && !live(r) {
			continue
		}
		st := sessionStatus{Local: r, Notices: []client.Notice{}}
		if s, err := c.api.Session(ctx, r.SessionID); err != nil {
			st.Error = err.Error()
		} else {
			st.Server = &s
			if ns, err := c.api.SessionNotices(ctx, r.SessionID); err != nil {
				st.Error = err.Error()
			} else if ns != nil {
				st.Notices = ns
			}
			if u, err := c.api.SessionContextUsage(ctx, r.SessionID); err != nil {
				st.Error = err.Error()
			} else {
				st.Context = &u
			}
		}
		if l, err := d.launcherFor(r.Launcher); err != nil {
			st.Error = err.Error()
		} else if ok, err := l.Alive(ctx, r.Launcher); err != nil {
			st.Error = err.Error()
		} else {
			st.Alive = ok
		}
		rep.Sessions = append(rep.Sessions, st)
	}
	if rep.Notices, err = c.api.UserNotices(ctx, true); err != nil {
		return err
	}
	if rep.Notices == nil {
		rep.Notices = []client.UserNotice{}
	}
	if asJSON {
		return writeJSON(d.Stdout, rep)
	}

	w := d.Stdout
	fmt.Fprintf(w, "Logged in to %s as @%s (%s).\n", c.cfg.Server, client.Clean(me.Handle), client.Clean(me.Role))
	fmt.Fprintf(w, "Token in %s.\n", tokenPlace(c.cfg, c.path))
	if rep.KeychainError != "" {
		fmt.Fprintf(w, "  The OS keychain did not take it: %s\n", rep.KeychainError)
	}
	if len(rep.Sessions) == 0 {
		fmt.Fprintln(w, "No live sessions on this machine.")
	} else {
		fmt.Fprintln(w, "Sessions on this machine:")
	}
	for _, s := range rep.Sessions {
		server := "unknown"
		if s.Server != nil {
			server = client.Clean(s.Server.Status)
		}
		agent := "agent not running"
		if s.Alive {
			agent = "agent running"
		}
		fmt.Fprintf(w, "  %s  %s, %s  %s\n", short(s.Local.SessionID), server, agent, s.Local.Summary)
		if s.Local.Launcher.Branch != "" {
			fmt.Fprintf(w, "    branch %s  worktree %s\n", s.Local.Launcher.Branch, s.Local.Launcher.Worktree)
		}
		if s.Error != "" {
			fmt.Fprintf(w, "    error: %s\n", s.Error)
		}
		if s.Context != nil {
			shown := statusItems
			if arg != "" {
				shown = len(s.Context.Items)
			}
			writeUsage(w, *s.Context, shown)
		}
		for _, n := range s.Notices {
			count := ""
			if n.Count > 1 {
				count = fmt.Sprintf(" (x%d)", n.Count)
			}
			fmt.Fprintf(w, "    ! %s%s\n", truncate(n.Text, 160), count)
		}
	}
	if len(rep.Notices) == 0 {
		fmt.Fprintln(w, "No new notices.")
		return nil
	}
	fmt.Fprintln(w, "Notices:")
	for _, n := range rep.Notices {
		fmt.Fprintf(w, "  %s  %s\n", n.CreatedAt.Local().Format("Jan 2 15:04"), noticeText(n))
	}
	return nil
}

// noticePayload is what the coordinator puts in intent, question, and
// decision notices.
type noticePayload struct {
	IntentID        string `json:"intent_id"`
	MatchedIntentID string `json:"matched_intent_id"`
	By              string `json:"by"`
	Class           string `json:"class"`
	// QuestionID, Question, Answer, and Source describe a question. To is
	// the person it was asked of. Reminder marks a second notice.
	QuestionID string `json:"question_id"`
	Question   string `json:"question"`
	Answer     string `json:"answer"`
	Source     string `json:"source"`
	To         string `json:"to"`
	Reminder   bool   `json:"reminder"`
	// DecisionID, Title, and Verdict describe a decision.
	DecisionID string `json:"decision_id"`
	Title      string `json:"title"`
	Verdict    string `json:"verdict"`
}

// questionNotice says a question notice, with the command that acts on
// it. It is empty when the payload names no question.
func questionNotice(kind string, p noticePayload, by string) string {
	if !uuidPattern.MatchString(p.QuestionID) {
		return ""
	}
	id, text := short(p.QuestionID), truncate(p.Question, 80)
	switch kind {
	case client.NoticeQuestionAsked:
		return fmt.Sprintf("%s%s's agent asks you question %s (zt questions answer %s): %s",
			reminder(p), by, id, p.QuestionID, text)
	case client.NoticeQuestionEscalated:
		to := "its recipient"
		if p.To != "" {
			to = "@" + client.Clean(p.To)
		}
		return fmt.Sprintf("Question %s to %s is still unanswered (zt questions answer %s): %s", id, to, p.QuestionID, text)
	case client.NoticeQuestionAnswered:
		from := by + " answered"
		if p.Source == client.AnswerReuse {
			from = "An earlier answer fits"
		}
		return fmt.Sprintf("%s question %s (zt questions show %s): %s", from, id, p.QuestionID, truncate(p.Answer, 80))
	case client.NoticeQuestionExpired:
		return fmt.Sprintf("Nobody answered question %s in time (zt questions show %s): %s", id, p.QuestionID, text)
	}
	return ""
}

// decisionNotice says a decision notice, with the command that acts on
// it. It is empty when the payload names no decision.
func decisionNotice(kind string, p noticePayload, by string) string {
	if !uuidPattern.MatchString(p.DecisionID) {
		return ""
	}
	id, title := short(p.DecisionID), truncate(p.Title, 80)
	switch kind {
	case client.NoticeDecisionPending:
		return fmt.Sprintf("%sDecision %s from %s's agent needs a review (zt decisions show %s, then approve or reject): %s",
			reminder(p), id, by, p.DecisionID, title)
	case client.NoticeDecisionDecided:
		verdict := "reviewed"
		if p.Verdict == client.VerdictApproved || p.Verdict == client.VerdictRejected {
			verdict = p.Verdict
		}
		return fmt.Sprintf("%s %s decision %s (zt decisions show %s): %s", by, verdict, id, p.DecisionID, title)
	}
	return ""
}

func reminder(p noticePayload) string {
	if p.Reminder {
		return "Reminder: "
	}
	return ""
}

// noticeText says a notice in plain words.
func noticeText(n client.UserNotice) string {
	var p noticePayload
	_ = json.Unmarshal(n.Payload, &p) // an unknown shape falls through to the generic text
	by := "someone"
	if p.By != "" {
		by = "@" + client.Clean(p.By)
	}
	switch n.Kind {
	case client.NoticeIntentWatcher:
		return fmt.Sprintf("%s is now watching your intent %s.", by, short(p.MatchedIntentID))
	case client.NoticeIntentEscalated:
		return fmt.Sprintf("%s escalated a match: their intent %s overlaps intent %s (%s). A lead needs to decide.",
			by, short(p.IntentID), short(p.MatchedIntentID), client.Clean(p.Class))
	case client.NoticeIntentUnblocked:
		var u client.IntentUnblocked
		if json.Unmarshal(n.Payload, &u) == nil && uuidPattern.MatchString(u.IntentID) {
			return fmt.Sprintf("Your queued intent %s can start: intent %s is %s. Run: zt start --queued %s",
				short(u.IntentID), short(u.WaitedOn), client.Clean(u.WaitedOnStatus), u.IntentID)
		}
	case client.NoticeQuestionAsked, client.NoticeQuestionEscalated, client.NoticeQuestionAnswered, client.NoticeQuestionExpired:
		if s := questionNotice(n.Kind, p, by); s != "" {
			return s
		}
	case client.NoticeDecisionPending, client.NoticeDecisionDecided:
		if s := decisionNotice(n.Kind, p, by); s != "" {
			return s
		}
	}
	return fmt.Sprintf("%s notice from %s.", client.Clean(n.Kind), by)
}

func newDoneCmd(d Deps) *cobra.Command {
	var o doneOptions
	cmd := &cobra.Command{
		Use:   "done [SESSION]",
		Short: "Mark a session done and stop its agent, keeping its branch",
		Long: `Mark a session done, stop its agent, and delete its session token. The
worktree and the branch stay.

zt done refuses, and changes nothing, while the session's worktree or
sandbox holds work that no commit holds: modified, staged or untracked
files that .gitignore does not ignore. It lists them, and exits 3.

Once the agent in a sandbox has exited, nothing can commit that work.
--discard then drops it with the sandbox, after zt brings the branch's
commits home. zt lists the files and asks first; --yes skips the question.
With no terminal, pass --yes. --discard never drops work in a local
worktree or in a sandbox whose agent still runs.

For an openshell session, zt first brings the sandbox's branch home: it
bundles the branch in the sandbox, downloads the bundle and fast-forwards
the host branch to it. Then it deletes the sandbox. When the branch cannot
come home, zt keeps the sandbox and the session, so you can rerun zt done.

zt done pushes nothing unless you ask. With --push, it then pushes the
branch to the remote (origin unless --remote names another) with your own
git and its credentials, setting the branch's upstream. It never forces a
push. With --pr, it also opens a pull request into the branch the session
started from, or the default branch, through the forge that serves the
remote. On GitHub that is your gh login, or else GH_TOKEN or GITHUB_TOKEN
with the REST API; the token goes to GitHub and never to the coordinator.
The pull request's body is the session's report from the coordinator: its
plan, decisions, questions and answers, overlaps, and a risk label. When the
coordinator cannot give the report, the body names only the session.
--pr opens pull requests on github.com only. Support for GitHub Enterprise
Server waits for a user to ask for it. When a push or the pull request
fails after the session is done, rerun zt done with the same flags and the
session ID.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			o.push = o.push || o.pr
			if cmd.Flags().Changed("remote") && !o.push {
				return errors.New("--remote names where --push or --pr pushes; give one of them")
			}
			if o.remote == "" || strings.HasPrefix(o.remote, "-") {
				return fmt.Errorf("--remote %q is not the name of a git remote", o.remote)
			}
			if o.yes && !o.discard {
				return errors.New("--yes answers the question of --discard; give --discard too")
			}
			if o.discard && !o.yes && !d.IsTTY() {
				return decisionNeeded("zt done --discard asks before it drops files; rerun with --yes (zt asks only on a terminal)")
			}
			return d.done(cmd.Context(), optionalArg(args), o)
		},
	}
	cmd.Flags().BoolVar(&o.push, "push", false, "push the branch to the remote once the session is done")
	cmd.Flags().StringVar(&o.remote, "remote", "origin", "the git remote that --push pushes to")
	cmd.Flags().BoolVar(&o.pr, "pr", false, "push, then open a pull request on github.com (implies --push)")
	cmd.Flags().BoolVar(&o.discard, "discard", false, "drop the uncommitted work of a sandbox whose agent has exited")
	cmd.Flags().BoolVar(&o.yes, "yes", false, "discard without asking")
	return cmd
}

func (d Deps) done(ctx context.Context, arg string, o doneOptions) error {
	c, err := d.connect()
	if err != nil {
		return err
	}
	store, err := local.NewStore(d.Getenv)
	if err != nil {
		return err
	}
	recs, err := store.List()
	if err != nil {
		return err
	}
	rec, err := pickRecord(recs, arg, live, "done")
	if err != nil {
		return err
	}
	id := short(rec.SessionID)
	// A session that is already done has only its push left, which an
	// earlier zt done --push could not finish.
	ended := rec.State == local.StateDone
	var l launcher.Launcher
	var drop []launcher.Change
	if !ended {
		if l, err = d.launcherFor(rec.Launcher); err != nil {
			return err
		}
		if drop, err = refuseUncommitted(ctx, l, rec, o.discard); err != nil {
			return err
		}
	}
	var remoteURL string
	if o.push {
		if remoteURL, err = pushURL(ctx, rec.Launcher.Worktree, o.remote); err != nil {
			return fmt.Errorf("session %s: zt done changed nothing: %w", id, err)
		}
	}
	if len(drop) > 0 {
		fmt.Fprintf(d.Stderr, "Sandbox %s holds work that no commit holds, and its agent has exited:\n", rec.Launcher.Name)
		writeChanges(d.Stderr, drop)
		if !o.yes && !d.agree(fmt.Sprintf("Drop these files, bring branch %s home, and end session %s?", rec.Launcher.Branch, id)) {
			fmt.Fprintln(d.Stderr, "Nothing changed.")
			return nil
		}
	}
	w := d.Stdout
	if ended {
		fmt.Fprintf(w, "Session %s was already done.\n", id)
	} else if err := d.end(ctx, c, store, l, rec); err != nil {
		return err
	}
	if len(drop) > 0 {
		fmt.Fprintln(w, "zt dropped the uncommitted work with the sandbox.")
	}
	fmt.Fprintln(w, "zt kept the branch and the worktree:")
	fmt.Fprintf(w, "  branch    %s\n  worktree  %s\n", rec.Launcher.Branch, rec.Launcher.Worktree)
	if !o.push {
		fmt.Fprintf(w, "zt pushed nothing. zt done --push %s pushes the branch to origin, and --pr also opens a pull request.\n", id)
		return nil
	}
	return d.publish(ctx, c.api, rec, o, remoteURL)
}

// end marks the session done on the coordinator, stops its agent, deletes
// its token and records it done here.
func (d Deps) end(ctx context.Context, c connection, store local.Store, l launcher.Launcher, rec local.Record) error {
	id := short(rec.SessionID)
	_, err := c.api.SetSessionStatus(ctx, rec.SessionID, client.SessionDone)
	switch {
	case client.HasStatus(err, http.StatusConflict):
		fmt.Fprintf(d.Stderr, "The coordinator had already ended session %s (%v); cleaning up here.\n", id, err)
	case err != nil:
		return fmt.Errorf("mark session %s done: %w", id, err)
	}
	if err := l.Stop(ctx, rec.Launcher); err != nil {
		return fmt.Errorf("session %s is done, but stopping its agent failed; rerun zt done %s: %w", id, id, err)
	}
	if err := store.RemoveSessionFiles(rec.SessionID); err != nil {
		return fmt.Errorf("delete the token and state files of session %s: %w", id, err)
	}
	now := d.Now().UTC()
	rec.State, rec.EndedAt = local.StateDone, &now
	if err := store.Save(rec); err != nil {
		return err
	}
	fmt.Fprintf(d.Stdout, "Session %s is done and its agent is stopped.\n", id)
	if sandboxed(l) {
		fmt.Fprintf(d.Stdout, "zt brought the branch home from sandbox %s and deleted the sandbox.\n", rec.Launcher.Name)
	}
	return nil
}

// writeUsage prints a session's context budget and up to shown of the
// items it received, newest first.
func writeUsage(w io.Writer, u client.ContextUsage, shown int) {
	n := len(u.Items)
	served := fmt.Sprintf("%d items", n)
	if u.UnlistedServes > 0 {
		served = fmt.Sprintf("%d items and %d more serves not listed", n, u.UnlistedServes)
	}
	fmt.Fprintf(w, "    context: %d of %d bytes used, %s\n", u.UsedBytes, u.LimitBytes, served)
	if u.LimitBytes > 0 && u.UsedBytes >= u.LimitBytes {
		fmt.Fprintln(w, "    context budget spent; a lead raises it with zt context budget set")
	}
	for i, it := range u.Items {
		if i == shown {
			fmt.Fprintf(w, "      and %d more; zt status SESSION lists them all\n", n-shown)
			break
		}
		title := truncate(it.Title, 60)
		if title == "" {
			title = "(not in the project)"
		}
		fmt.Fprintf(w, "      %-8s %s  %6d B  %s\n", client.Clean(it.Kind), short(it.ID), it.Bytes, title)
	}
}
