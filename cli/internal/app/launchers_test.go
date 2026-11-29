// SPDX-License-Identifier: Apache-2.0

package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"zentri.dev/zentri/cli/internal/local"
	"zentri.dev/zentri/pkg/launcher"
)

// configLauncher sets the launcher key of the config that login wrote.
func (h *harness) configLauncher(name string) {
	h.t.Helper()
	cfg, err := local.LoadConfig(h.env["ZENTRI_CONFIG"])
	if err != nil {
		h.t.Fatal(err)
	}
	cfg.Launcher = name
	if err := local.SaveConfig(h.env["ZENTRI_CONFIG"], cfg); err != nil {
		h.t.Fatal(err)
	}
}

// relaunch rewrites the record of session id as one that launcher name
// started, with workdir as its sandbox checkout.
func (h *harness) relaunch(id, name, workdir string) {
	h.t.Helper()
	recs, err := h.store().List()
	if err != nil {
		h.t.Fatal(err)
	}
	for _, r := range recs {
		if r.SessionID == id {
			r.Launcher.Launcher, r.Launcher.Workdir = name, workdir
			if err := h.store().Save(r); err != nil {
				h.t.Fatal(err)
			}
			return
		}
	}
	h.t.Fatalf("no record of session %s", id)
}

func TestStartPicksTheLauncherByFlagThenEnvironmentThenConfig(t *testing.T) {
	for _, tc := range []struct {
		name, flag, env, config string
		sandbox                 bool
	}{
		{name: "the default"},
		{name: "config", config: "openshell", sandbox: true},
		{name: "environment over config", env: "fake", config: "openshell"},
		{name: "environment", env: "openshell", sandbox: true},
		{name: "flag over environment", flag: "fake", env: "openshell"},
		{name: "flag over config", flag: "openshell", config: "fake", sandbox: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.login()
			h.serveNewTask()
			h.configLauncher(tc.config)
			if tc.env != "" {
				h.env["ZENTRI_LAUNCHER"] = tc.env
			}
			args := []string{"start", prompt}
			if tc.flag != "" {
				args = append(args, "--launcher", tc.flag)
			}
			if _, _, err := h.run(args...); err != nil {
				t.Fatal(err)
			}
			want, other := h.launch, h.shell.fakeLauncher
			if tc.sandbox {
				want, other = other, want
			}
			if len(want.specs) != 1 || len(other.specs) != 0 {
				t.Fatalf("the chosen launcher got %d launches and the other %d", len(want.specs), len(other.specs))
			}
			recs, err := h.store().List()
			if err != nil || len(recs) != 1 {
				t.Fatalf("records = %+v, %v", recs, err)
			}
			if got := recs[0].Launcher.Launcher; (got == launcher.OpenShellName) != tc.sandbox {
				t.Fatalf("the record names launcher %q", got)
			}
		})
	}
}

func TestStartRefusesAnUnknownLauncherBeforeRegistering(t *testing.T) {
	for _, tc := range []struct{ name, flag, env string }{
		{name: "flag", flag: "podman"},
		{name: "environment", env: "podman"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.login()
			h.serveNewTask()
			args := []string{"start", prompt}
			if tc.flag != "" {
				args = append(args, "--launcher", tc.flag)
			}
			if tc.env != "" {
				h.env["ZENTRI_LAUNCHER"] = tc.env
			}
			_, _, err := h.run(args...)
			if err == nil || !strings.Contains(err.Error(), `"podman"`) || !strings.Contains(err.Error(), "fake, openshell") {
				t.Fatalf("err = %v, want one naming podman and the launchers", err)
			}
			if n := h.api.count(); n != 0 {
				t.Fatalf("zt made %d requests before refusing", n)
			}
		})
	}
}

func TestStartInASandboxHandsOverTheTokenFileAndNoHostHelpers(t *testing.T) {
	for _, agent := range []string{"claude", "codex --full-auto", "/opt/bin/opencode", "zentri-stub-agent"} {
		t.Run(agent, func(t *testing.T) {
			h := newHarness(t)
			h.login()
			h.serveNewTask()
			// Codex on the host needs CODEX_HOME or HOME; in a sandbox it
			// needs neither.
			_, errOut, err := h.run("start", prompt, "--launcher", "openshell", "--agent", agent)
			if err != nil {
				t.Fatal(err)
			}
			if len(h.shell.specs) != 1 {
				t.Fatalf("the sandbox launcher got %d launches", len(h.shell.specs))
			}
			spec := h.shell.specs[0]
			if spec.TokenFile != h.store().TokenPath(sessionID) || h.shell.tokenAtLaunch != fakeSessionToken {
				t.Fatalf("TokenFile = %q, holding %q", spec.TokenFile, h.shell.tokenAtLaunch)
			}
			if spec.Sidecar != nil || spec.Prepare != nil {
				t.Fatalf("Sidecar = %q, Prepare set: %v", spec.Sidecar, spec.Prepare != nil)
			}
			if len(h.versions) != 0 {
				t.Fatalf("zt ran --version of %q on the host", h.versions)
			}
			if strings.Contains(errOut, fakeWarning) || strings.Contains(errOut, codexTrustNote) {
				t.Fatalf("stderr has a host-only note:\n%s", errOut)
			}
		})
	}
}

