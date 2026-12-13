// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"zentri.dev/zentri/cli/internal/forge"
	"zentri.dev/zentri/cli/internal/hook"
	"zentri.dev/zentri/cli/internal/keyring"
	"zentri.dev/zentri/cli/internal/local"
	"zentri.dev/zentri/cli/internal/sandbox"
	"zentri.dev/zentri/cli/internal/stack"
	"zentri.dev/zentri/pkg/launcher"
)

// Fake secrets. They carry the real prefixes so the leak check would catch
// them, and say plainly that they are not real.
const (
	fakeUserToken    = "zt_u_FAKE-test-user-token-not-real"
	fakeSessionToken = "zt_s_FAKE-test-session-token-not-real"
	fakeInvite       = "ztinv_FAKE-test-invite-not-real"
)

// UUIDv7-shaped IDs that share their leading characters, as real ones made
// together do.
const (
	orgID          = "01900000-0000-7000-8000-0000000000f1"
	userID         = "01900000-0000-7000-8000-0000000000e1"
	projectID      = "01900000-0000-7000-8000-00000000aa01"
	sessionID      = "01900000-0000-7000-8000-00000000bb01"
	otherSessionID = "01900000-0000-7000-8000-00000000bb02"
	intentID       = "01900000-0000-7000-8000-00000000cc01"
	matchedID      = "01900000-0000-7000-8000-00000000cc02"
)

// leak matches the start of any Zentri secret.
var leak = regexp.MustCompile(`zt_[usairb]_|ztinv_|ztjoin_`)

type call struct {
	Method, Path, Query, Auth string
	Body                      map[string]any
}

// fakeAPI is an in-memory coordinator that records every request.
type fakeAPI struct {
	srv     *httptest.Server
	mux     *http.ServeMux
	mu      sync.Mutex
	calls   []call
	notices []map[string]any
	// sessionNotices are every session's unacked notices.
	sessionNotices []map[string]any
	// contextUsage replaces the empty usage every session reports.
	contextUsage map[string]any
}

func newFakeAPI(t *testing.T) *fakeAPI {
	t.Helper()
	f := &fakeAPI{mux: http.NewServeMux()}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(b))
		var body map[string]any
		_ = json.Unmarshal(b, &body)
		f.mu.Lock()
		f.calls = append(f.calls, call{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Auth: r.Header.Get("Authorization"), Body: body})
		f.mu.Unlock()
		f.mux.ServeHTTP(w, r)
	}))
	t.Cleanup(f.srv.Close)

	f.handle("GET /v1/me", reply(200, map[string]any{
		"token_id": "01900000-0000-7000-8000-0000000000d1", "kind": "user", "org_id": orgID,
		"user_id": userID, "handle": "alice", "role": "member", "scopes": []string{},
	}))
	f.handle("GET /v1/projects", reply(200, map[string]any{"projects": []any{
		map[string]any{"id": projectID, "org_id": orgID, "name": "web", "case_insensitive_paths": false, "edits_fail_open": false, "created_at": "2026-11-01T00:00:00Z"},
		map[string]any{"id": "01900000-0000-7000-8000-00000000aa02", "org_id": orgID, "name": "api", "case_insensitive_paths": false, "edits_fail_open": true, "created_at": "2026-11-01T00:00:00Z"},
	}}))
	f.handle("GET /v1/intents/{id}", func(w http.ResponseWriter, _ *http.Request) {
		apiError(w, 404, "not_found", "intent not found")
	})
	f.handle("GET /v1/sessions/{id}", func(w http.ResponseWriter, r *http.Request) {
		writeReply(w, 200, sessionFix(r.PathValue("id"), "running", intentID))
	})
	f.handle("POST /v1/sessions/{id}/status", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Status string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		writeReply(w, 200, sessionFix(r.PathValue("id"), in.Status, intentID))
	})
	f.handle("GET /v1/sessions/{id}/notices", func(w http.ResponseWriter, _ *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		writeReply(w, 200, map[string]any{"notices": append([]map[string]any{}, f.sessionNotices...)})
	})
	f.handle("GET /v1/sessions/{id}/context-usage", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.contextUsage != nil {
			writeReply(w, 200, f.contextUsage)
			return
		}
		writeReply(w, 200, map[string]any{"session_id": r.PathValue("id"), "limit_bytes": 65536, "used_bytes": 0, "items": []any{}, "unlisted_serves": 0})
	})
	f.handle("GET /v1/me/notices", func(w http.ResponseWriter, _ *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		writeReply(w, 200, map[string]any{"notices": append([]map[string]any{}, f.notices...)})
	})
	return f
}

func (f *fakeAPI) handle(pattern string, h http.HandlerFunc) { f.mux.HandleFunc(pattern, h) }

