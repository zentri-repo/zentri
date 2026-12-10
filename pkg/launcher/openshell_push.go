// SPDX-License-Identifier: Apache-2.0

package launcher

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"zentri.dev/zentri/sandbox/openshell/policies"
)

// The push sandbox of a factory runner (ADR-0019, section 3.4).
const (
	// SandboxPushStatus is where `zentri sandbox push` leaves its result.
	SandboxPushStatus = SandboxRoot + "/.zentri-push.status"
	// PushOK is the status of a push that landed.
	PushOK = "pushed"
	// pushSuffix ends the push sandbox's name, after the session's. The
	// name must fit MaxSandboxName.
	pushSuffix = "-p"
	// maxPushStatus bounds the status file.
	maxPushStatus = 4 << 10
)

// PushName is the name of the push sandbox for the session sandbox name.
func PushName(name string) string { return name + pushSuffix }

// PushSpec says how Push pushes a session's branch.
type PushSpec struct {
	SessionID string
	// Kit names the image to run git in, such as claude-code: any kit's
	// image holds zentri and git.
	Kit string
	// Provider is the git provider on the gateway. OpenShell puts its
	// credential into the push and nowhere else.
	Provider string
	// Wait bounds the push; zero means 10 minutes. Poll is how often Push
	// looks at the sandbox; zero means 2 seconds.
	Wait, Poll time.Duration
}

// Push pushes the session's branch, as h's worktree on the host holds it
// after Stop, to the worktree's origin. It runs git in a sandbox of its
// own, with the git provider attached and a policy that allows only a push
// to origin: the agent's sandbox never holds the git credential, and the
// agent never picks what is pushed. Only refs/heads/<h.Branch> goes, and
// only when it is the session's branch. Push always deletes its sandbox.
func (o *OpenShell) Push(ctx context.Context, h Handle, p PushSpec) error {
	if err := checkOpenShellHandle(h); err != nil {
		return err
	}
	switch {
	case !IsSessionBranch(h.Branch, p.SessionID):
		return fmt.Errorf("%w: branch %s is not session %s's", ErrInvalidSpec, h.Branch, p.SessionID)
	case !providerPattern.MatchString(p.Provider):
		return fmt.Errorf("%w: git provider %q must match %s", ErrInvalidSpec, p.Provider, providerPattern)
	case !slices.Contains(policies.Agents(), p.Kit):
		return fmt.Errorf("%w: no sandbox kit %q", ErrInvalidSpec, p.Kit)
	}
	remote, g, err := o.pushRemote(ctx, h.Worktree)
	if err != nil {
		return err
	}
	policy, err := policies.RenderPush(g)
	if err != nil {
		return fmt.Errorf("launcher: push policy: %w", err)
	}
	if err := o.checkVersion(ctx); err != nil {
		return err
	}
	name := PushName(h.Name)
	if _, found, err := o.phase(ctx, name); err != nil {
		return err
	} else if found {
		return fmt.Errorf("launcher: sandbox %s already exists", name)
	}

	stage, err := os.MkdirTemp("", "zentri-push-")
	if err != nil {
		return fmt.Errorf("launcher: %w", err)
	}
	defer func() { _ = os.RemoveAll(stage) }()
	bundle := filepath.Join(stage, path.Base(SandboxRepoBundle))
	ready := filepath.Join(stage, path.Base(SandboxReady))
	policyFile := filepath.Join(stage, "policy.yaml")
	if _, err := gitIn(ctx, o.Git, h.Worktree, "bundle", "create", "--quiet", bundle, "refs/heads/"+h.Branch); err != nil {
		return fmt.Errorf("launcher: %w", err)
	}
	for f, b := range map[string][]byte{policyFile: policy, ready: nil} {
		if err := os.WriteFile(f, b, 0o600); err != nil {
			return fmt.Errorf("launcher: %w", err)
		}
	}
	if err := os.Chmod(bundle, 0o600); err != nil {
		return fmt.Errorf("launcher: %w", err)
	}

	args := []string{
		"sandbox", "create", "--name", name, "--from", o.Image(p.Kit), "--policy", policyFile,
		"--detach", "--no-tty", "--no-auto-providers", "--provider", p.Provider,
		"--env", "GIT_TERMINAL_PROMPT=0",
		"--", SandboxZentri, "sandbox", "push", "--session", p.SessionID, "--remote", remote,
	}
	// From here on the sandbox may exist, and it goes whatever happens.
	defer func() { _ = o.delete(context.WithoutCancel(ctx), name) }()
	if _, err := o.cli(ctx, args...); err != nil {
		return err
	}
	for _, u := range []struct{ src, dest string }{{bundle, SandboxRepoBundle}, {ready, SandboxReady}} {
		if err := o.upload(ctx, name, u.src, u.dest); err != nil {
			return err
		}
	}
	if err := o.waitExit(ctx, name, cmpDuration(p.Wait, 10*time.Minute), cmpDuration(p.Poll, 2*time.Second)); err != nil {
		return err
	}
	status, err := o.download(ctx, name, SandboxPushStatus, maxPushStatus)
	if err != nil {
		return fmt.Errorf("launcher: read the push's result: %w", err)
	}
	if s := strings.TrimSpace(string(status)); s != PushOK {
		line, _, _ := strings.Cut(s, "\n")
		return fmt.Errorf("launcher: push of %s failed: %s", h.Branch, printable(line, 300))
	}
	return nil
}

