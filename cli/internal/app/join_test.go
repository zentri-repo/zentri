// SPDX-License-Identifier: Apache-2.0

package app

import (
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"zentri.dev/zentri/cli/internal/local"
)

const fakeDeviceCode = "ztjoin_FAKE-test-device-code-not-real"

// joinable makes h a terminal whose coordinator answers polls in turn.
func joinable(t *testing.T, polls ...any) *harness {
	t.Helper()
	h := newHarness(t)
	h.tty, h.stdin = true, "y\n"
	h.env["DISPLAY"] = ":0" // Linux opens a browser only with a display.
	h.api.handle("POST /v1/join", reply(201, map[string]any{
		"device_code": fakeDeviceCode, "user_code": "KTRW-HBXN", "path": "/connect", "expires_in": 600, "interval": 5}))
	n := 0
	h.api.handle("POST /v1/join/poll", func(w http.ResponseWriter, _ *http.Request) {
		p := polls[min(n, len(polls)-1)]
		n++
		if status, ok := p.(int); ok {
			apiError(w, status, "broken", "broken")
			return
		}
		writeReply(w, 200, p)
	})
	return h
}

func joinStatus(status string, interval int) map[string]any {
	return map[string]any{"status": status, "interval": interval}
}

func joinApproved() map[string]any {
	return map[string]any{"status": "approved", "redeemed": map[string]any{
		"token": fakeUserToken, "token_info": map[string]any{"id": "x", "kind": "user"},
		"user": map[string]any{"id": userID, "handle": "alice", "role": "member"}}}
}

