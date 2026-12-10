// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"zentri.dev/zentri/cli/internal/sandbox"
	"zentri.dev/zentri/pkg/launcher"
)

const pushRemote = "https://git.example.com/acme/repo.git"

// pushRemoteRepo makes a bare repository that git reaches at pushRemote,
// through url.<path>.insteadOf.
func pushRemoteRepo(t *testing.T) string {
	t.Helper()
	remote := filepath.Join(t.TempDir(), "remote.git")
	runGitT(t, "init", "-q", "--bare", remote)
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "url."+remote+".insteadOf")
	t.Setenv("GITHUB_TOKEN", "openshell:resolve:env:test")
	t.Setenv("GIT_CONFIG_VALUE_0", pushRemote)
	return remote
}

func (e sandboxRunEnv) push(t *testing.T, remote string) (string, error) {
	t.Helper()
	var stderr bytes.Buffer
	d := Deps{Stderr: &stderr, Getenv: func(k string) string { return e.h.env[k] }, Sandbox: e.h.sandbox}
	err := d.sandboxPush(context.Background(), e.layout, sessionID, remote)
	return stderr.String(), err
}

func TestSandboxPushPushesTheSessionBranch(t *testing.T) {
	e := newSandboxRunEnv(t)
	remote := pushRemoteRepo(t)
	e.ready(t, "")
	if _, err := e.push(t, pushRemote); err != nil {
		t.Fatal(err)
	}
	if got := readT(t, e.layout.PushStatus); got != launcher.PushOK+"\n" {
		t.Fatalf("status = %q", got)
	}
	want := runGitT(t, "-C", e.src, "rev-parse", "refs/heads/"+sandboxBranch)
	if got := runGitT(t, "-C", remote, "for-each-ref", "--format=%(objectname) %(refname)"); got != want+" refs/heads/"+sandboxBranch {
		t.Fatalf("remote refs = %q, want only the session's branch at %s", got, want)
	}
}

func TestSandboxPushNeverForces(t *testing.T) {
	e := newSandboxRunEnv(t)
	remote := pushRemoteRepo(t)
	e.ready(t, "")
	// The remote's branch has a commit that the session's does not.
	other := filepath.Join(t.TempDir(), "other")
	runGitT(t, "clone", "-q", remote, other)
	runGitT(t, "-C", other, "-c", "user.name=T", "-c", "user.email=t@example.invalid", "commit", "-q", "--allow-empty", "-m", "theirs")
	runGitT(t, "-C", other, "push", "-q", "origin", "HEAD:refs/heads/"+sandboxBranch)
	before := runGitT(t, "-C", remote, "rev-parse", "refs/heads/"+sandboxBranch)

	_, err := e.push(t, pushRemote)
	if err == nil {
		t.Fatal("push replaced a branch that it does not contain")
	}
	if got := readT(t, e.layout.PushStatus); !strings.HasPrefix(got, "failed: ") {
		t.Fatalf("status = %q", got)
	}
	if after := runGitT(t, "-C", remote, "rev-parse", "refs/heads/"+sandboxBranch); after != before {
		t.Fatal("the remote's branch moved")
	}
}

func TestSandboxPushRefuses(t *testing.T) {
	cases := map[string]struct {
		remote string
		setup  func(t *testing.T, e *sandboxRunEnv)
		want   string
		status bool // whether it leaves a status
	}{
		"no marker":   {pushRemote, func(_ *testing.T, e *sandboxRunEnv) { e.h.sandbox = sandbox.Marker{} }, "not a Zentri sandbox", false},
		"credential":  {"https://bot:hunter2@git.example.com/acme/repo.git", nil, "plain https URL", false},
		"http":        {"http://git.example.com/acme/repo.git", nil, "plain https URL", false},
		"ssh":         {"git@github.com:acme/repo.git", nil, "plain https URL", false},
		"query":       {pushRemote + "?x=1", nil, "plain https URL", false},
		"no path":     {"https://git.example.com/", nil, "plain https URL", false},
		"option-like": {"--upload-pack=x", nil, "plain https URL", false},
		"never ready": {pushRemote, func(t *testing.T, e *sandboxRunEnv) {
			e.layout.ReadyWait = 20 * time.Millisecond
			mustRemove(t, e.layout.Ready)
		}, "did not appear", false},
		"other branch": {pushRemote, func(t *testing.T, e *sandboxRunEnv) {
			runGitT(t, "-C", e.src, "branch", "zentri/task-deadbeef")
			runGitT(t, "-C", e.src, "bundle", "create", "--quiet", e.layout.Bundle, "refs/heads/zentri/task-deadbeef")
		}, "is not session", true},
		"two branches": {pushRemote, func(t *testing.T, e *sandboxRunEnv) {
			runGitT(t, "-C", e.src, "bundle", "create", "--quiet", e.layout.Bundle, "refs/heads/"+sandboxBranch, "refs/heads/main")
		}, "has 2 refs", true},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			e := newSandboxRunEnv(t)
			remote := pushRemoteRepo(t)
			e.ready(t, "")
			if c.setup != nil {
				c.setup(t, &e)
			}
			_, err := e.push(t, c.remote)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want it to mention %q", err, c.want)
			}
			if strings.Contains(err.Error(), "hunter2") {
				t.Fatalf("err shows the credential: %v", err)
			}
			if refs := runGitT(t, "-C", remote, "for-each-ref"); refs != "" {
				t.Fatalf("the remote got %q", refs)
			}
			_, statErr := os.Stat(e.layout.PushStatus)
			if got := statErr == nil; got != c.status {
				t.Fatalf("status written = %v, want %v", got, c.status)
			}
		})
	}
}

func mustRemove(t *testing.T, p string) {
	t.Helper()
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
}

// The push answers a 401 with x-access-token and the provider's
// placeholder, and refuses to push when the provider gave none.
func TestSandboxPushCredential(t *testing.T) {
	for name, c := range map[string]struct {
		env  map[string]string
		want string
	}{
		"github": {map[string]string{"GITHUB_TOKEN": "openshell:resolve:env:a", "GH_TOKEN": "openshell:resolve:env:b"}, "openshell:resolve:env:a"},
		"gh":     {map[string]string{"GITHUB_TOKEN": "", "GH_TOKEN": "openshell:resolve:env:b"}, "openshell:resolve:env:b"},
	} {
		t.Run(name, func(t *testing.T) {
			for k, v := range c.env {
				t.Setenv(k, v)
			}
			cmd := exec.Command("git", append(slices.Clone(pushCredential), "credential", "fill")...)
			cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
			cmd.Stdin = strings.NewReader("protocol=https\nhost=github.com\npath=acme/repo.git\n\n")
			out, err := cmd.Output()
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(out), "username=x-access-token\npassword="+c.want+"\n") {
				t.Fatalf("credential fill = %q", out)
			}
		})
	}

	e := newSandboxRunEnv(t)
	remote := pushRemoteRepo(t)
	e.ready(t, "")
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("GH_TOKEN", "")
	if _, err := e.push(t, pushRemote); err == nil || !strings.Contains(err.Error(), "no GITHUB_TOKEN or GH_TOKEN") {
		t.Fatalf("push with no token = %v", err)
	}
	if got := runGitT(t, "-C", remote, "for-each-ref"); got != "" {
		t.Fatalf("the remote got %q", got)
	}
}
