// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"errors"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"zentri.dev/zentri/adapters"
	"zentri.dev/zentri/cli/internal/kit"
	"zentri.dev/zentri/cli/internal/local"
)

// isolateGit makes git in this test read none of the person's config.
func isolateGit(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, k := range []string{"GIT_CONFIG_COUNT", "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_CONFIG_GLOBAL"} {
		t.Setenv(k, "")
		_ = os.Unsetenv(k)
	}
}

// kitWorktree makes a repository and a linked worktree for the fake
// launcher to prepare. git in this test reads none of the person's config.
func kitWorktree(t *testing.T) string {
	t.Helper()
	isolateGit(t)
	repo := filepath.Join(t.TempDir(), "repo")
	wt := filepath.Join(filepath.Dir(repo), "trees", "task")
	for _, args := range [][]string{
		{"-c", "init.defaultBranch=main", "init", "-q", repo},
		{"-C", repo, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-q", "--allow-empty", "-m", "init"},
		{"-C", repo, "worktree", "add", "-q", "-b", "zentri/task", wt, "HEAD"},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return wt
}

// assertTemplateSkills fails unless dir holds every template skill, byte
// for byte, and nothing else.
func assertTemplateSkills(t *testing.T, dir string) {
	t.Helper()
	skills, err := adapters.TemplateSkills()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]byte{}
	for _, f := range skills {
		want[f.Path] = f.Data
	}
	if len(want) == 0 {
		t.Fatal("there are no template skills")
	}
	got := map[string][]byte{}
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		got[filepath.ToSlash(rel)] = b
		return err
	})
	if err != nil {
		t.Fatalf("read the template skills in %s: %v", dir, err)
	}
	if !maps.EqualFunc(got, want, bytes.Equal) {
		t.Fatalf("%s holds %q, want the template skills %q, byte for byte", dir, slices.Sorted(maps.Keys(got)), slices.Sorted(maps.Keys(want)))
	}
}

// assertNoToken fails when a file under dir holds the session token.
func assertNoToken(t *testing.T, dir string) {
	t.Helper()
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(path)
		if err == nil && strings.Contains(string(b), fakeSessionToken) {
			t.Errorf("%s holds the session token", path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestStartPreparesTheClaudeCodeKitWithTheProjectsFailOpen(t *testing.T) {
	for _, tc := range []struct {
		project  string
		id       string
		failOpen bool
	}{
		{"web", projectID, false},
		{"api", "01900000-0000-7000-8000-00000000aa02", true},
	} {
		t.Run(tc.project, func(t *testing.T) {
			h := newHarness(t)
			h.login()
			h.serveNewTask()
			h.launch.worktree = kitWorktree(t)

			out, _, err := h.run("start", "--project", tc.project, prompt)
			if err != nil {
				t.Fatal(err)
			}
			wt := h.launch.worktree
			if !strings.Contains(out, wt) {
				t.Fatalf("stdout does not name the worktree:\n%s", out)
			}
			if !slices.Equal(h.versions, []string{"claude"}) {
				t.Fatalf("asked %q for a version, want claude once", h.versions)
			}
			root := filepath.Join(wt, kit.Dir, "claude-code")
			if want := []string{"--plugin-dir", root, "--settings", filepath.Join(root, "settings.json")}; !slices.Equal(h.launch.prepArgs, want) {
				t.Fatalf("Prepare args = %q, want %q", h.launch.prepArgs, want)
			}
			if h.launch.prepEnv["GIT_CONFIG_KEY_0"] != "core.hooksPath" || h.launch.prepEnv["GIT_CONFIG_VALUE_0"] != filepath.Join(wt, kit.GitHooksDir) {
				t.Fatalf("Prepare env = %v, want core.hooksPath on the Zentri hooks", h.launch.prepEnv)
			}
			info, err := local.ReadSessionInfo(wt)
			if err != nil {
				t.Fatal(err)
			}
			if info.SessionID != sessionID || info.ProjectID != tc.id || info.Server != h.api.srv.URL ||
				info.Agent != kit.Claude || info.BaseCommit == "" {
				t.Fatalf("session.json = %+v", info)
			}
			// edits_fail_open lives outside the worktree, where the agent
			// cannot change it.
			if b, _ := os.ReadFile(local.SessionInfoPath(wt)); strings.Contains(string(b), "edits_fail_open") {
				t.Fatalf("session.json holds edits_fail_open:\n%s", b)
			}
			tokenFile := h.store().TokenPath(sessionID)
			st, err := local.ReadState(tokenFile, sessionID)
			if err != nil || st.EditsFailOpen != tc.failOpen {
				t.Fatalf("state = %+v, %v; want edits_fail_open %v", st, err, tc.failOpen)
			}
			if m := mode(t, local.StatePath(tokenFile)); m != 0o600 || !strings.HasSuffix(local.StatePath(tokenFile), sessionID+".state") {
				t.Fatalf("state file %s has mode %04o", local.StatePath(tokenFile), m)
			}
			if _, err := os.Stat(filepath.Join(root, "settings.json")); err != nil {
				t.Fatalf("the Claude Code kit is missing: %v", err)
			}
			for _, f := range []string{"zentri-adr", "zentri-prd"} {
				if _, err := os.Stat(filepath.Join(root, "skills", f, "SKILL.md")); err != nil {
					t.Fatalf("the Claude Code plugin lacks the %s skill: %v", f, err)
				}
			}
			assertNoToken(t, filepath.Join(wt, kit.Dir))
		})
	}
}

func TestStartRefusesAClaudeCodeItCannotEquip(t *testing.T) {
	for name, tc := range map[string]struct {
		version string
		err     error
		want    string
	}{
		"too old":   {version: "2.1.200 (Claude Code)\n", want: "too old"},
		"not found": {err: errors.New(`exec: "claude": executable file not found in $PATH`), want: "not found"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.login()
			h.serveNewTask()
			h.version, h.versionErr = tc.version, tc.err

			_, _, err := h.run("start", prompt)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to say %q", err, tc.want)
			}
			if len(h.launch.specs) != 0 {
				t.Fatal("zt launched an agent it cannot equip")
			}
			st := h.api.find("POST", "/v1/sessions/"+sessionID+"/status")
			if len(st) != 1 || st[0].Body["status"] != "failed" {
				t.Fatalf("status calls = %+v, want one failed", st)
			}
			for _, p := range []string{h.store().TokenPath(sessionID), local.StatePath(h.store().TokenPath(sessionID))} {
				if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("%s exists: %v", p, err)
				}
			}
		})
	}
}