// commitProject writes zentri/project.json into h's repository.
func (h *harness) commitProject(content string) {
	h.t.Helper()
	path := filepath.Join(h.repo, "zentri", "project.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) config() local.Config {
	h.t.Helper()
	cfg, _ := local.ReadConfig(h.env["ZENTRI_CONFIG"])
	return cfg
}

func TestJoinConnectsAndWelcomes(t *testing.T) {
	h := joinable(t, joinStatus("pending", 5), joinStatus("slow_down", 10), joinApproved())
	h.commitProject(`{"server": "` + h.api.srv.URL + `/", "project": "web"}`)
	// Run from a folder below the top of the repository.
	top := h.repo
	h.repo = filepath.Join(top, "src", "deep")
	if err := os.MkdirAll(h.repo, 0o750); err != nil {
		t.Fatal(err)
	}
	intents := map[string][]any{
		"active": {
			map[string]any{"id": "1", "user_handle": "tom"}, map[string]any{"id": "2", "user_handle": "luis"},
			map[string]any{"id": "3", "user_handle": "luis"}, map[string]any{"id": "4", "user_handle": "p\x1b[31mriya"},
		},
		"merged": {
			map[string]any{"id": "5", "normalized_text": "old work", "ended_at": "2026-11-23T10:00:00Z"},
			map[string]any{"id": "6", "normalized_text": "long text", "summary": "Add CSV export", "ended_at": "2026-11-24T09:20:15Z"},
		},
	}
	h.api.handle("GET /v1/projects/{id}/intents", func(w http.ResponseWriter, r *http.Request) {
		writeReply(w, 200, map[string]any{"intents": intents[r.URL.Query().Get("status")]})
	})
	h.api.handle("GET /v1/projects/{id}/questions", reply(200, map[string]any{"questions": []any{map[string]any{"id": "q"}}}))
	h.api.handle("GET /v1/projects/{id}/decisions", reply(200, map[string]any{"decisions": []any{map[string]any{"id": "d"}}}))

	out, errOut, err := h.run("join")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Open " + h.api.srv.URL + "/connect\n", "enter the code KTRW-HBXN",
		"Approved. This computer is connected.", "Welcome to web, alice.", "member on 127.0.0.1:",
		"4 agents working for luis, p [31mriya and tom", "2 items waiting for a person",
		"Last merged: Add CSV export, 40m ago", `zt start "your task"`, "zt ls", "zt questions",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	for _, want := range []string{"Server:  " + h.api.srv.URL + "\n", "Project: web", "project.json",
		"no login for this server", "Join this project? [y/N]"} {
		if !strings.Contains(errOut, want) {
			t.Errorf("question lacks %q:\n%s", want, errOut)
		}
	}
	if got := h.config(); got.Server != h.api.srv.URL || got.Project != "web" || got.Handle != "alice" || got.Token != "" {
		t.Errorf("config = %+v", got)
	}
	if want := []time.Duration{5 * time.Second, 5 * time.Second, 10 * time.Second}; !reflect.DeepEqual(h.slept, want) {
		t.Errorf("waited %v, want %v", h.slept, want)
	}
	// The link zt opens carries the code; the printed one does not.
	if len(h.spawned) != 1 || h.spawned[0][1] != h.api.srv.URL+"/connect?code=KTRW-HBXN" {
		t.Errorf("opened %v", h.spawned)
	}
	start := h.api.find("POST", "/v1/join")
	if len(start) != 1 || start[0].Body["project"] != "web" || start[0].Body["computer"] != "testhost" {
		t.Errorf("join calls = %+v", start)
	}
	if polls := h.api.find("POST", "/v1/join/poll"); len(polls) != 3 || polls[0].Body["device_code"] != fakeDeviceCode {
		t.Errorf("poll calls = %+v", polls)
	}
}

// A repository is untrusted, so its file may name a hostile server. That
// server must not see the login zt holds, and nothing happens without a yes.
func TestJoinHostileServerGetsNoToken(t *testing.T) {
	h := joinable(t, joinApproved())
	old := local.Config{Server: "https://zentri.example.com", Token: fakeUserToken, Handle: "alice", Agent: "claude --x", Launcher: "openshell"}
	if err := local.SaveConfig(h.env["ZENTRI_CONFIG"], old); err != nil {
		t.Fatal(err)
	}
	h.commitProject(`{"server": "` + h.api.srv.URL + `", "project": "web"}`)

	for _, answer := range []string{"", "\n", "n\n", "sure\n"} {
		h.stdin = answer
		if _, _, err := h.run("join"); err == nil {
			t.Errorf("answer %q joined", answer)
		}
	}
	h.tty, h.stdin = false, "y\n"
	if _, _, err := h.run("join"); err == nil || !strings.Contains(err.Error(), "needs a terminal") {
		t.Errorf("with no terminal: %v", err)
	}
	if n := h.api.count(); n != 0 {
		t.Fatalf("the server got %d requests before a yes", n)
	}
	if got := h.config(); got.Server != old.Server || got.Token != old.Token {
		t.Fatalf("the old login changed: server %s", got.Server)
	}

	h.tty = true
	_, errOut, err := h.run("join")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(errOut, "joining replaces your login to https://zentri.example.com.") {
		t.Errorf("the question does not name the login it replaces:\n%s", errOut)
	}
	for _, path := range []string{"/v1/join", "/v1/join/poll"} {
		for _, c := range h.api.find("POST", path) {
			if c.Auth != "" {
				t.Errorf("%s carried a token", path)
			}
		}
	}
	if got := h.config(); got.Server != h.api.srv.URL || got.Agent != old.Agent || got.Launcher != old.Launcher {
		t.Errorf("config = server %s, agent %q, launcher %q", got.Server, got.Agent, got.Launcher)
	}
}

func TestJoinRefusesABadTarget(t *testing.T) {
	for name, c := range map[string]struct {
		file string
		args []string
		want string
	}{
		"no file":         {"", nil, "has no zentri/project.json"},
		"only a server":   {"", []string{"--server", "https://zentri.example.com"}, "has no zentri/project.json"},
		"not JSON":        {"nope", nil, "not valid JSON"},
		"no project":      {`{"server": "https://zentri.example.com"}`, nil, "must hold both"},
		"plain http":      {`{"server": "http://zentri.example.com", "project": "web"}`, nil, "loopback"},
		"sandbox alias":   {`{"server": "http://host.openshell.internal:8080", "project": "web"}`, nil, "loopback"},
		"user in the URL": {`{"server": "https://a:b@zentri.example.com", "project": "web"}`, nil, "no user"},
		"project name":    {`{"server": "https://zentri.example.com", "project": "web\u001b[2J"}`, nil, "not a project name"},
		"too large":       {`{"server": "` + strings.Repeat("x", maxProjectFile) + `"}`, nil, "at most"},
	} {
		t.Run(name, func(t *testing.T) {
			h := joinable(t, joinApproved())
			if c.file != "" {
				h.commitProject(c.file)
			}
			_, errOut, err := h.run(append([]string{"join"}, c.args...)...)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err = %v, want %q", err, c.want)
			}
			if strings.Contains(errOut, "[y/N]") {
				t.Error("asked anyway")
			}
		})
	}
}

func TestJoinFlagsWinOverTheFile(t *testing.T) {
	h := joinable(t, joinApproved())
	h.commitProject(`{"server": "https://other.example.com", "project": "web"}`)
	if _, _, err := h.run("join", "--server", h.api.srv.URL, "--project", "api"); err != nil {
		t.Fatal(err)
	}
	if got := h.config(); got.Server != h.api.srv.URL || got.Project != "api" {
		t.Errorf("config = %+v", got)
	}
}

