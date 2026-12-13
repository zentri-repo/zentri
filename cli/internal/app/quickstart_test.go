// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"zentri.dev/zentri/cli/internal/local"
	"zentri.dev/zentri/pkg/version"
)

// fakeCompose is docker for one stack. Its up serves the harness's fake
// coordinator on the port in the stack's .env.
type fakeCompose struct {
	h     *harness
	srv   *http.Server
	calls []string
	upErr error
}

func (h *harness) serveCompose() *fakeCompose {
	f := &fakeCompose{h: h}
	h.api.handle("GET /readyz", reply(200, map[string]any{"status": "ready"}))
	h.docker = f.run
	h.t.Cleanup(f.down)
	return f
}

func (f *fakeCompose) down() {
	if f.srv != nil {
		_ = f.srv.Close()
		f.srv = nil
	}
}

func (f *fakeCompose) ran(command string) int {
	n := 0
	for _, c := range f.calls {
		if c == command {
			n++
		}
	}
	return n
}

var envPort = regexp.MustCompile(`(?m)^ZENTRI_PORT=(\d+)$`)

func (f *fakeCompose) run(_ context.Context, out io.Writer, args ...string) error {
	if args[0] == "volume" {
		return errors.New("no such volume")
	}
	if args[0] != "compose" || args[1] != "-p" {
		return nil
	}
	f.calls = append(f.calls, strings.Join(args[5:], " "))
	switch args[5] {
	case "up":
		if f.upErr != nil {
			return f.upErr
		}
		if f.srv != nil {
			return nil
		}
		env, err := os.ReadFile(filepath.Join(filepath.Dir(args[4]), ".env"))
		if err != nil {
			return err
		}
		l, err := net.Listen("tcp", "127.0.0.1:"+envPort.FindStringSubmatch(string(env))[1])
		if err != nil {
			return err
		}
		f.srv = &http.Server{Handler: f.h.api.srv.Config.Handler} //nolint:gosec // G112: a test server on loopback.
		go func(s *http.Server) { _ = s.Serve(l) }(f.srv)
	case "logs":
		_, _ = io.WriteString(out, "server-1  | "+fakeAdminToken+"\n")
	case "down":
		f.down()
	}
	return nil
}

func (h *harness) savedConfig() (local.Config, error) {
	return local.LoadConfig(h.env["ZENTRI_CONFIG"])
}

func TestQuickstartGoesFromNothingToAProject(t *testing.T) {
	h := newHarness(t)
	h.serveBootstrap()
	f := h.serveCompose()
	out, _, err := h.run("quickstart", "--handle", "alice")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(h.repo, "hello-world")
	for _, want := range []string{"Logged you in as @alice", "cd " + shellPath(dir), `zt start "HELLO-1: add a button`, "no sandbox", "You still need tmux", "You still need claude"} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
	cfg, err := h.savedConfig()
	if err != nil || !strings.HasPrefix(cfg.Server, "http://127.0.0.1:") || cfg.Project != "hello-world" {
		t.Fatalf("config = server %q, project %q, err %v", cfg.Server, cfg.Project, err)
	}
	log, err := exec.Command("git", "-C", dir, "log", "--format=%an <%ae> %s").Output()
	if err != nil || string(log) != "Zentri <noreply@zentri.dev> Start from the hello-world template\n" {
		t.Fatalf("git log = %q, %v", log, err)
	}

	// A second run keeps the login and the person's files.
	mine := filepath.Join(dir, "index.html")
	if err := os.WriteFile(mine, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.tools = map[string]fakeTool{"tmux": {out: "tmux 3.5a"}, "claude": {out: "2.1.332"}}
	out, _, err = h.run("quickstart")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "You are logged in as @alice") || strings.Contains(out, "You still need") {
		t.Errorf("second run:\n%s", out)
	}
	if b, _ := os.ReadFile(mine); string(b) != "mine" {
		t.Error("the second run changed the person's file")
	}
	if n := f.ran("logs --no-color server"); n != 1 {
		t.Errorf("zt read the bootstrap token %d times, want 1", n)
	}

	// Delete asks first, then removes the data and the login.
	if _, _, err := h.run("quickstart", "delete"); err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("delete without --yes: %v", err)
	}
	if n := f.ran("down -v --remove-orphans"); n != 0 {
		t.Fatal("delete without --yes deleted the data")
	}
	if _, _, err := h.run("quickstart", "delete", "--yes"); err != nil {
		t.Fatal(err)
	}
	if n := f.ran("down -v --remove-orphans"); n != 1 {
		t.Fatalf("down -v ran %d times, want 1", n)
	}
	if _, err := h.savedConfig(); !errors.Is(err, local.ErrNotLoggedIn) {
		t.Errorf("the login is still there: %v", err)
	}
	if _, err := os.Stat(mine); err != nil {
		t.Errorf("delete removed the project folder: %v", err)
	}
}

func TestQuickstartKeepsALoginToAnotherCoordinator(t *testing.T) {
	h := newHarness(t)
	h.login()
	f := h.serveCompose()
	_, _, err := h.run("quickstart")
	if err == nil || !strings.Contains(err.Error(), "ZENTRI_CONFIG") {
		t.Fatalf("err = %v", err)
	}
	if len(f.calls) != 0 {
		t.Fatalf("docker ran: %q", f.calls)
	}
	// Deleting a quickstart leaves the other login alone.
	if _, _, err := h.run("quickstart", "delete", "--yes"); err != nil {
		t.Fatal(err)
	}
	if cfg, err := h.savedConfig(); err != nil || cfg.Server != h.api.srv.URL {
		t.Fatalf("the other login is gone: %v", err)
	}
}

