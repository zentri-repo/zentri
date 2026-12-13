// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"zentri.dev/zentri/cli/internal/client"
	"zentri.dev/zentri/cli/internal/local"
)

const (
	// projectFile is what a repository may commit so that zt join needs no
	// flags. It is untrusted: it only fills in what the question shows.
	projectFile    = "zentri/project.json"
	maxProjectFile = 4 << 10

	// The server picks how often to poll and for how long, within these.
	minJoinPoll = time.Second
	maxJoinPoll = time.Minute
	maxJoinWait = 30 * time.Minute
)

// joinProject mirrors the project names the coordinator accepts.
var joinProject = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

func newJoinCmd(d Deps) *cobra.Command {
	var server, project string
	cmd := &cobra.Command{
		Use:   "join",
		Short: "Join a project: approve this computer in your browser",
		Long: `Connect this computer to a project on your team's coordinator.

Run it inside the project's repository. zt join reads the server and the
project from zentri/project.json when the repository has that file:

  {"server": "https://zentri.example.com", "project": "web"}

Without it, pass --server and --project. A flag also wins over the file.

zt join shows the server and the project and asks before it contacts them,
because anyone who can write to a repository can change that file. Answer yes
only for a server your team told you about.

Then it opens a page in your browser and prints a link and a short code. Sign
in on the page, check that it shows the same code, and authorize. Over SSH, or
when no browser opens, open the link on any device and type the code. The code
lasts 10 minutes and works once.

The server must use https. Plain http is allowed only on loopback. zt keeps
one login, so joining another server replaces it, and the question says so.
The token is stored the way zt login stores it, and is never printed.`,
		Example: "  zt join\n  zt join --server https://zentri.example.com --project web",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return d.join(cmd.Context(), server, project)
		},
	}
	f := cmd.Flags()
	f.StringVar(&server, "server", "", "coordinator URL, such as https://zentri.example.com (default from zentri/project.json)")
	f.StringVar(&project, "project", "", "project name (default from zentri/project.json)")
	return cmd
}

func (d Deps) join(ctx context.Context, server, project string) error {
	if !d.IsTTY() {
		return errors.New("zt join asks before it connects, so it needs a terminal; in a script, use zt login with an invite")
	}
	server, project, from, err := d.joinTarget(server, project)
	if err != nil {
		return err
	}
	path, err := local.ConfigPath(d.Getenv)
	if err != nil {
		return err
	}
	tokens, err := d.tokens()
	if err != nil {
		return err
	}
	// Stop before anyone approves if the token would have nowhere to go.
	if err := tokens.Ready(); err != nil {
		return err
	}
	prev, _ := local.ReadConfig(path)

	w := d.Stderr // Where the question goes, so a redirect cannot hide what it is about.
	fmt.Fprintf(w, "Server:  %s\nProject: %s\n", server, project)
	if from != "" {
		fmt.Fprintf(w, "From:    %s\n", client.Clean(from))
	}
	fmt.Fprintln(w)
	switch prev.Server {
	case server:
		fmt.Fprintf(w, "You are logged in to this server as @%s. Joining replaces that login.\n", client.Clean(prev.Handle))
	case "":
		fmt.Fprintln(w, "This computer has no login for this server. Continue only if your team gave you this address.")
	default:
		fmt.Fprintln(w, "This computer has no login for this server. Continue only if your team gave you this address.")
		fmt.Fprintf(w, "zt keeps one login, so joining replaces your login to %s.\n", client.Clean(prev.Server))
	}
	if !d.agree("Join this project?") {
		return errors.New("stopped; nothing was sent or changed")
	}

	// No token goes to a server that a file may have named.
	anon, err := client.New(server, "")
	if err != nil {
		return err
	}
	red, err := d.authorizeJoin(ctx, anon, server, project)
	if err != nil {
		return err
	}
	l, err := d.saveLogin(ctx, loginTarget{server: server, project: project, path: path, tokens: tokens, prev: prev}, red)
	if err != nil {
		return err
	}
	fmt.Fprintf(d.Stdout, "Saved your token to %s.\n", tokenPlace(l.saved, path))
	d.keychainNote(l.saved)
	d.welcome(ctx, l)
	return nil
}