func TestStartCodexSharesTheProfileInCodexHomeAndAsksForHookTrust(t *testing.T) {
	for name, setup := range map[string]func(h *harness, dir string) string{
		"CODEX_HOME": func(h *harness, dir string) string {
			h.env["CODEX_HOME"] = filepath.Join(dir, "codex")
			h.env["HOME"] = filepath.Join(dir, "home")
			return filepath.Join(dir, "codex")
		},
		"HOME": func(h *harness, dir string) string {
			h.env["HOME"] = filepath.Join(dir, "home")
			return filepath.Join(dir, "home", ".codex")
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.login()
			h.serveNewTask()
			h.launch.worktree = kitWorktree(t)
			codexHome := setup(h, t.TempDir())

			_, errOut, err := h.run("start", "--agent", "codex", prompt)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(errOut, codexTrustNote) || !strings.Contains(errOut, "/hooks") {
				t.Fatalf("stderr lacks the hook trust note:\n%s", errOut)
			}
			if len(h.versions) != 0 {
				t.Fatalf("asked %q for a version; only Claude Code has a version floor", h.versions)
			}
			args := h.launch.prepArgs
			if len(args) != 4 || args[0] != "--profile" || args[1] != "zentri" || args[2] != "-c" ||
				!strings.HasPrefix(args[3], "sandbox_workspace_write.writable_roots=[") || slices.Contains(args, "--dangerously-bypass-hook-trust") {
				t.Fatalf("Prepare args = %q", args)
			}
			if h.launch.prepEnv["CODEX_HOME"] != codexHome {
				t.Fatalf("CODEX_HOME = %q, want %q", h.launch.prepEnv["CODEX_HOME"], codexHome)
			}
			if m := mode(t, filepath.Join(codexHome, kit.CodexProfile)); m != 0o600 {
				t.Fatalf("profile mode %04o, want 0600", m)
			}
			assertNoToken(t, codexHome)
			if info, err := local.ReadSessionInfo(h.launch.worktree); err != nil || info.Agent != kit.Codex {
				t.Fatalf("session.json = %+v, %v", info, err)
			}
		})
	}
}

func TestStartCodexWithoutAHomeFailsBeforeRegistering(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.serveNewTask()
	h.env["CODEX_HOME"] = "relative/codex"

	_, _, err := h.run("start", "--agent", "codex", prompt)
	if err == nil || !strings.Contains(err.Error(), "CODEX_HOME") {
		t.Fatalf("err = %v, want it to name CODEX_HOME", err)
	}
	if reg := h.api.find("POST", "/v1/projects/"+projectID+"/intents"); len(reg) != 0 {
		t.Fatal("zt registered a task it could not launch")
	}
}

