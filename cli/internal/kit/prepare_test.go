// SPDX-License-Identifier: Apache-2.0

package kit

import (
	"context"
	"encoding/json"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"zentri.dev/zentri/adapters"
	"zentri.dev/zentri/cli/internal/local"
)

// fakeToken sits in the session's token file, so a test can check that no
// kit file copies it.
const fakeToken = "zt_s_AbCdEfGhIjKlMnOpQrSt"

func sessionT(t *testing.T, agent string) Session {
	t.Helper()
	dir := t.TempDir()
	tokenFile := filepath.Join(dir, "token")
	writeT(t, tokenFile, fakeToken+"\n", 0o600)
	return Session{
		SessionID: "0b6f3c1e-8d2a-4e5f-9a7b-1c2d3e4f5a6b",
		ProjectID: "01900000-0000-7000-8000-00000000aa01",
		Server:    "http://127.0.0.1:8080",
		TokenFile: tokenFile,
		Agent:     agent,
		Exe:       "/opt/it's zentri/bin/zentri",
		CodexHome: filepath.Join(dir, "codex home"),
		Getenv:    func(string) string { return "" },
	}
}

func prepareT(t *testing.T, wt string, s Session) (map[string]string, []string) {
	t.Helper()
	env, args, err := Prepare(context.Background(), wt, s)
	if err != nil {
		t.Fatal(err)
	}
	return env, args
}

// tree maps each file under root to its mode and content.
func tree(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(rel)] = fi.Mode().Perm().String() + " " + string(b)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// gitEnv is the environment every agent gets: git runs the Zentri hooks.
func gitEnv(wt string) map[string]string {
	return map[string]string{
		"GIT_CONFIG_COUNT":   "1",
		"GIT_CONFIG_KEY_0":   "core.hooksPath",
		"GIT_CONFIG_VALUE_0": filepath.Join(wt, GitHooksDir),
	}
}

// assertKit checks that the files render makes for exe sit under root, 0600.
func assertKit(t *testing.T, root string, render func(string) ([]adapters.File, error), exe string) {
	t.Helper()
	files, err := render(exe)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{}
	for _, f := range files {
		want[f.Path] = "-rw------- " + string(f.Data)
	}
	if got := tree(t, root); !reflect.DeepEqual(got, want) {
		t.Fatalf("%s holds %q, want the kit files %q, each 0600", root, slices.Sorted(maps.Keys(got)), slices.Sorted(maps.Keys(want)))
	}
}

func TestPrepareWritesTheSessionDirectoryForAnyAgent(t *testing.T) {
	_, wt := newWorktree(t, func(repo string) { gitT(t, repo, "config", "core.hooksPath", ".githooks") })
	s := sessionT(t, "fake-agent")
	env, args := prepareT(t, wt, s)

	if args != nil {
		t.Fatalf("args = %q, want none for an agent without a kit", args)
	}
	if want := gitEnv(wt); !reflect.DeepEqual(env, want) {
		t.Fatalf("env = %v, want %v", env, want)
	}
	files := tree(t, filepath.Join(wt, Dir))
	if files[".gitignore"] != "-rw------- *\n" {
		t.Fatalf(".gitignore = %q, want mode 0600 and *", files[".gitignore"])
	}
	if !strings.HasPrefix(files["session.json"], "-rw------- ") {
		t.Fatalf("session.json = %q, want mode 0600", files["session.json"])
	}
	for path, content := range files {
		if path != ".gitignore" && path != "session.json" && !strings.HasPrefix(path, "git-hooks/") {
			t.Fatalf("an agent without a kit got %s", path)
		}
		if strings.Contains(content, fakeToken) {
			t.Fatalf("%s holds the session token", path)
		}
	}
	info, err := local.ReadSessionInfo(wt)
	if err != nil {
		t.Fatal(err)
	}
	want := local.SessionInfo{
		SessionID: s.SessionID, ProjectID: s.ProjectID, Server: s.Server, Agent: "fake-agent",
		BaseCommit: gitT(t, wt, "rev-parse", "HEAD"), HooksPath: ".githooks",
	}
	if info != want {
		t.Fatalf("session.json = %+v, want %+v", info, want)
	}
	if got := gitT(t, wt, "status", "--porcelain", "--ignored=no"); got != "" {
		t.Fatalf("git sees the kit:\n%s", got)
	}
}

func TestPrepareClaudeCodeLoadsThePluginAndItsSettings(t *testing.T) {
	_, wt := newWorktree(t, nil)
	s := sessionT(t, Claude)
	env, args := prepareT(t, wt, s)

	root := filepath.Join(wt, Dir, "claude-code")
	if want := []string{"--plugin-dir", root, "--settings", filepath.Join(root, "settings.json")}; !slices.Equal(args, want) {
		t.Fatalf("args = %q, want %q", args, want)
	}
	if want := gitEnv(wt); !reflect.DeepEqual(env, want) {
		t.Fatalf("env = %v, want %v", env, want)
	}
	assertKit(t, root, func(exe string) ([]adapters.File, error) {
		skills, err := adapters.TemplateSkills()
		if err != nil {
			return nil, err
		}
		return adapters.ClaudeCode(exe, skills)
	}, s.Exe)
	if info, err := local.ReadSessionInfo(wt); err != nil || info.Agent != Claude {
		t.Fatalf("session.json = %+v, %v; want agent claude", info, err)
	}
}