// find returns the recorded calls to method and path.
func (f *fakeAPI) find(method, path string) []call {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []call
	for _, c := range f.calls {
		if c.Method == method && c.Path == path {
			out = append(out, c)
		}
	}
	return out
}

func (f *fakeAPI) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func writeReply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func reply(status int, v any) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { writeReply(w, status, v) }
}

func apiError(w http.ResponseWriter, status int, code, msg string) {
	writeReply(w, status, map[string]any{"error": map[string]any{"code": code, "message": msg}})
}

// Fixtures follow server/internal/api/openapi.yaml, written as plain maps so
// they do not borrow the client's struct tags.

func sessionFix(id, status, intent string) map[string]any {
	return map[string]any{
		"id": id, "project_id": projectID, "user_id": userID, "user_handle": "alice", "intent_id": intent,
		"status": status, "created_at": "2026-11-24T10:00:00Z", "last_heartbeat_at": "2026-11-24T10:00:00Z", "ended_at": nil,
	}
}

func intentFix(id, status, class string) map[string]any {
	return map[string]any{
		"id": id, "project_id": projectID, "user_id": userID, "user_handle": "alice",
		"status": status, "class": class, "resolution": nil, "matched_intent_id": nil, "fork_of": nil,
		"ticket_ref": nil, "touched_areas": []string{"reports"}, "normalized_text": "add csv export to reports",
		"summary": "Add CSV export to the reports page", "embedding_model": "fake-embed", "extractor": "heuristic",
		"degraded_steps": []string{}, "session_id": nil, "created_at": "2026-11-24T10:00:00Z", "ended_at": nil,
		"raw_prompt_stored": false,
	}
}

func candFix(id, handle string, own bool, session any) map[string]any {
	return map[string]any{
		"intent_id": id, "status": "active", "user_handle": handle, "own": own, "session_id": session,
		"ticket_ref": "ENG-12", "summary": "Add CSV export to the reports page", "class": "active_duplicate",
		"score": 0.93, "cosine": 0.95, "same_ticket": true, "area_overlap": []string{"reports"},
		"reasons": []string{"same ticket"}, "created_at": "2026-11-24T09:00:00Z",
	}
}

func checkFix(class string, choices []string, def any, cands ...map[string]any) map[string]any {
	if cands == nil {
		cands = []map[string]any{}
	}
	return map[string]any{
		"classification": class, "candidates": cands, "choices": choices, "default_choice": def,
		"degraded": false, "degraded_steps": []string{},
		"extraction": map[string]any{
			"normalized_text": "add csv export to reports", "summary": "Add CSV export", "touched_areas": []string{"reports"},
			"ticket_ref": nil, "extractor": "heuristic",
		},
		"embedding_model": "fake-embed", "dedup_window_hit": false,
	}
}

// registeredActive is a 201 for work that gets a session and a token.
func registeredActive(class string, check map[string]any) map[string]any {
	in := intentFix(intentID, "active", class)
	in["session_id"] = sessionID
	return map[string]any{
		"registered": true, "check": check, "intent": in, "session": sessionFix(sessionID, "starting", intentID),
		"token": fakeSessionToken,
		"token_info": map[string]any{
			"id": "01900000-0000-7000-8000-0000000000d2", "kind": "session", "display_prefix": fakeSessionToken[:9],
			"label": "", "user_id": userID, "session_id": sessionID, "project_id": projectID, "scopes": []string{},
			"created_at": "2026-11-24T10:00:00Z", "expires_at": "2026-11-24T18:00:00Z", "last_used_at": nil, "revoked_at": nil,
		},
	}
}

func ownDuplicate() map[string]any {
	return map[string]any{
		"registered": false, "reason": "resolution_required",
		"check":  checkFix("active_duplicate", []string{"merge", "queue", "run_anyway", "fork"}, nil, candFix(matchedID, "alice", true, otherSessionID)),
		"intent": nil, "session": nil,
	}
}

// fakeLauncher records what zt asks of it. At Launch it reads the token file,
// the way the real agent would. When worktree is set, Launch also runs the
// Spec's Prepare there, as the real launcher does after the checkout.
type fakeLauncher struct {
	mu            sync.Mutex
	specs         []launcher.Spec
	launchErr     error
	alive         bool
	aliveErr      error // what Alive fails with, when set
	stopped       []launcher.Handle
	attached      []launcher.Handle
	tokenAtLaunch string
	modeAtLaunch  fs.FileMode
	worktree      string
	base          string // the Handle's Base
	prepEnv       map[string]string
	prepArgs      []string
	// uncommitted and uncommittedErr are what Uncommitted gives.
	uncommitted    []launcher.Change
	uncommittedErr error
}