// joinTarget returns the server and the project to join, and the file that
// named either one. A flag wins over the file.
func (d Deps) joinTarget(server, project string) (string, string, string, error) {
	from := ""
	if server == "" || project == "" {
		dir, err := d.Getwd()
		if err != nil {
			return "", "", "", err
		}
		f, path, err := readProjectFile(dir)
		if err != nil {
			return "", "", "", err
		}
		if path == "" {
			return "", "", "", fmt.Errorf("this repository has no %s, so pass --server URL and --project NAME", projectFile)
		}
		from = path
		if server == "" {
			server = f.Server
		}
		if project == "" {
			project = f.Project
		}
		if server == "" || project == "" {
			return "", "", "", fmt.Errorf("%s must hold both \"server\" and \"project\"; add the missing one or pass it as a flag", client.Clean(path))
		}
	}
	server, err := client.CheckServer(server)
	if err != nil {
		return "", "", "", err
	}
	if !client.SecureForJoin(server) {
		return "", "", "", fmt.Errorf("server URL %q: %w", server, client.ErrInsecureServer)
	}
	if !joinProject.MatchString(project) {
		return "", "", "", fmt.Errorf("project %q is not a project name: use lowercase letters, digits and dashes", project)
	}
	return server, project, from, nil
}

type projectConfig struct {
	Server  string `json:"server"`
	Project string `json:"project"`
}

// readProjectFile reads projectFile from dir or, inside a git repository,
// from the nearest folder above it up to the top of the repository. It
// returns an empty path when there is none.
func readProjectFile(dir string) (projectConfig, string, error) {
	var out projectConfig
	dirs := []string{dir}
	for at := dir; ; at = filepath.Dir(at) {
		if at != dir {
			dirs = append(dirs, at)
		}
		if _, err := os.Lstat(filepath.Join(at, ".git")); err == nil {
			break
		}
		if filepath.Dir(at) == at {
			dirs = dirs[:1] // Not in a repository.
			break
		}
	}
	for _, at := range dirs {
		path := filepath.Join(at, filepath.FromSlash(projectFile))
		fi, err := os.Stat(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return out, "", err
		}
		if !fi.Mode().IsRegular() || fi.Size() > maxProjectFile {
			return out, "", fmt.Errorf("%s must be a regular file of at most %d bytes", client.Clean(path), maxProjectFile)
		}
		b, err := os.ReadFile(path) //nolint:gosec // G304: a fixed name in the folder the person is in.
		if err != nil {
			return out, "", err
		}
		if err := json.Unmarshal(b, &out); err != nil {
			return out, "", fmt.Errorf("%s is not valid JSON with \"server\" and \"project\"", client.Clean(path))
		}
		return out, path, nil
	}
	return out, "", nil
}

