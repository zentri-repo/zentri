// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"zentri.dev/zentri/cli/internal/client"
	"zentri.dev/zentri/cli/internal/hook"
	"zentri.dev/zentri/cli/internal/stack"
)

func newDemoCmd(d Deps) *cobra.Command {
	var image string
	cmd := &cobra.Command{
		Use:   "demo",
		Short: "Watch Zentri stop a duplicate task and a file conflict",
		Long: `Play two engineers, ana and ben, against a real coordinator that runs in
Docker for the length of the demo. Ben asks for work that ana already started,
then his agent tries to edit a file that hers holds.

It needs Docker with Compose v2, and no agent, model, API key or login. It
does not touch your config or your projects, and it deletes everything it
made.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return d.demo(cmd.Context(), image)
		},
	}
	addImageFlag(cmd, &image)
	return cmd
}

func (d Deps) demo(ctx context.Context, image string) (err error) {
	s, err := d.stack("demo")
	if err != nil {
		return err
	}
	if err := s.Ready(ctx); err != nil {
		return err
	}
	// An earlier demo that was killed may have left its stack behind.
	if err := s.Delete(ctx); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "zentri-demo-")
	if err != nil {
		return err
	}
	defer func() {
		// Ctrl-C ends ctx, and the demo still cleans up.
		interrupted := ctx.Err() != nil
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		if interrupted {
			err = errors.New("the demo was interrupted and is deleted")
			// Docker may finish creating a container after the first delete has
			// listed what there is.
			err = errors.Join(err, s.Delete(ctx))
		}
		err = errors.Join(err, s.Delete(ctx), os.RemoveAll(tmp))
	}()

	image = serverImage(image)
	fmt.Fprintf(d.Stdout, "Starting a coordinator from %s. The first run downloads it.\n", image)
	if err := s.Write(ctx, image); err != nil {
		return err
	}
	if err := s.Up(ctx); err != nil {
		return err
	}
	return d.playDemo(ctx, s, tmp)
}

// demoTasks are ana's task, ben's copy of it, and ben's own task.
const (
	demoAna  = "DEMO-1: add a dark mode switch to the settings page"
	demoCopy = "DEMO-1: settings page needs a dark mode switch"
	demoBen  = "DEMO-2: let people change their email address"
	demoFile = "settings.html"
)

func (d Deps) playDemo(ctx context.Context, s stack.Stack, tmp string) error {
	url, err := s.URL()
	if err != nil {
		return err
	}
	logs, err := s.Logs(ctx)
	if err != nil {
		return err
	}
	ana, ben := d.demoPerson(tmp, "ana"), d.demoPerson(tmp, "ben")
	ana.Stdin = logs
	if err := ana.bootstrap(ctx, bootstrapOpts{server: url, handle: "ana", project: "demo"}); err != nil {
		return err
	}
	anaConn, err := ana.connect()
	if err != nil {
		return err
	}
	inv, _, _, err := invite(ctx, anaConn.api, "ben", "")
	if err != nil {
		return err
	}
	if err := ben.login(ctx, url, inv.Code, "", "demo"); err != nil {
		return err
	}
	benConn, err := ben.connect()
	if err != nil {
		return err
	}
	project, err := ana.project(ctx, anaConn, "demo")
	if err != nil {
		return err
	}

	fmt.Fprintf(d.Stdout, "\n1. Ana starts a task.\n\n   ana$ zt start %q\n", demoAna)
	anaTask, err := demoRegister(ctx, anaConn.api, project.ID, demoAna)
	if err != nil {
		return err
	}
	fmt.Fprintf(d.Stdout, "   Registered. Her agent starts in session %s.\n", short(anaTask.Session.ID))

	fmt.Fprintf(d.Stdout, "\n2. Ben does not know, and asks for the same thing.\n\n   ben$ zt start %q\n", demoCopy)
	dup, err := benConn.api.RegisterIntent(ctx, project.ID, client.RegisterInput{Prompt: demoCopy})
	if err != nil {
		return err
	}
	if dup.Registered || len(dup.Check.Candidates) == 0 {
		return errors.New("the coordinator did not match ben's task to ana's; please report this")
	}
	match := dup.Check.Candidates[0]
	fmt.Fprintf(d.Stdout, "   Stopped: %s of @%s's %q.\n   No second agent started. Ben may choose: %s.\n",
		client.Clean(dup.Check.Classification), client.Clean(match.UserHandle), client.Clean(match.Summary), client.Clean(strings.Join(dup.Check.Choices, ", ")))

	fmt.Fprintf(d.Stdout, "\n3. Ben takes other work.\n\n   ben$ zt start %q\n", demoBen)
	benTask, err := demoRegister(ctx, benConn.api, project.ID, demoBen)
	if err != nil {
		return err
	}
	fmt.Fprintf(d.Stdout, "   Registered. His agent starts in session %s.\n", short(benTask.Session.ID))

	fmt.Fprintf(d.Stdout, "\n4. Both agents want %s. Ana's is first.\n\n", demoFile)
	reason, err := ana.demoEdit(ctx, url, tmp, "ana", anaTask)
	if err != nil {
		return err
	}
	if reason != "" {
		return fmt.Errorf("the hook refused ana's edit: %s", client.Clean(reason))
	}
	fmt.Fprintf(d.Stdout, "   ana's agent edits %s: allowed, and the file is now hers.\n", demoFile)
	if reason, err = ben.demoEdit(ctx, url, tmp, "ben", benTask); err != nil {
		return err
	}
	if reason == "" {
		return errors.New("the hook allowed ben's edit of a file that ana holds; please report this")
	}
	fmt.Fprintf(d.Stdout, "   ben's agent edits %s: refused. His agent is told:\n\n", demoFile)
	for line := range strings.Lines(reason) {
		fmt.Fprintln(d.Stdout, strings.TrimRight("     "+client.Clean(strings.TrimSpace(line)), " "))
	}

	fmt.Fprint(d.Stdout, `
The coordinator and the edit hook were real. No agent ran: zt sent what the
two agents would have sent. Deleting the demo.

Try it with your own agent: zt quickstart
`)
	return nil
}

// demoPerson is zt as one of the two engineers: quiet, and with a config and
// token of their own under tmp.
func (d Deps) demoPerson(tmp, name string) Deps {
	env := map[string]string{
		"ZENTRI_CONFIG":      filepath.Join(tmp, name, "config.json"),
		"ZENTRI_TOKEN_STORE": "file",
	}
	d.Getenv = func(k string) string { return env[k] }
	d.Stdout, d.IsTTY = io.Discard, func() bool { return false }
	return d
}

func demoRegister(ctx context.Context, api *client.Client, projectID, prompt string) (client.IntentRegistered, error) {
	r, err := api.RegisterIntent(ctx, projectID, client.RegisterInput{Prompt: prompt})
	if err != nil {
		return r, err
	}
	if !r.Registered || r.Session == nil || r.Token == "" {
		return r, fmt.Errorf("the coordinator did not start %q", prompt)
	}
	return r, nil
}

// demoEdit runs the hook Claude Code runs before an edit, as the person's
// session, and returns why it refused, or "" when it allowed the edit.
func (d Deps) demoEdit(ctx context.Context, url, tmp, name string, task client.IntentRegistered) (string, error) {
	repo := filepath.Join(tmp, name, "repo")
	if err := os.MkdirAll(repo, 0o700); err != nil {
		return "", err
	}
	if _, err := runGit(ctx, repo, "init", "-q"); err != nil {
		return "", err
	}
	payload, err := json.Marshal(map[string]any{
		"session_id": "demo", "cwd": repo, "hook_event_name": "PreToolUse", "tool_name": "Edit",
		"tool_input": map[string]any{"file_path": filepath.Join(repo, demoFile), "old_string": "a", "new_string": "b"},
	})
	if err != nil {
		return "", err
	}
	env := map[string]string{
		"ZENTRI_SERVER": url, "ZENTRI_SESSION_ID": task.Session.ID, "ZENTRI_SESSION_TOKEN": task.Token, "ZENTRI_WORKTREE": repo,
	}
	var out, errOut bytes.Buffer
	d.Getenv = func(k string) string { return env[k] }
	d.Getwd = func() (string, error) { return repo, nil }
	d.Stdin, d.Stdout, d.Stderr = bytes.NewReader(payload), &out, &errOut
	if err := d.hook(ctx, hook.ClaudeCode, hook.PreEdit); err != nil {
		return "", fmt.Errorf("run the edit hook: %w", err)
	}
	if strings.TrimSpace(out.String()) == "" {
		return "", nil
	}
	var answer struct {
		Out struct {
			Decision string `json:"permissionDecision"`
			Reason   string `json:"permissionDecisionReason"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal(out.Bytes(), &answer); err != nil {
		return "", fmt.Errorf("read the edit hook's answer: %w", err)
	}
	if answer.Out.Decision != "deny" {
		return "", nil
	}
	return answer.Out.Reason, nil
}
