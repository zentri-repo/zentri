// SPDX-License-Identifier: Apache-2.0

package app

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"zentri.dev/zentri/cli/internal/local"
)

// doctorChecks is every check, in the order zt doctor prints them.
var doctorChecks = []string{
	"config", "permissions", "coordinator", "token",
	"git", "tmux", "claude", "codex", "opencode", "docker", "openshell",
}

// doctorHarness is a machine where every zt doctor check passes: a logged-in
// config, one live session's files, a coordinator that answers, and every
// program at a good version. Tests break one thing at a time.
type doctorHarness struct {
	*harness
	url    string
	mu     sync.Mutex
	routes map[string]http.HandlerFunc
}

func newDoctorHarness(t *testing.T) *doctorHarness {
	t.Helper()
	h := &doctorHarness{harness: newHarness(t), routes: map[string]http.HandlerFunc{
		"/healthz":   reply(200, map[string]any{"status": "ok"}),
		"/readyz":    reply(200, map[string]any{"status": "ready"}),
		"/v1/me":     reply(200, map[string]any{"token_id": "t1", "kind": "user", "org_id": orgID, "user_id": userID, "handle": "alice", "role": "member", "scopes": []string{}}),
		"/v1/server": reply(200, map[string]any{"version": "1.4.0", "embedder": "hash-v1"}),
	}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		fn := h.routes[r.URL.Path]
		h.mu.Unlock()
		if fn == nil {
			http.NotFound(w, r)
			return
		}
		fn(w, r)
	}))
	t.Cleanup(srv.Close)
	h.url = srv.URL
	h.saveConfig(local.Config{Server: srv.URL, Token: fakeUserToken, Handle: "alice"})
	if _, err := h.store().WriteToken(sessionID, fakeSessionToken); err != nil {
		t.Fatal(err)
	}
	if _, err := h.store().WriteState(local.SessionState{SessionID: sessionID}); err != nil {
		t.Fatal(err)
	}
	h.tools = map[string]fakeTool{
		"git":       {out: "git version 2.50.1 (Apple Git-155)\n"},
		"tmux":      {out: "tmux 3.5a\n"},
		"claude":    {out: "2.1.332 (Claude Code)\n"},
		"codex":     {out: "codex-cli 0.172.0\n"},
		"opencode":  {out: "2.4.2\n"},
		"docker":    {out: "desktop-linux 29.3.0\n"},
		"openshell": {out: "openshell 0.1.10\n"},
	}
	return h
}

func (h *doctorHarness) route(path string, fn http.HandlerFunc) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.routes[path] = fn
}

func (h *doctorHarness) saveConfig(cfg local.Config) {
	h.t.Helper()
	if err := local.SaveConfig(h.env["ZENTRI_CONFIG"], cfg); err != nil {
		h.t.Fatal(err)
	}
}

func (h *doctorHarness) chmod(path string, mode os.FileMode) {
	h.t.Helper()
	if err := os.Chmod(path, mode); err != nil {
		h.t.Fatal(err)
	}
}

// doctor runs zt doctor --json and returns each check by name. It fails the
// test when the report breaks its own rules.
func (h *doctorHarness) doctor() (map[string]checkResult, error) {
	h.t.Helper()
	out, _, err := h.run("doctor", "--json")
	var rep doctorReport
	if jerr := json.Unmarshal([]byte(out), &rep); jerr != nil {
		h.t.Fatalf("zt doctor --json printed %q: %v", out, jerr)
	}
	var names []string
	got := map[string]checkResult{}
	failed := false
	for _, c := range rep.Checks {
		names = append(names, c.Name)
		got[c.Name] = c
		failed = failed || c.Status == statusFail
		if (c.Status == statusOK) != (c.Hint == "") {
			h.t.Errorf("check %s is %s with hint %q; want a hint exactly when it is not ok", c.Name, c.Status, c.Hint)
		}
	}
	if !slices.Equal(names, doctorChecks) {
		h.t.Fatalf("checks = %v, want %v", names, doctorChecks)
	}
	if rep.OK == failed || (err != nil) != failed || ExitCode(err) != map[bool]int{false: ExitOK, true: ExitError}[failed] {
		h.t.Fatalf("ok = %v, err = %v, exit %d; want ok false, an error and exit 1 exactly when a check fails", rep.OK, err, ExitCode(err))
	}
	return got, err
}