func TestPrepareOpenCodeLoadsThePluginThroughItsConfig(t *testing.T) {
	_, wt := newWorktree(t, nil)
	s := sessionT(t, OpenCode)
	env, args := prepareT(t, wt, s)

	if want := []string{"--standalone", "--prompt"}; !slices.Equal(args, want) {
		t.Fatalf("args = %q, want %q", args, want)
	}
	root := filepath.Join(wt, Dir, "opencode", "plugin")
	assertKit(t, root, adapters.OpenCodePlugin, s.Exe)
	skills := filepath.Join(wt, Dir, "opencode", "skills")
	assertKit(t, skills, func(string) ([]adapters.File, error) { return adapters.TemplateSkills() }, s.Exe)
	cfg, err := adapters.OpenCodeConfig(s.Exe, root, skills, adapters.OpenCodeEnv{
		Server: s.Server, SessionID: s.SessionID, TokenFile: s.TokenFile, Worktree: wt,
	})
	if err != nil {
		t.Fatal(err)
	}
	want := gitEnv(wt)
	want["OPENCODE_CONFIG_CONTENT"] = cfg
	if !reflect.DeepEqual(env, want) {
		t.Fatalf("env = %v, want %v", env, want)
	}
	if strings.Contains(cfg, fakeToken) {
		t.Fatal("OPENCODE_CONFIG_CONTENT holds the session token")
	}
}

func TestPrepareCodexSharesOneProfileAndLetsCodexCommit(t *testing.T) {
	repo, wt := newWorktree(t, nil)
	s := sessionT(t, Codex)
	env, args := prepareT(t, wt, s)

	roots, err := json.Marshal([]string{gitT(t, wt, "rev-parse", "--absolute-git-dir"), gitT(t, repo, "rev-parse", "--path-format=absolute", "--git-common-dir")})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"--profile", "zentri", "-c", "sandbox_workspace_write.writable_roots=" + string(roots)}; !slices.Equal(args, want) {
		t.Fatalf("args = %q, want %q", args, want)
	}
	if !strings.Contains(string(roots), "/worktrees/task") {
		t.Fatalf("the writable roots %s lack the worktree's git dir", roots)
	}
	want := gitEnv(wt)
	want["CODEX_HOME"] = s.CodexHome
	if !reflect.DeepEqual(env, want) {
		t.Fatalf("env = %v, want %v", env, want)
	}
	profile, err := adapters.CodexProfile(s.Exe)
	if err != nil {
		t.Fatal(err)
	}
	if got := tree(t, s.CodexHome); !reflect.DeepEqual(got, map[string]string{CodexProfile: "-rw------- " + string(profile)}) {
		t.Fatalf("CODEX_HOME holds %v, want only the profile, 0600", got)
	}
	if _, err := os.Stat(filepath.Join(wt, Dir, "claude-code")); err == nil {
		t.Fatal("a Codex session got the Claude Code kit")
	}

	path := filepath.Join(s.CodexHome, CodexProfile)
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	gitT(t, repo, "worktree", "add", "-q", "-b", "zentri/other", filepath.Join(filepath.Dir(wt), "other"), "HEAD")
	prepareT(t, filepath.Join(filepath.Dir(wt), "other"), s)
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) {
		t.Fatal("a second Codex session rewrote the unchanged profile")
	}

	s.Exe = "/usr/local/bin/zentri"
	prepareT(t, wt, s)
	if b, err := os.ReadFile(path); err != nil || !strings.Contains(string(b), `"/usr/local/bin/zentri"`) {
		t.Fatalf("the profile did not follow the new zentri path: %v\n%s", err, b)
	}

	for _, home := range []string{"", "relative/codex"} {
		s.CodexHome = home
		if _, _, err := Prepare(context.Background(), wt, s); err == nil {
			t.Fatalf("Prepare with CODEX_HOME %q succeeded", home)
		}
	}
}

func TestPreparingTwiceChangesNothing(t *testing.T) {
	for _, agent := range []string{Claude, Codex, OpenCode, "fake-agent"} {
		t.Run(agent, func(t *testing.T) {
			_, wt := newWorktree(t, nil)
			s := sessionT(t, agent)
			env, args := prepareT(t, wt, s)
			files, profile := tree(t, filepath.Join(wt, Dir)), tree(t, filepath.Dir(s.CodexHome))
			env2, args2 := prepareT(t, wt, s)
			if !reflect.DeepEqual(env, env2) || !slices.Equal(args, args2) {
				t.Fatalf("second Prepare = %v %q, want %v %q", env2, args2, env, args)
			}
			if got := tree(t, filepath.Join(wt, Dir)); !reflect.DeepEqual(got, files) {
				t.Fatal("the second Prepare changed .zentri")
			}
			if got := tree(t, filepath.Dir(s.CodexHome)); !reflect.DeepEqual(got, profile) {
				t.Fatal("the second Prepare changed CODEX_HOME")
			}
		})
	}
}