// pushRemote returns origin as the push sandbox pushes to it: an https
// URL with no user part, query or fragment, and its policy remote.
func (o *OpenShell) pushRemote(ctx context.Context, top string) (string, policies.GitRemote, error) {
	g := o.gitRemote(ctx, top)
	if g == nil {
		return "", policies.GitRemote{}, errors.New("launcher: the repository's origin is not an http or https URL, so the runner cannot push to it")
	}
	raw, err := gitIn(ctx, o.Git, top, "remote", "get-url", "origin")
	if err != nil {
		return "", policies.GitRemote{}, fmt.Errorf("launcher: %w", err)
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" {
		return "", policies.GitRemote{}, errors.New("launcher: the runner pushes only to an https origin")
	}
	clean := url.URL{Scheme: "https", Host: u.Host, Path: g.Path}
	return clean.String(), *g, nil
}

// waitExit waits until the sandbox has left its live phases.
func (o *OpenShell) waitExit(ctx context.Context, name string, wait, poll time.Duration) error {
	deadline := time.Now().Add(wait)
	for {
		phase, found, err := o.phase(ctx, name)
		if err != nil {
			return err
		}
		if !found {
			return fmt.Errorf("launcher: sandbox %s is gone before its result was read", name)
		}
		if !alivePhase(phase) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("launcher: sandbox %s still runs after %s", name, wait)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(poll):
		}
	}
}

func cmpDuration(d, def time.Duration) time.Duration {
	if d <= 0 {
		return def
	}
	return d
}

// printable keeps at most n runes of s that print, so text from a sandbox
// cannot move the cursor or fill a terminal.
func printable(s string, n int) string {
	var b strings.Builder
	for _, r := range s {
		if n == 0 {
			b.WriteString("…")
			break
		}
		if unicode.IsPrint(r) {
			b.WriteRune(r)
			n--
		}
	}
	return b.String()
}

// Discard removes the session's worktree and branch from the host, once
// Stop has ended the sandbox: after Push, or when the run left nothing.
func (o *OpenShell) Discard(ctx context.Context, h Handle) error {
	if err := checkOpenShellHandle(h); err != nil {
		return err
	}
	common, err := gitIn(ctx, o.Git, h.Worktree, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return fmt.Errorf("launcher: %w", err)
	}
	return removeWorktree(ctx, o.Git, strings.TrimSpace(common), h)
}