const fakeWarning = "WARNING: the fake launcher has no sandbox."

func (f *fakeLauncher) Name() string    { return "fake" }
func (f *fakeLauncher) Warning() string { return fakeWarning }

func (f *fakeLauncher) Launch(ctx context.Context, s launcher.Spec) (launcher.Handle, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.specs = append(f.specs, s)
	p := s.Env["ZENTRI_SESSION_TOKEN_FILE"]
	if fi, err := os.Stat(p); err == nil {
		f.modeAtLaunch = fi.Mode().Perm()
	}
	if b, err := os.ReadFile(p); err == nil {
		f.tokenAtLaunch = strings.TrimSpace(string(b))
	}
	if f.launchErr != nil {
		return launcher.Handle{}, f.launchErr
	}
	id := s.SessionID[len(s.SessionID)-8:]
	wt := "/work/trees/repo/task-" + id
	if f.worktree != "" {
		wt = f.worktree
		env, args, err := s.Prepare(ctx, wt)
		if err != nil {
			return launcher.Handle{}, err
		}
		f.prepEnv, f.prepArgs = env, args
	}
	f.alive = true
	return launcher.Handle{Launcher: "fake", Name: "zentri-" + id, Worktree: wt, Branch: "zentri/task-" + id, Base: f.base}, nil
}

func (f *fakeLauncher) Attach(_ context.Context, h launcher.Handle) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.attached = append(f.attached, h)
	return nil
}

func (f *fakeLauncher) Alive(context.Context, launcher.Handle) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.alive, f.aliveErr
}

func (f *fakeLauncher) Uncommitted(context.Context, launcher.Handle) ([]launcher.Change, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.uncommitted, f.uncommittedErr
}

func (f *fakeLauncher) Stop(_ context.Context, h launcher.Handle) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopped = append(f.stopped, h)
	f.alive = false
	return nil
}

// fakeSandbox is a fake launcher named openshell, so zt treats it as a
// sandbox. It takes uploads the way the openshell launcher does.
type fakeSandbox struct {
	*fakeLauncher
	uploadErr error
	uploads   map[string]string      // the content of each upload, by name
	staged    map[string]fs.FileMode // the mode of each file Upload got, by path
}

func (f *fakeSandbox) Name() string    { return launcher.OpenShellName }
func (f *fakeSandbox) Warning() string { return "" }

func (f *fakeSandbox) Launch(ctx context.Context, s launcher.Spec) (launcher.Handle, error) {
	h, err := f.fakeLauncher.Launch(ctx, s)
	if err != nil {
		return launcher.Handle{}, err
	}
	h.Launcher, h.Workdir = launcher.OpenShellName, "/sandbox/repo"
	return h, nil
}

func (f *fakeSandbox) Upload(_ context.Context, _ launcher.Handle, src, name string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.uploadErr != nil {
		return "", f.uploadErr
	}
	fi, err := os.Lstat(src)
	if err != nil {
		return "", err
	}
	b, err := os.ReadFile(src)
	if err != nil {
		return "", err
	}
	if f.uploads == nil {
		f.uploads, f.staged = map[string]string{}, map[string]fs.FileMode{}
	}
	f.uploads[name], f.staged[src] = string(b), fi.Mode()
	return "/sandbox/repo/.zentri/uploads/" + name, nil
}

// harness runs zt commands against one fake coordinator, one fake launcher,
// one fake sandbox launcher and private temp dirs.
type harness struct {
	t      *testing.T
	api    *fakeAPI
	launch *fakeLauncher
	shell  *fakeSandbox
	env    map[string]string
	repo   string
	tty    bool
	stdin  string
	in     io.Reader // when set, replaces stdin
	tap    io.Writer // when set, also sees stdout as it is written
	shown  string    // the one secret the command may print
	now    time.Time
	// version and versionErr are what the agent's --version gives;
	// versions records each program zt asked.
	version    string
	versionErr error
	versions   []string
	// sandbox and hookTimings are Deps.Sandbox and Deps.HookTimings.
	sandbox     sandbox.Marker
	hookTimings hook.Timings
	// tools is what Command gives for each program. A program missing
	// here is not on PATH.
	tools map[string]fakeTool
	forge *fakeForge
	// keyring is the OS keychain; nil means this machine has none.
	keyring *keyring.Memory
	docker  stack.Docker
	spawned [][]string      // each Deps.Spawn
	slept   []time.Duration // each Deps.Sleep, which moves now
}

// fakeForge records the pull requests that zt opens.
type fakeForge struct {
	remotes []string // the remote URL of each Deps.Forge call
	forErr  error    // what Deps.Forge fails with
	opened  []forge.PR
	openErr error
}