func TestAgentKindIsTheProgramName(t *testing.T) {
	for argv, want := range map[string]string{
		"claude":                       Claude,
		"/opt/homebrew/bin/codex exec": Codex,
		"opencode":                     OpenCode,
		"./bin/fake-agent --x":         "fake-agent",
	} {
		if got := AgentKind(strings.Fields(argv)); got != want {
			t.Fatalf("AgentKind(%s) = %q, want %q", argv, got, want)
		}
	}
	if got := AgentKind(nil); got != "" {
		t.Fatalf("AgentKind(nil) = %q", got)
	}
}

func TestModelArgsSetTheModelOfClaudeCodeAndCodexOnly(t *testing.T) {
	for _, tc := range []struct {
		agent, model string
		want         []string
	}{
		{Claude, "claude-haiku-4-5", []string{"--model", "claude-haiku-4-5"}},
		{Codex, "gpt-5.1-codex-mini", []string{"--model", "gpt-5.1-codex-mini"}},
		{OpenCode, "anthropic/claude-haiku-4-5", nil},
		{"aider", "gpt-5", nil},
		{Claude, "", nil},
		{Codex, "", nil},
	} {
		if got := ModelArgs(tc.agent, tc.model); !slices.Equal(got, tc.want) {
			t.Errorf("ModelArgs(%q, %q) = %q, want %q", tc.agent, tc.model, got, tc.want)
		}
	}
}

func TestValidModelRefusesWhatCouldReadAsAFlag(t *testing.T) {
	for name, want := range map[string]bool{
		"claude-opus-4-1":            true,
		"anthropic/claude-haiku-4-5": true,
		"us.anthropic.claude:0@v2":   true,
		"":                           false,
		"--dangerously-skip":         false,
		"-m":                         false,
		"two words":                  false,
		"model\n--flag":              false,
		strings.Repeat("m", 129):     false,
	} {
		if got := ValidModel(name); got != want {
			t.Errorf("ValidModel(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestOpenCodeModelSetsTheDefaultModelInTheConfig(t *testing.T) {
	got, err := OpenCodeModel(`{"mcp":{"zentri":{"type":"local"}},"model":"old/model"}`, "anthropic/claude-haiku-4-5")
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"mcp":{"zentri":{"type":"local"}},"model":"anthropic/claude-haiku-4-5"}`; got != want {
		t.Fatalf("OpenCodeModel = %s, want %s", got, want)
	}
	if got, err := OpenCodeModel("", "anthropic/claude-haiku-4-5"); err != nil || got != `{"model":"anthropic/claude-haiku-4-5"}` {
		t.Fatalf("OpenCodeModel of no config = %s, %v", got, err)
	}
	if _, err := OpenCodeModel("[]", "m"); err == nil {
		t.Fatal("OpenCodeModel took a config that is not an object")
	}
}

func TestPrepareAppliesTheRoutedModel(t *testing.T) {
	for _, agent := range []string{Claude, Codex, OpenCode} {
		t.Run(agent, func(t *testing.T) {
			_, wt := newWorktree(t, nil)
			plain := sessionT(t, agent)
			plainEnv, plainArgs := prepareT(t, wt, plain)
			routed := plain
			routed.Model = "provider/routed-model"
			env, args := prepareT(t, wt, routed)

			wantArgs := slices.Concat(plainArgs, ModelArgs(agent, routed.Model))
			if !slices.Equal(args, wantArgs) {
				t.Fatalf("args = %q, want %q", args, wantArgs)
			}
			wantEnv := maps.Clone(plainEnv)
			if agent == OpenCode {
				cfg, err := OpenCodeModel(plainEnv["OPENCODE_CONFIG_CONTENT"], routed.Model)
				if err != nil {
					t.Fatal(err)
				}
				wantEnv["OPENCODE_CONFIG_CONTENT"] = cfg
			}
			if !reflect.DeepEqual(env, wantEnv) {
				t.Fatalf("env = %v, want %v", env, wantEnv)
			}
		})
	}
}

func TestHeadlessArgs(t *testing.T) {
	for agent, want := range map[string][]string{
		Claude:              {"-p", "--permission-mode", "bypassPermissions"},
		Codex:               {"exec", "--dangerously-bypass-approvals-and-sandbox"},
		OpenCode:            {"run", "--standalone", "--auto"},
		"zentri-stub-agent": nil,
	} {
		if got := HeadlessArgs(agent); !slices.Equal(got, want) {
			t.Errorf("HeadlessArgs(%s) = %q, want %q", agent, got, want)
		}
	}
}