func TestQuickstartStop(t *testing.T) {
	h := newHarness(t)
	h.serveBootstrap()
	f := h.serveCompose()
	if out, _, err := h.run("quickstart", "stop"); err != nil || !strings.Contains(out, "no quickstart coordinator") {
		t.Fatalf("stop before start = %q, %v", out, err)
	}
	if _, _, err := h.run("quickstart", "--handle", "alice"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.run("quickstart", "stop"); err != nil {
		t.Fatal(err)
	}
	if f.ran("down") != 1 || f.ran("down -v --remove-orphans") != 0 {
		t.Fatalf("docker ran %q", f.calls)
	}
}

// A demo that fails, or that Ctrl-C ends, leaves nothing running.
func TestDemoCleansUpAfterAFailure(t *testing.T) {
	h := newHarness(t)
	f := h.serveCompose()
	f.upErr = errors.New("exit status 1")
	if _, _, err := h.run("demo"); err == nil || !strings.Contains(err.Error(), "start the coordinator") {
		t.Fatalf("err = %v", err)
	}
	if last := f.calls[len(f.calls)-1]; last != "down -v --remove-orphans" {
		t.Fatalf("the last docker call is %q", last)
	}
	if _, err := os.Stat(filepath.Join(h.env["XDG_STATE_HOME"], "zentri", "demo")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the demo left its files: %v", err)
	}
}

func TestServerImageMatchesTheRelease(t *testing.T) {
	old := version.Version
	t.Cleanup(func() { version.Version = old })
	for v, want := range map[string]string{
		"0.2.0":                     "ghcr.io/zentri-repo/zentri-server:0.2.0",
		"v0.2.0":                    "ghcr.io/zentri-repo/zentri-server:0.2.0",
		"0.3.0-rc.1":                "ghcr.io/zentri-repo/zentri-server:0.3.0-rc.1",
		"dev":                       "zentri-server:dev",
		"v0.1.2-62-g44829be":        "zentri-server:dev",
		"v0.1.2-62-g44829be-dirty":  "zentri-server:dev",
		"0.2.0-SNAPSHOT-44829beabc": "zentri-server:dev",
	} {
		version.Version = v
		if got := serverImage(""); got != want {
			t.Errorf("version %s uses %s, want %s", v, got, want)
		}
	}
	if got := serverImage("mine:1"); got != "mine:1" {
		t.Errorf("--image gave %s", got)
	}
}

func TestDefaultHandle(t *testing.T) {
	for user, want := range map[string]string{"ana": "ana", "Ana Díaz": "ana-d-az", "_svc": "svc", "": "me", "李": "me", strings.Repeat("a", 80): strings.Repeat("a", 63)} {
		d := Deps{Getenv: func(k string) string { return map[string]string{"USER": user}[k] }}
		if got := d.defaultHandle(); got != want {
			t.Errorf("user %q gives handle %q, want %q", user, got, want)
		}
	}
}

func TestNewListsTemplates(t *testing.T) {
	h := newHarness(t)
	out, _, err := h.run("new")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"hello-world", "node-api", "python-cli", "zt new hello-world"} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
}

func TestNewCreatesAProject(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.api.handle("POST /v1/projects", reply(201, map[string]any{"id": projectID, "name": "todo"}))
	out, _, err := h.run("new", "python-cli", "todo")
	if err != nil {
		t.Fatal(err)
	}
	if p := h.api.find("POST", "/v1/projects"); len(p) != 1 || p[0].Body["name"] != "todo" {
		t.Fatalf("POST /v1/projects = %+v", p)
	}
	if !strings.Contains(out, `zt start --project todo "TODO-1: add`) || !strings.Contains(out, `zt start --project todo "TODO-1: let`) {
		t.Errorf("stdout does not show the first task and its repeat:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(h.repo, "todo", "todo.py")); err != nil {
		t.Error(err)
	}
	if _, _, err := h.run("new", "node-api", "todo"); !errors.Is(err, errNotEmpty) {
		t.Fatalf("a second template in the same folder: %v", err)
	}
}

func TestNewInAnExistingProject(t *testing.T) {
	h := newHarness(t)
	h.login()
	if _, _, err := h.run("new", "hello-world", "Any Name", "--project", "api"); err != nil {
		t.Fatal(err)
	}
	if p := h.api.find("POST", "/v1/projects"); len(p) != 0 {
		t.Fatalf("--project added a project: %+v", p)
	}
	tasks, err := os.ReadFile(filepath.Join(h.repo, "Any Name", "TASKS.md"))
	if err != nil || !strings.Contains(string(tasks), "zt start --project api ") {
		t.Fatalf("TASKS.md = %q, %v", tasks, err)
	}
}

func TestNewWritesNothingWhenItFails(t *testing.T) {
	for _, tc := range []struct {
		name  string
		args  []string
		login bool
		want  string
	}{
		{"unknown template", []string{"nope"}, true, "the templates are hello-world, node-api, python-cli"},
		{"not logged in", []string{"hello-world"}, false, "zt quickstart"},
		{"bad project name", []string{"hello-world", "Bad Name"}, true, "cannot name a project"},
		{"not a lead", []string{"hello-world"}, true, "only a lead or an admin"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			if tc.login {
				h.login()
			}
			h.api.handle("POST /v1/projects", forbidden)
			_, _, err := h.run(append([]string{"new"}, tc.args...)...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			entries, err := os.ReadDir(h.repo)
			if err != nil {
				t.Fatal(err)
			}
			if slices.ContainsFunc(entries, func(e os.DirEntry) bool { return e.Name() != ".git" }) {
				t.Fatalf("zt new left %v", entries)
			}
		})
	}
}
