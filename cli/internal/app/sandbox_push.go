// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"zentri.dev/zentri/pkg/launcher"
)

func newSandboxPushCmd(d Deps, l sandboxLayout) *cobra.Command {
	var sid, remote string
	cmd := &cobra.Command{
		Use:   "push --session ID --remote URL",
		Short: "Push a session's branch; the push sandbox's main process",
		Long: `Push a session's branch from a factory runner's push sandbox
(ADR-0019, section 3.4). The launcher uploads a bundle that holds the
session's branch and nothing else; this pushes that branch to the https
remote, never forcing, and leaves the result for the runner. The sandbox's
policy lets git reach the remote and nothing else, and the gateway's git
provider supplies the credential. It refuses to run outside a Zentri
sandbox.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return d.sandboxPush(cmd.Context(), l, sid, remote)
		},
	}
	cmd.Flags().StringVar(&sid, "session", "", "session ID")
	cmd.Flags().StringVar(&remote, "remote", "", "https URL of the repository to push to")
	_ = cmd.MarkFlagRequired("session")
	_ = cmd.MarkFlagRequired("remote")
	return cmd
}

// sandboxPush is `zentri sandbox push`. It writes l.PushStatus whenever it
// gets as far as the bundle: launcher.PushOK, or what went wrong.
func (d Deps) sandboxPush(ctx context.Context, l sandboxLayout, sid, remote string) error {
	switch ok, err := d.Sandbox.Detect(); {
	case err != nil:
		return fmt.Errorf("sandbox push: %w", err)
	case !ok:
		return errors.New("sandbox push: this is not a Zentri sandbox; a factory runner runs this command in one")
	}
	if !uuidPattern.MatchString(sid) {
		return fmt.Errorf("--session %q is not a session ID", sid)
	}
	if err := checkPushRemote(remote); err != nil {
		return err
	}
	if err := waitFile(ctx, l.Ready, l.ReadyWait, l.Poll); err != nil {
		return fmt.Errorf("sandbox push: the launcher's uploads: %w", err)
	}
	err := pushBundle(ctx, l, sid, remote)
	status := launcher.PushOK
	if err != nil {
		status = "failed: " + err.Error()
	}
	if werr := writeReplacing(l.PushStatus, []byte(status+"\n")); werr != nil {
		return errors.Join(err, fmt.Errorf("sandbox push: write the result: %w", werr))
	}
	if err != nil {
		return fmt.Errorf("sandbox push: %w", err)
	}
	fmt.Fprintln(d.Stderr, "zentri: pushed the session's branch.")
	return nil
}

// pushBundle pushes the bundle's one branch, the session's, to remote from
// a bare repository of its own: no hooks, config or other refs of anyone
// else's take part.
func pushBundle(ctx context.Context, l sandboxLayout, sid, remote string) error {
	branch, err := bundleBranch(ctx, l.Git, l.Bundle, sid)
	if err != nil {
		return err
	}
	bare, err := os.MkdirTemp("", "zentri-push-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(bare) }()
	ref := "refs/heads/" + branch
	if _, err := gitAt(ctx, l.Git, "", "init", "--quiet", "--bare", bare); err != nil {
		return err
	}
	if _, err := gitAt(ctx, l.Git, bare, "fetch", "--quiet", "--no-tags", "--", l.Bundle, ref+":"+ref); err != nil {
		return err
	}
	if _, err := gitAt(ctx, l.Git, bare, "push", "--quiet", "--no-verify", "--", remote, ref+":"+ref); err != nil {
		return err
	}
	return nil
}

// checkPushRemote accepts a plain https URL of a repository: no user part,
// which could carry a credential, no query and no fragment.
func checkPushRemote(remote string) error {
	u, err := url.Parse(remote)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		u.Opaque != "" || strings.Trim(u.Path, "/") == "" || strings.ContainsAny(remote, " \t\r\n") {
		return fmt.Errorf("sandbox push: --remote must be a plain https URL of a repository, not %q", redactURL(remote))
	}
	return nil
}

// redactURL drops a URL's user part, so an error never shows a credential.
func redactURL(s string) string {
	if u, err := url.Parse(s); err == nil && u.User != nil {
		u.User = nil
		return u.String()
	}
	if i := strings.LastIndex(s, "@"); i >= 0 {
		return "…" + s[i:]
	}
	return s
}