func TestDoctorPassesWhenEverythingWorks(t *testing.T) {
	h := newDoctorHarness(t)
	out, _, err := h.run("doctor")
	if err != nil {
		t.Fatalf("zt doctor: %v\n%s", err, out)
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != len(doctorChecks) {
		t.Fatalf("zt doctor printed %d lines, want one per check:\n%s", len(lines), out)
	}
	for i, line := range lines {
		if f := strings.Fields(line); len(f) < 3 || f[0] != "ok" || f[1] != doctorChecks[i] {
			t.Errorf("line %d = %q, want ok %s", i, line, doctorChecks[i])
		}
	}
}

func TestDoctorWarningsDoNotFail(t *testing.T) {
	h := newDoctorHarness(t)
	for _, p := range []string{"claude", "codex", "opencode", "docker", "openshell"} {
		delete(h.tools, p)
	}
	out, _, err := h.run("doctor")
	if err != nil {
		t.Fatalf("zt doctor with only warnings: %v", err)
	}
	if want := "warn  docker       docker is not on PATH; install Docker; only the openshell launcher needs it\n"; !strings.Contains(out, want) {
		t.Errorf("output lacks %q:\n%s", want, out)
	}
}

func TestDoctorFailureExitsOne(t *testing.T) {
	h := newDoctorHarness(t)
	delete(h.tools, "git")
	out, _, err := h.run("doctor")
	if ExitCode(err) != ExitError || err.Error() != "1 of 11 checks failed" {
		t.Fatalf("err = %v, exit %d; want 1 of 11 checks failed, exit 1", err, ExitCode(err))
	}
	if want := "fail  git          git is not on PATH; install git 2.31 or later, which reads GIT_CONFIG_COUNT\n"; !strings.Contains(out, want) {
		t.Errorf("output lacks %q:\n%s", want, out)
	}
}

func TestDoctorChecks(t *testing.T) {
	broken := errors.New("exit status 1: something broke")
	cases := []struct {
		name   string
		setup  func(h *doctorHarness)
		check  string
		status checkStatus
		detail string // a part of the detail
	}{
		{"config ok", nil, "config", statusOK, ", server http://127.0.0.1:"},
		{"config missing", func(h *doctorHarness) { _ = os.Remove(h.env["ZENTRI_CONFIG"]) }, "config", statusFail, "config.json is missing or holds no server or token"},
		{"config without a token", func(h *doctorHarness) { h.saveConfig(local.Config{Server: h.url}) }, "config", statusFail, "is missing or holds no server or token"},
		{"config not JSON", func(h *doctorHarness) {
			if err := os.WriteFile(h.env["ZENTRI_CONFIG"], []byte("{"), 0o600); err != nil {
				h.t.Fatal(err)
			}
		}, "config", statusFail, "unexpected end of JSON input"},
		{"config readable by others", func(h *doctorHarness) { h.chmod(h.env["ZENTRI_CONFIG"], 0o644) }, "config", statusFail, "has mode 0644"},
		{"config server not https", func(h *doctorHarness) {
			h.saveConfig(local.Config{Server: "http://zentri.example.com", Token: fakeUserToken})
		}, "config", statusFail, "plain http is allowed only for a loopback host"},

		{"permissions ok", nil, "permissions", statusOK, "each token and state file is owner-only, in an owner-only directory (3 checked)"},
		{"permissions with no files", func(h *doctorHarness) {
			_ = os.Remove(h.env["ZENTRI_CONFIG"])
			_ = os.RemoveAll(h.store().Dir)
		}, "permissions", statusOK, "no token files yet"},
		{"permissions directory others may list", func(h *doctorHarness) { h.chmod(filepath.Dir(h.env["ZENTRI_CONFIG"]), 0o755) }, "permissions", statusWarn, "zentri is 0755"},
		{"permissions token file others may read", func(h *doctorHarness) { h.chmod(h.store().TokenPath(sessionID), 0o640) }, "permissions", statusFail, sessionID + ".token is 0640"},
		{"permissions state file others may read", func(h *doctorHarness) { h.chmod(local.StatePath(h.store().TokenPath(sessionID)), 0o604) }, "permissions", statusFail, sessionID + ".state is 0604"},
		{"permissions directory others may write", func(h *doctorHarness) { h.chmod(h.store().Dir, 0o777) }, "permissions", statusFail, "sessions is 0777"},

		{"coordinator ok", nil, "coordinator", statusOK, "is live and ready"},
		{"coordinator without a config", func(h *doctorHarness) { _ = os.Remove(h.env["ZENTRI_CONFIG"]) }, "coordinator", statusFail, "not checked, because the config check failed"},
		{"coordinator unreachable", func(h *doctorHarness) {
			srv := httptest.NewServer(http.NotFoundHandler())
			srv.Close()
			h.saveConfig(local.Config{Server: srv.URL, Token: fakeUserToken})
		}, "coordinator", statusFail, "GET /healthz: "},
		{"coordinator not live", func(h *doctorHarness) { h.route("/healthz", reply(500, map[string]any{"status": "down"})) }, "coordinator", statusFail, "answered /healthz with 500"},
		{"coordinator not ready", func(h *doctorHarness) {
			h.route("/readyz", reply(503, map[string]any{"status": "unavailable", "reason": "database unreachable"}))
		}, "coordinator", statusFail, "is not ready: /readyz answered 503 unavailable database unreachable"},

		{"token ok", nil, "token", statusOK, "the stored user token works for alice (member); coordinator version 1.4.0, embedder hash-v1"},
		{"token on a coordinator without a version", func(h *doctorHarness) { h.route("/v1/server", http.NotFound) }, "token", statusOK, "the coordinator does not report its version"},
		{"token with a version that drives the terminal", func(h *doctorHarness) {
			h.route("/v1/server", reply(200, map[string]any{"version": "1.4.0\x1b[2J", "embedder": "hash-v1"}))
		}, "token", statusOK, "coordinator version 1.4.0 [2J, embedder hash-v1"},
		{"token without a config", func(h *doctorHarness) { _ = os.Remove(h.env["ZENTRI_CONFIG"]) }, "token", statusFail, "not checked, because the config check failed"},
		{"token with the coordinator down", func(h *doctorHarness) {
			srv := httptest.NewServer(http.NotFoundHandler())
			srv.Close()
			h.saveConfig(local.Config{Server: srv.URL, Token: fakeUserToken})
		}, "token", statusFail, "not checked, because the coordinator did not answer"},
		{"token refused", func(h *doctorHarness) {
			h.route("/v1/me", func(w http.ResponseWriter, _ *http.Request) { apiError(w, 401, "unauthorized", "token revoked") })
		}, "token", statusFail, "the coordinator refused the stored user token: coordinator answered 401"},
		{"token check errs", func(h *doctorHarness) {
			h.route("/v1/me", func(w http.ResponseWriter, _ *http.Request) { apiError(w, 500, "internal", "boom") })
		}, "token", statusFail, "coordinator answered 500"},

		{"git ok", nil, "git", statusOK, "2.50.1 (want 2.31 or later)"},
		{"git missing", func(h *doctorHarness) { delete(h.tools, "git") }, "git", statusFail, "git is not on PATH"},
		{"git too old", func(h *doctorHarness) { h.tools["git"] = fakeTool{out: "git version 2.30.9\n"} }, "git", statusFail, "2.30.9 is older than 2.31"},
		{"git broken", func(h *doctorHarness) { h.tools["git"] = fakeTool{err: broken} }, "git", statusFail, "something broke"},
		{"git version unreadable", func(h *doctorHarness) { h.tools["git"] = fakeTool{out: "git version unknown\n"} }, "git", statusWarn, `cannot read a version from "git version unknown"`},

		{"tmux ok", nil, "tmux", statusOK, "3.5 (want 3.2 or later)"},
		{"tmux missing", func(h *doctorHarness) { delete(h.tools, "tmux") }, "tmux", statusFail, "tmux is not on PATH"},
		{"tmux too old", func(h *doctorHarness) { h.tools["tmux"] = fakeTool{out: "tmux 3.1c\n"} }, "tmux", statusFail, "3.1 is older than 3.2"},
		{"tmux from ZENTRI_TMUX", func(h *doctorHarness) {
			h.env["ZENTRI_TMUX"] = "/opt/zentri/tmux"
			h.tools["/opt/zentri/tmux"] = fakeTool{out: "tmux 3.4\n"}
			delete(h.tools, "tmux")
		}, "tmux", statusOK, "3.4 (want 3.2 or later)"},
		{"tmux from ZENTRI_TMUX missing", func(h *doctorHarness) { h.env["ZENTRI_TMUX"] = "/opt/zentri/tmux" }, "tmux", statusFail, "/opt/zentri/tmux is not on PATH"},
		{"tmux version unreadable", func(h *doctorHarness) { h.tools["tmux"] = fakeTool{out: "tmux master\n"} }, "tmux", statusWarn, "cannot read a version"},

		{"claude ok", nil, "claude", statusOK, "2.1.332 (want 2.1.295 or later)"},
		{"claude missing", func(h *doctorHarness) { delete(h.tools, "claude") }, "claude", statusWarn, "claude is not on PATH"},
		{"claude too old", func(h *doctorHarness) { h.tools["claude"] = fakeTool{out: "2.1.294 (Claude Code)\n"} }, "claude", statusFail, "claude 2.1.294 is too old for Zentri"},
		{"claude broken", func(h *doctorHarness) { h.tools["claude"] = fakeTool{err: broken} }, "claude", statusFail, "something broke"},
		{"claude version unreadable", func(h *doctorHarness) { h.tools["claude"] = fakeTool{out: "Claude Code\n"} }, "claude", statusFail, "cannot read a Claude Code version"},

		{"codex ok", nil, "codex", statusOK, "0.172.0 (want 0.172.0 or later)"},
		{"codex missing", func(h *doctorHarness) { delete(h.tools, "codex") }, "codex", statusWarn, "codex is not on PATH"},
		{"codex older than the kit's target", func(h *doctorHarness) { h.tools["codex"] = fakeTool{out: "codex-cli 0.171.3\n"} }, "codex", statusWarn, "0.171.3 is older than 0.172.0"},

		{"opencode ok", nil, "opencode", statusOK, "2.4.2 (want 2.4.2 or later)"},
		{"opencode missing", func(h *doctorHarness) { delete(h.tools, "opencode") }, "opencode", statusWarn, "opencode is not on PATH"},
		{"opencode V1", func(h *doctorHarness) { h.tools["opencode"] = fakeTool{out: "1.19.6\n"} }, "opencode", statusWarn, "1.19.6 is older than 2.4.2"},

		{"docker ok", nil, "docker", statusOK, "server 29.3.0 answers on context desktop-linux"},
		{"docker missing", func(h *doctorHarness) { delete(h.tools, "docker") }, "docker", statusWarn, "docker is not on PATH"},
		{"docker daemon down", func(h *doctorHarness) {
			h.tools["docker"] = fakeTool{err: errors.New("exit status 1: Cannot connect to the Docker daemon")}
		}, "docker", statusWarn, "Cannot connect to the Docker daemon"},
		{"docker output unreadable", func(h *doctorHarness) { h.tools["docker"] = fakeTool{out: "29.3.0\n"} }, "docker", statusWarn, `cannot read docker version output "29.3.0"`},

		{"openshell ok", nil, "openshell", statusOK, "0.1.10 (want 0.1.10 or later)"},
		{"openshell missing", func(h *doctorHarness) { delete(h.tools, "openshell") }, "openshell", statusWarn, "openshell is not on PATH"},
		{"openshell too old", func(h *doctorHarness) { h.tools["openshell"] = fakeTool{out: "openshell v0.1.9\n"} }, "openshell", statusWarn, "0.1.9 is older than 0.1.10"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newDoctorHarness(t)
			if tc.setup != nil {
				tc.setup(h)
			}
			got, _ := h.doctor()
			c := got[tc.check]
			if c.Status != tc.status || !strings.Contains(c.Detail, tc.detail) {
				t.Fatalf("%s = %s %q; want %s with %q", tc.check, c.Status, c.Detail, tc.status, tc.detail)
			}
		})
	}
}