func (f *fakeForge) Repo() string { return "acme/app on FakeHub" }

func (f *fakeForge) Open(_ context.Context, pr forge.PR) (string, error) {
	f.opened = append(f.opened, pr)
	if f.openErr != nil {
		return "", f.openErr
	}
	return "https://fakehub.example/acme/app/pull/9", nil
}

// fakeTool is what one program prints, or how it fails.
type fakeTool struct {
	out string
	err error
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	dir := t.TempDir()
	repo := filepath.Join(dir, "repo")
	// zt start reads the repository's skills from HEAD; a repository with
	// no commit has none.
	if out, err := exec.Command("git", "-c", "init.defaultBranch=main", "init", "-q", repo).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	return &harness{
		t:      t,
		api:    newFakeAPI(t),
		launch: &fakeLauncher{},
		shell:  &fakeSandbox{fakeLauncher: &fakeLauncher{}},
		env: map[string]string{
			"ZENTRI_CONFIG":  filepath.Join(dir, "config", "zentri", "config.json"),
			"XDG_STATE_HOME": filepath.Join(dir, "state"),
		},
		repo:    repo,
		forge:   &fakeForge{},
		keyring: &keyring.Memory{},
		now:     time.Date(2026, 11, 24, 10, 0, 0, 0, time.UTC),
		version: "2.1.332 (Claude Code)\n",
	}
}

// login writes the config that zt login would leave behind.
func (h *harness) login() {
	h.t.Helper()
	cfg := local.Config{Server: h.api.srv.URL, Token: fakeUserToken, Handle: "alice", Project: "web"}
	if err := local.SaveConfig(h.env["ZENTRI_CONFIG"], cfg); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) store() local.Store {
	h.t.Helper()
	s, err := local.NewStore(func(k string) string { return h.env[k] })
	if err != nil {
		h.t.Fatal(err)
	}
	return s
}

// run executes one zt command and fails the test if anything it printed,
// or the error main would print, looks like a secret.
func (h *harness) run(args ...string) (stdout, stderr string, err error) {
	h.t.Helper()
	var out, errOut bytes.Buffer
	var in io.Reader = strings.NewReader(h.stdin)
	if h.in != nil {
		in = h.in
	}
	var outW io.Writer = &out
	if h.tap != nil {
		outW = io.MultiWriter(&out, h.tap)
	}
	d := Deps{
		Stdin:             in,
		Stdout:            outW,
		Stderr:            &errOut,
		IsTTY:             func() bool { return h.tty },
		Getenv:            func(k string) string { return h.env[k] },
		Now:               func() time.Time { return h.now },
		Launcher:          h.launch,
		Launchers:         []launcher.Launcher{h.shell},
		Executable:        func() (string, error) { return "/usr/local/bin/zt", nil },
		Getwd:             func() (string, error) { return h.repo, nil },
		Hostname:          func() (string, error) { return "testhost", nil },
		HeartbeatInterval: time.Millisecond,
		AgentVersion: func(_ context.Context, program string) (string, error) {
			h.versions = append(h.versions, program)
			return h.version, h.versionErr
		},
		Command: func(ctx context.Context, program string, _ ...string) (string, error) {
			if _, ok := ctx.Deadline(); !ok {
				h.t.Errorf("zt ran %s with no deadline", program)
			}
			t, ok := h.tools[program]
			if !ok {
				return "", fmt.Errorf("run %s: %w", program, exec.ErrNotFound)
			}
			return t.out, t.err
		},
		Spawn: func(argv []string) error { h.spawned = append(h.spawned, argv); return nil },
		Sleep: func(_ context.Context, t time.Duration) error {
			h.slept = append(h.slept, t)
			h.now = h.now.Add(t)
			return nil
		},
		Sandbox:     h.sandbox,
		HookTimings: h.hookTimings,
		Forge: func(remoteURL string) (forge.Forge, error) {
			h.forge.remotes = append(h.forge.remotes, remoteURL)
			if h.forge.forErr != nil {
				return nil, h.forge.forErr
			}
			return h.forge, nil
		},
		Docker: h.docker,
	}
	if h.keyring != nil {
		d.Keyring = h.keyring
	}
	root := NewRoot("zt", d)
	root.SetArgs(args)
	err = root.ExecuteContext(context.Background())
	printed := out.String() + errOut.String()
	if err != nil {
		printed += err.Error()
	}
	if h.shown != "" {
		printed = strings.ReplaceAll(printed, h.shown, "")
	}
	if leak.MatchString(printed) {
		h.t.Fatalf("zt %s printed something shaped like a secret:\n%s", strings.Join(args, " "), printed)
	}
	return out.String(), errOut.String(), err
}