func TestJoinEndsWithoutAToken(t *testing.T) {
	for name, c := range map[string]struct {
		polls []any
		want  string
	}{
		"denied":        {[]any{joinStatus("pending", 5), joinStatus("denied", 0)}, "canceled in the browser"},
		"expired":       {[]any{joinStatus("expired", 0)}, "not valid any more"},
		"never decided": {[]any{joinStatus("pending", 60)}, "not valid any more"},
		"no interval":   {[]any{joinStatus("pending", 0)}, "not valid any more"},
		"server broken": {[]any{503}, "not valid any more"},
		"refused":       {[]any{400}, "wait for approval"},
		"no token":      {[]any{joinStatus("approved", 0)}, "holds no token"},
		"unknown":       {[]any{joinStatus("what", 0)}, "unknown status"},
	} {
		t.Run(name, func(t *testing.T) {
			h := joinable(t, c.polls...)
			_, _, err := h.run("join", "--server", h.api.srv.URL, "--project", "web")
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err = %v, want %q", err, c.want)
			}
			if got := h.config(); got.Server != "" {
				t.Errorf("saved a login: %+v", got)
			}
			for _, s := range h.slept {
				if s < minJoinPoll || s > maxJoinPoll {
					t.Fatalf("waited %v between polls", s)
				}
			}
		})
	}
}

func TestJoinSurvivesABriefOutage(t *testing.T) {
	h := joinable(t, 503, 429, joinApproved())
	if _, _, err := h.run("join", "--server", h.api.srv.URL, "--project", "web"); err != nil {
		t.Fatal(err)
	}
	if want := []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second}; !reflect.DeepEqual(h.slept, want) {
		t.Errorf("waited %v, want %v", h.slept, want)
	}
}

func TestJoinOnAnOlderServer(t *testing.T) {
	h := newHarness(t)
	h.tty, h.stdin = true, "y\n"
	_, _, err := h.run("join", "--server", h.api.srv.URL, "--project", "web")
	if err == nil || !strings.Contains(err.Error(), "use zt login") {
		t.Errorf("err = %v", err)
	}
}

// Over SSH the browser is on another computer, so zt opens nothing and the
// person types the code.
func TestJoinOverSSH(t *testing.T) {
	h := joinable(t, joinApproved())
	h.env["SSH_CONNECTION"] = "192.0.2.1 5000 192.0.2.2 22"
	out, _, err := h.run("join", "--server", h.api.srv.URL, "--project", "web")
	if err != nil {
		t.Fatal(err)
	}
	if len(h.spawned) != 0 || strings.Contains(out, "?code=") || !strings.Contains(out, "KTRW-HBXN") {
		t.Errorf("opened %v and printed:\n%s", h.spawned, out)
	}
}

func TestBrowserCommand(t *testing.T) {
	const link = "https://zentri.example.com/connect"
	for _, c := range []struct {
		goos string
		env  map[string]string
		want []string
	}{
		{"darwin", nil, []string{"open", link}},
		{"darwin", map[string]string{"SSH_TTY": "/dev/ttys001"}, nil},
		{"windows", nil, []string{"rundll32", "url.dll,FileProtocolHandler", link}},
		{"linux", nil, nil},
		{"linux", map[string]string{"WAYLAND_DISPLAY": "wayland-0"}, []string{"xdg-open", link}},
		{"linux", map[string]string{"DISPLAY": ":0", "SSH_CONNECTION": "x"}, nil},
	} {
		if got := browserCommand(c.goos, func(k string) string { return c.env[k] }, link); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s %v: %v, want %v", c.goos, c.env, got, c.want)
		}
	}
}

func TestNameList(t *testing.T) {
	for want, names := range map[string][]string{
		"": nil, "a": {"a"}, "a and b": {"a", "b"}, "a, b and c": {"a", "b", "c"},
		"a, b, c and 1 other": {"a", "b", "c", "d"}, "a, b, c and 2 others": {"a", "b", "c", "d", "e"},
	} {
		if got := nameList(names, 3); got != want {
			t.Errorf("nameList(%v) = %q, want %q", names, got, want)
		}
	}
}

// zt login used to drop the default launcher a person had chosen.
func TestLoginKeepsTheLauncher(t *testing.T) {
	h := newHarness(t)
	if err := local.SaveConfig(h.env["ZENTRI_CONFIG"], local.Config{Server: "https://old.example.com", Token: fakeUserToken, Launcher: "openshell"}); err != nil {
		t.Fatal(err)
	}
	h.api.handle("POST /v1/auth/redeem", reply(201, joinApproved()["redeemed"]))
	if _, _, err := h.run("login", "--server", h.api.srv.URL, "--invite", fakeInvite); err != nil {
		t.Fatal(err)
	}
	if got := h.config(); got.Launcher != "openshell" {
		t.Errorf("launcher = %q", got.Launcher)
	}
}