// TestDoctorTimesOutAHungCoordinator proves the network checks are bounded.
// It waits doctorHTTPTimeout.
func TestDoctorTimesOutAHungCoordinator(t *testing.T) {
	h := newDoctorHarness(t)
	h.route("/healthz", func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(time.Minute):
		}
	})
	start := time.Now()
	got, _ := h.doctor()
	if took := time.Since(start); took > doctorHTTPTimeout+2*time.Second {
		t.Fatalf("zt doctor took %v against a hung coordinator", took)
	}
	if c := got["coordinator"]; c.Status != statusFail || !strings.Contains(c.Detail, "deadline exceeded") {
		t.Fatalf("coordinator = %s %q; want a failed deadline", c.Status, c.Detail)
	}
}

// TestDoctorNeverPrintsAToken plants tokens where doctor would print them:
// in the config's server URL, in environment paths, in a program's error,
// and in coordinator error bodies. h.run fails the test if any reaches
// stdout, stderr or the error, in either output mode. Each case must also
// show the redaction mark, which proves the token reached the output.
func TestDoctorNeverPrintsAToken(t *testing.T) {
	cases := map[string]func(h *doctorHarness){
		"server URL query": func(h *doctorHarness) {
			h.saveConfig(local.Config{Server: "https://zentri.example.com/?t=" + fakeUserToken, Token: fakeUserToken})
		},
		"server URL path": func(h *doctorHarness) {
			h.saveConfig(local.Config{Server: h.url + "/" + fakeInvite, Token: fakeUserToken})
		},
		"environment paths": func(h *doctorHarness) {
			dir := filepath.Join(h.t.TempDir(), fakeSessionToken)
			h.env["ZENTRI_CONFIG"] = filepath.Join(dir, "config", "config.json")
			h.env["XDG_STATE_HOME"] = filepath.Join(dir, "state")
			h.env["ZENTRI_TMUX"] = filepath.Join(dir, "tmux")
			h.saveConfig(local.Config{Server: h.url, Token: fakeUserToken})
			h.chmod(filepath.Dir(h.env["ZENTRI_CONFIG"]), 0o755)
		},
		"program error": func(h *doctorHarness) {
			h.tools["docker"] = fakeTool{err: errors.New("exit status 1: bad header Bearer " + fakeUserToken)}
			h.tools["codex"] = fakeTool{out: "codex-cli token=" + fakeSessionToken + "\n"}
		},
		"coordinator error bodies": func(h *doctorHarness) {
			h.route("/readyz", reply(503, map[string]any{"status": "unavailable", "reason": "dsn has " + fakeInvite}))
			h.route("/v1/me", func(w http.ResponseWriter, _ *http.Request) {
				apiError(w, 401, "unauthorized", "token "+fakeUserToken+" is revoked")
			})
		},
	}
	for name, plant := range cases {
		for _, args := range [][]string{{"doctor"}, {"doctor", "--json"}} {
			t.Run(name+" "+strings.Join(args, " "), func(t *testing.T) {
				h := newDoctorHarness(t)
				plant(h)
				out, errOut, _ := h.run(args...)
				if !strings.Contains(out+errOut, "[REDACTED]") {
					t.Fatalf("no token reached the output, so the plant proves nothing:\n%s%s", out, errOut)
				}
			})
		}
	}
}