// authorizeJoin opens a join request, shows the person where to approve it,
// and waits for the answer.
func (d Deps) authorizeJoin(ctx context.Context, anon *client.Client, server, project string) (client.Redeemed, error) {
	host, err := d.Hostname()
	if err != nil || host == "" {
		host = "unknown"
	}
	started, err := anon.StartJoin(ctx, client.JoinStart{Project: project, Computer: host, System: runtime.GOOS + "/" + runtime.GOARCH})
	if client.HasStatus(err, http.StatusNotFound) {
		return client.Redeemed{}, fmt.Errorf("%s does not support zt join; it may run an older Zentri, so ask for an invite and use zt login", server)
	}
	if err != nil {
		return client.Redeemed{}, fmt.Errorf("start joining: %w", err)
	}
	// Only the path comes from the server, so the link cannot leave it.
	page := "/connect"
	if strings.HasPrefix(started.Path, "/") {
		page = (&url.URL{Path: started.Path}).EscapedPath()
	}
	link, code := server+page, truncate(started.UserCode, 20)

	fmt.Fprintf(d.Stdout, "\nOpen %s\nand enter the code %s\n\n", link, code)
	if argv := browserCommand(runtime.GOOS, d.Getenv, link+"?code="+url.QueryEscape(code)); argv != nil {
		if err := d.Spawn(argv); err == nil {
			fmt.Fprintln(d.Stdout, "The page should open in your browser. Check that it shows the same code.")
		}
	}
	wait := min(time.Duration(started.ExpiresIn)*time.Second, maxJoinWait)
	fmt.Fprintf(d.Stdout, "Waiting for you to authorize. The code lasts %s.\n", span(wait))
	return d.awaitJoin(ctx, anon, started, wait)
}

func (d Deps) awaitJoin(ctx context.Context, anon *client.Client, started client.JoinStarted, wait time.Duration) (client.Redeemed, error) {
	interval := pollInterval(started.Interval)
	for end := d.Now().Add(wait); d.Now().Before(end); {
		if err := d.Sleep(ctx, interval); err != nil {
			return client.Redeemed{}, errors.New("stopped waiting; this computer has not joined")
		}
		poll, err := anon.PollJoin(ctx, started.DeviceCode)
		if err != nil {
			after, ok := client.Retryable(err)
			if !ok {
				return client.Redeemed{}, fmt.Errorf("wait for approval: %w", err)
			}
			// Back off, as RFC 8628 section 3.5 asks, but keep waiting.
			interval = min(max(interval*2, after), maxJoinPoll)
			continue
		}
		switch poll.Status {
		case client.JoinApproved:
			return *poll.Redeemed, nil
		case client.JoinDenied:
			return client.Redeemed{}, errors.New("the request was canceled in the browser; this computer has not joined")
		case client.JoinPending, client.JoinSlowDown:
			interval = pollInterval(poll.Interval)
		case client.JoinExpired:
			return client.Redeemed{}, errJoinExpired
		default:
			return client.Redeemed{}, fmt.Errorf("wait for approval: unknown status %q", client.Clean(poll.Status))
		}
	}
	return client.Redeemed{}, errJoinExpired
}

var errJoinExpired = errors.New("the code is not valid any more; run zt join again to get a new one")

func pollInterval(seconds int) time.Duration {
	return min(max(time.Duration(seconds)*time.Second, minJoinPoll), maxJoinPoll)
}

// browserCommand returns the command that opens link in a browser, or nil
// when this session has none: over SSH the browser is on another computer,
// and Linux without a display has no window to open.
func browserCommand(goos string, getenv func(string) string, link string) []string {
	if getenv("SSH_CONNECTION") != "" || getenv("SSH_TTY") != "" {
		return nil
	}
	switch goos {
	case "darwin":
		return []string{"open", link}
	case "windows":
		return []string{"rundll32", "url.dll,FileProtocolHandler", link}
	}
	if getenv("DISPLAY") == "" && getenv("WAYLAND_DISPLAY") == "" {
		return nil
	}
	return []string{"xdg-open", link}
}

