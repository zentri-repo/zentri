// SPDX-License-Identifier: Apache-2.0

package launcher

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// pushEnv launches a fetch-only sandbox with an https origin, brings an
// agent commit home and returns the handle, ready for Push.
func pushEnv(t *testing.T) (osEnv, Handle, string) {
	t.Helper()
	e := setupOpenShell(t)
	gitT(t, e.repo, "remote", "add", "origin", "https://bot:hunter2@Git.Example.com:8443/acme/my-repo.git/")
	e.o.FetchOnly = true
	h := e.launch(t)
	p, err := os.ReadFile(filepath.Join(e.fake, "policy.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(p), "git-upload-pack") || strings.Contains(string(p), "git-receive-pack") {
		t.Fatalf("the agent's fetch-only policy:\n%s", p)
	}
	head := e.agentCommit(t, h, "agent.txt")
	if err := e.o.Stop(context.Background(), h); err != nil {
		t.Fatal(err)
	}
	return e, h, head
}

func pushSpec() PushSpec {
	return PushSpec{SessionID: sessionID, Kit: "stub", Provider: "github", Poll: time.Millisecond}
}

func TestOpenShellPush(t *testing.T) {
	e, h, head := pushEnv(t)
	if err := os.WriteFile(filepath.Join(e.fake, "push.status"), []byte(PushOK+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := len(e.calls(t))
	if err := e.o.Push(context.Background(), h, pushSpec()); err != nil {
		t.Fatal(err)
	}
	calls := e.calls(t)[before:]
	if got, want := subcommands(calls), []string{"version", "get", "create", "upload", "upload", "get", "download", "delete"}; !slices.Equal(got, want) {
		t.Fatalf("calls = %v, want %v", got, want)
	}
	name := PushName(h.Name)
	create := calls[2].Args
	policy := create[slices.Index(create, "--policy")+1]
	wantCreate := []string{
		"sandbox", "create", "--name", name, "--from", "zentri-agent-stub:dev", "--policy", policy,
		"--detach", "--no-tty", "--no-auto-providers", "--provider", "github",
		"--env", "GIT_TERMINAL_PROMPT=0",
		"--", "/usr/local/bin/zentri", "sandbox", "push", "--session", sessionID,
		"--remote", "https://Git.Example.com:8443/acme/my-repo.git",
	}
	if !slices.Equal(create, wantCreate) {
		t.Fatalf("create =\n%q\nwant\n%q", create, wantCreate)
	}
	var dests []string
	for _, c := range calls[3:5] {
		dests = append(dests, c.Args[5])
	}
	if want := []string{SandboxRepoBundle, SandboxReady}; !slices.Equal(dests, want) {
		t.Fatalf("uploads go to %q, want %q", dests, want)
	}
	heads := gitT(t, e.repo, "bundle", "list-heads", e.sandboxFile(SandboxRepoBundle))
	if heads != head+" refs/heads/"+h.Branch {
		t.Fatalf("push bundle heads = %q, want only %s at %s", heads, h.Branch, head)
	}
	if e.sandboxExists(name) {
		t.Fatal("Push kept its sandbox")
	}
	for _, c := range calls {
		for _, a := range slices.Concat(c.Args, c.Env) {
			if strings.Contains(a, "hunter2") {
				t.Fatalf("call %q carries the remote's credential", c.Args)
			}
		}
	}
	p, err := os.ReadFile(filepath.Join(e.fake, "policy.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`host: "git.example.com"`, "port: 8443", `path: "/acme/my-repo.git/git-receive-pack"`} {
		if !strings.Contains(string(p), want) {
			t.Errorf("push policy lacks %q:\n%s", want, p)
		}
	}
	if strings.Contains(string(p), "host.openshell.internal") || strings.Contains(string(p), "git-upload-pack") {
		t.Errorf("push policy reaches more than the push:\n%s", p)
	}
}

func TestOpenShellPushFails(t *testing.T) {
	for name, tc := range map[string]struct {
		status *string
		want   string
	}{
		"rejected":  {ptr("! [rejected] zentri/x (non-fast-forward)\x1b[2J\nmore"), "push of zentri/eng-7-fix-login-3e4f5a6b failed: ! [rejected] zentri/x (non-fast-forward)[2J"},
		"no result": {nil, "read the push's result"},
	} {
		t.Run(name, func(t *testing.T) {
			e, h, _ := pushEnv(t)
			if tc.status != nil {
				if err := os.WriteFile(filepath.Join(e.fake, "push.status"), []byte(*tc.status), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			err := e.o.Push(context.Background(), h, pushSpec())
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Push = %v, want %q", err, tc.want)
			}
			if strings.Contains(err.Error(), "\x1b") || strings.Contains(err.Error(), "more") {
				t.Fatalf("Push error carries the sandbox's raw output: %q", err)
			}
			if e.sandboxExists(PushName(h.Name)) {
				t.Fatal("Push kept its sandbox after a failure")
			}
		})
	}
}

func TestOpenShellPushRefuses(t *testing.T) {
	e, h, _ := pushEnv(t)
	for name, mut := range map[string]func(*Handle, *PushSpec){
		"other session":  func(_ *Handle, p *PushSpec) { p.SessionID = "0b6f3c1e-8d2a-4e5f-9a7b-1c2d3e4f0000" },
		"other branch":   func(h *Handle, _ *PushSpec) { h.Branch = "zentri/main-" + shortID + "x" },
		"bad provider":   func(_ *Handle, p *PushSpec) { p.Provider = "git hub" },
		"unknown kit":    func(_ *Handle, p *PushSpec) { p.Kit = "../stub" },
		"foreign handle": func(h *Handle, _ *PushSpec) { h.Launcher = "localdev" },
	} {
		t.Run(name, func(t *testing.T) {
			h, p := h, pushSpec()
			mut(&h, &p)
			before := len(e.calls(t))
			if err := e.o.Push(context.Background(), h, p); err == nil {
				t.Fatal("Push succeeded")
			}
			if n := len(e.calls(t)) - before; n != 0 {
				t.Fatalf("Push ran openshell %d times before refusing", n)
			}
		})
	}

	t.Run("ssh origin", func(t *testing.T) {
		gitT(t, e.repo, "remote", "set-url", "origin", "git@github.com:acme/my-repo.git")
		err := e.o.Push(context.Background(), h, pushSpec())
		if err == nil || !strings.Contains(err.Error(), "origin") {
			t.Fatalf("Push = %v", err)
		}
	})
	t.Run("taken name", func(t *testing.T) {
		gitT(t, e.repo, "remote", "set-url", "origin", "https://github.com/acme/my-repo.git")
		e.setPhase(t, PushName(h.Name), "Ready")
		err := e.o.Push(context.Background(), h, pushSpec())
		if err == nil || !strings.Contains(err.Error(), "already exists") {
			t.Fatalf("Push = %v", err)
		}
		if !e.sandboxExists(PushName(h.Name)) {
			t.Fatal("Push deleted a sandbox it did not create")
		}
	})
	t.Run("http origin", func(t *testing.T) {
		gitT(t, e.repo, "remote", "set-url", "origin", "http://git.example.com/acme/my-repo.git")
		err := e.o.Push(context.Background(), h, pushSpec())
		if err == nil || !strings.Contains(err.Error(), "https") {
			t.Fatalf("Push = %v", err)
		}
	})
}

func TestOpenShellPushTimesOut(t *testing.T) {
	e, h, _ := pushEnv(t)
	// The push sandbox never finishes.
	if err := os.WriteFile(filepath.Join(e.fake, "push.phase"), []byte("Ready"), 0o600); err != nil {
		t.Fatal(err)
	}
	p := pushSpec()
	p.Wait = 20 * time.Millisecond
	err := e.o.Push(context.Background(), h, p)
	if err == nil || !strings.Contains(err.Error(), "still runs") {
		t.Fatalf("Push = %v", err)
	}
	if e.sandboxExists(PushName(h.Name)) {
		t.Fatal("Push kept its sandbox after a timeout")
	}
}

func ptr[T any](v T) *T { return &v }

func TestOpenShellDiscard(t *testing.T) {
	e, h, _ := pushEnv(t)
	if err := e.o.Discard(context.Background(), h); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(h.Worktree); !os.IsNotExist(err) {
		t.Fatalf("worktree is still there: %v", err)
	}
	if got := gitT(t, e.repo, "branch", "--list", h.Branch); got != "" {
		t.Fatalf("branch is still there: %q", got)
	}
	h.Launcher = "localdev"
	if err := e.o.Discard(context.Background(), h); err == nil {
		t.Fatal("Discard took a foreign handle")
	}
}

// Every sandbox name a launcher makes fits OpenShell's limit, the session's
// and its push sandbox's.
func TestSandboxNamesFit(t *testing.T) {
	for _, id := range []string{sessionID, "01a261fb-6dcb-7df8-ac02-cde881fd0455", "ffffffff-ffff-ffff-ffff-ffffffffffff"} {
		for _, name := range []string{SessionName(id), PushName(SessionName(id))} {
			if len(name) > MaxSandboxName {
				t.Errorf("%s: %d bytes, over %d", name, len(name), MaxSandboxName)
			}
		}
	}
}