func TestStartOpenCodeGetsItsConfigInTheEnvironment(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.serveNewTask()
	h.launch.worktree = kitWorktree(t)

	if _, _, err := h.run("start", "--agent", "opencode", prompt); err != nil {
		t.Fatal(err)
	}
	if want := []string{"--standalone", "--prompt"}; !slices.Equal(h.launch.prepArgs, want) {
		t.Fatalf("Prepare args = %q, want %q", h.launch.prepArgs, want)
	}
	cfg := h.launch.prepEnv["OPENCODE_CONFIG_CONTENT"]
	skills := filepath.Join(h.launch.worktree, kit.Dir, "opencode", "skills")
	if !strings.Contains(cfg, filepath.Join(h.launch.worktree, kit.Dir, "opencode", "plugin")) ||
		!strings.Contains(cfg, `"skills":["`+skills+`"]`) || leak.MatchString(cfg) {
		t.Fatalf("OPENCODE_CONFIG_CONTENT = %s", cfg)
	}
	assertTemplateSkills(t, skills)
	if len(h.versions) != 0 {
		t.Fatalf("asked %q for a version", h.versions)
	}
}

func TestStartOtherAgentsGetTheSessionDirectoryAndNoKit(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.serveNewTask()
	h.launch.worktree = kitWorktree(t)

	if _, _, err := h.run("start", "--agent", "fake-agent --fast", prompt); err != nil {
		t.Fatal(err)
	}
	spec := h.launch.specs[0]
	if !slices.Equal(spec.AgentCommand, []string{"fake-agent", "--fast"}) || spec.Prompt != prompt {
		t.Fatalf("AgentCommand = %q, Prompt = %q", spec.AgentCommand, spec.Prompt)
	}
	if h.launch.prepArgs != nil || len(h.versions) != 0 {
		t.Fatalf("Prepare args = %q, versions asked %q; want neither", h.launch.prepArgs, h.versions)
	}
	entries, err := os.ReadDir(filepath.Join(h.launch.worktree, kit.Dir))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if want := []string{".gitignore", "git-hooks", "session.json"}; !slices.Equal(names, want) {
		t.Fatalf(".zentri holds %q, want %q", names, want)
	}
}

// commitSkill commits body as the repo-local skill zentri/skills/name in
// repo (ADR-0023).
func commitSkill(t *testing.T, repo, name, body string) {
	t.Helper()
	file := filepath.Join(repo, filepath.FromSlash(kit.SkillsDir), name, "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"-C", repo, "add", "-A"},
		{"-C", repo, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-q", "-m", "skill " + name},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
}

// A skill the repository commits reaches the kit zt start writes, and its
// version reaches the registration. A bad one stops zt start before it
// registers anything.
func TestStartCarriesTheRepositorysSkillsIntoTheKit(t *testing.T) {
	isolateGit(t)
	h := newHarness(t)
	h.login()
	h.serveNewTask()
	const style = "---\nname: team-style\ndescription: How this team names things.\n---\n\nName things for what they do.\n"
	commitSkill(t, h.repo, "team-style", style)
	wt := filepath.Join(t.TempDir(), "task")
	if out, err := exec.Command("git", "-C", h.repo, "worktree", "add", "-q", "-b", "zentri/task", wt, "HEAD").CombinedOutput(); err != nil {
		t.Fatalf("git worktree add: %v\n%s", err, out)
	}
	h.launch.worktree = wt

	if _, _, err := h.run("start", prompt); err != nil {
		t.Fatal(err)
	}
	want, err := adapters.WithOverrides([]adapters.File{{Path: "team-style/SKILL.md", Data: []byte(style)}})
	if err != nil {
		t.Fatal(err)
	}
	reg := h.api.find("POST", "/v1/projects/"+projectID+"/intents")
	if len(reg) != 1 || reg[0].Body["skills_version"] != adapters.SkillsVersion(want) {
		t.Fatalf("registrations = %+v, want skills_version %s", reg, adapters.SkillsVersion(want))
	}
	got, err := os.ReadFile(filepath.Join(wt, kit.Dir, "claude-code", "skills", "team-style", "SKILL.md"))
	if err != nil || string(got) != style {
		t.Fatalf("the kit's team-style skill = %q, %v", got, err)
	}

	h2 := newHarness(t)
	h2.login()
	h2.serveNewTask()
	commitSkill(t, h2.repo, "Bad", "---\nname: Bad\ndescription: x\n---\n")
	_, _, err = h2.run("start", prompt)
	if err == nil || !strings.Contains(err.Error(), "zentri/skills: skill Bad/SKILL.md") {
		t.Fatalf("start with a bad skill = %v, want an error naming Bad/SKILL.md", err)
	}
	if reg := h2.api.find("POST", "/v1/projects/"+projectID+"/intents"); len(reg) != 0 {
		t.Fatalf("a bad skill still registered: %+v", reg)
	}
}