// spawn starts a program without a shell and does not wait for it: a browser
// may run for as long as its window is open.
func spawn(argv []string) error {
	cmd := exec.Command(argv[0], argv[1:]...) //nolint:gosec,noctx // G204: a fixed program, no shell. It outlives zt.
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// sleep waits for t or until ctx ends.
func sleep(ctx context.Context, t time.Duration) error {
	timer := time.NewTimer(t)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// welcome greets someone who just joined, with what is happening in the
// project and what to do next. The computer is connected by now, so a failure
// to read the project is a note, not an error.
func (d Deps) welcome(ctx context.Context, l savedLogin) {
	w := d.Stdout
	fmt.Fprintf(w, "\nApproved. This computer is connected.\n\n")
	fmt.Fprintf(w, "Welcome to %s, %s.\n", client.Clean(l.cfg.Project), client.Clean(l.me.Handle))
	host := l.cfg.Server
	if u, err := url.Parse(host); err == nil {
		host = u.Host
	}
	fmt.Fprintf(w, "%s on %s\n\n", client.Clean(l.me.Role), client.Clean(host))
	if l.project.ID != "" {
		lines, err := d.projectNow(ctx, l.api, l.project.ID)
		if err != nil {
			fmt.Fprintf(d.Stderr, "note: could not read what is happening in the project: %v\n", err)
		} else {
			fmt.Fprintf(w, "Right now\n")
			for _, line := range lines {
				fmt.Fprintf(w, "  %s\n", line)
			}
			fmt.Fprintln(w)
		}
	}
	fmt.Fprintln(w, "What next")
	writeNext(w, [][2]string{
		{`zt start "your task"`, "Start an agent on a task"},
		{"zt ls", "See who is working on what"},
		{"zt questions", "Answer what agents are asking"},
	})
}

func writeNext(w io.Writer, rows [][2]string) {
	for _, r := range rows {
		fmt.Fprintf(w, "  %-22s %s\n", r[0], r[1])
	}
}

// projectNow says in a few lines what is happening in a project.
func (d Deps) projectNow(ctx context.Context, api *client.Client, projectID string) ([]string, error) {
	active, err := api.Intents(ctx, projectID, []string{client.IntentActive}, false)
	if err != nil {
		return nil, err
	}
	questions, err := api.Questions(ctx, projectID, client.QuestionQuery{Statuses: []string{client.QuestionOpen}, Limit: client.MaxQuestionList})
	if err != nil {
		return nil, err
	}
	decisions, err := api.Decisions(ctx, projectID, client.DecisionQuery{Statuses: []string{client.DecisionProposed}, Limit: client.MaxDecisionList})
	if err != nil {
		return nil, err
	}
	merged, err := api.Intents(ctx, projectID, []string{client.IntentMerged}, false)
	if err != nil {
		return nil, err
	}

	var who []string
	for _, in := range active {
		if h := truncate(in.UserHandle, 40); !slices.Contains(who, h) {
			who = append(who, h)
		}
	}
	slices.Sort(who)
	lines := []string{"No agents are working"}
	if n := len(active); n > 0 {
		lines[0] = fmt.Sprintf("%s working for %s", count(n, "agent"), nameList(who, 3))
	}
	waiting := len(questions) + len(decisions)
	most := ""
	if len(questions) == client.MaxQuestionList || len(decisions) == client.MaxDecisionList {
		most = "at least "
	}
	if waiting == 0 {
		lines = append(lines, "Nothing is waiting for a person")
	} else {
		lines = append(lines, most+count(waiting, "item")+" waiting for a person")
	}
	var last *client.Intent
	for i, in := range merged {
		if in.EndedAt != nil && (last == nil || in.EndedAt.After(*last.EndedAt)) {
			last = &merged[i]
		}
	}
	if last != nil {
		what := last.NormalizedText
		if last.Summary != nil && *last.Summary != "" {
			what = *last.Summary
		}
		lines = append(lines, fmt.Sprintf("Last merged: %s, %s ago", truncate(what, 60), span(d.Now().Sub(*last.EndedAt))))
	}
	return lines, nil
}

// count says "1 agent" or "3 agents".
func count(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// nameList joins names as "a, b and c", and cuts a list longer than most to
// "a, b, c and 4 others".
func nameList(names []string, most int) string {
	if extra := len(names) - most; extra > 0 {
		return strings.Join(names[:most], ", ") + " and " + count(extra, "other")
	}
	if n := len(names); n > 1 {
		return strings.Join(names[:n-1], ", ") + " and " + names[n-1]
	}
	return strings.Join(names, "")
}