func TestStartInASandboxRefusesAnAgentWithoutAnImage(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.serveNewTask()
	_, _, err := h.run("start", prompt, "--launcher", "openshell", "--agent", "aider --yes")
	if !errors.Is(err, launcher.ErrInvalidSpec) || !strings.Contains(err.Error(), "aider") {
		t.Fatalf("err = %v, want ErrInvalidSpec naming aider", err)
	}
	if n := h.api.count(); n != 0 {
		t.Fatalf("zt made %d requests before refusing", n)
	}
}

func TestAttachAndDoneUseTheLauncherThatStartedTheSession(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.serveNewTask()
	if _, _, err := h.run("start", prompt, "--launcher", "openshell"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.run("attach"); err != nil {
		t.Fatal(err)
	}
	if len(h.shell.attached) != 1 || len(h.launch.attached) != 0 {
		t.Fatalf("attached: sandbox %+v, default %+v", h.shell.attached, h.launch.attached)
	}
	out, _, err := h.run("done")
	if err != nil {
		t.Fatal(err)
	}
	if len(h.shell.stopped) != 1 || len(h.launch.stopped) != 0 {
		t.Fatalf("stopped: sandbox %+v, default %+v", h.shell.stopped, h.launch.stopped)
	}
	if !strings.Contains(out, "brought the branch home from sandbox zentri-0000bb01") {
		t.Fatalf("done output does not say the branch came home:\n%s", out)
	}
}

func TestASessionOfAnUnknownLauncherIsLeftAlone(t *testing.T) {
	h := newHarness(t)
	h.login()
	wt := h.uploadSession(sessionID, local.StateLive)
	h.relaunch(sessionID, "podman", "")
	for _, args := range [][]string{{"done"}, {"upload", source(t, "a.txt", "a")}} {
		_, _, err := h.run(args...)
		if err == nil || !strings.Contains(err.Error(), `launcher "podman"`) {
			t.Fatalf("zt %s err = %v, want one naming the launcher", args[0], err)
		}
	}
	if _, _, err := h.run("attach"); err == nil {
		t.Fatal("zt attach attached to a session no launcher here knows")
	}
	if n := h.api.count(); n != 0 {
		t.Fatalf("zt made %d requests", n)
	}
	if got := entries(t, wt); got != nil {
		t.Fatalf("uploads holds %q", got)
	}
}

func TestUploadIntoASandboxGoesThroughItsLauncher(t *testing.T) {
	h := newHarness(t)
	wt := h.uploadSession(sessionID, local.StateLive)
	h.relaunch(sessionID, launcher.OpenShellName, "/sandbox/repo")
	src := source(t, "mockup.png", "PNG bytes")

	out, _, err := h.run("upload", src)
	if err != nil {
		t.Fatal(err)
	}
	if out != "/sandbox/repo/.zentri/uploads/mockup.png\n" {
		t.Fatalf("stdout = %q", out)
	}
	if h.shell.uploads["mockup.png"] != "PNG bytes" || len(h.shell.uploads) != 1 {
		t.Fatalf("uploads = %q", h.shell.uploads)
	}
	for p, m := range h.shell.staged {
		if p == src || !m.IsRegular() || m.Perm() != 0o600 || filepath.Base(p) != "mockup.png" {
			t.Fatalf("Upload got %s with mode %v, want a private copy", p, m)
		}
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("zt left the staged copy %s: %v", p, err)
		}
	}
	if got := entries(t, wt); got != nil {
		t.Fatalf("the host worktree got %q", got)
	}

	h.shell.uploadErr = errors.New("gateway down")
	if _, _, err := h.run("upload", src); err == nil || !strings.Contains(err.Error(), "gateway down") {
		t.Fatalf("err = %v, want the launcher's", err)
	}
	if _, _, err := h.run("upload", filepath.Dir(src)); err == nil {
		t.Fatal("zt uploaded a directory into the sandbox")
	}
}
