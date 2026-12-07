// SPDX-License-Identifier: Apache-2.0

package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"zentri.dev/zentri/cli/internal/sandbox"
)

func TestKitRenderWritesTheManagedKitAndTheMarker(t *testing.T) {
	h := newHarness(t)
	out := filepath.Join(t.TempDir(), "root")
	stdout, _, err := h.run("kit", "render", "--target", "sandbox", "--agent", "claude-code", "--out", out)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		filepath.Join(out, "etc", "claude-code", ".claude", "skills", "zentri-adr", "SKILL.md"),
		filepath.Join(out, "etc", "claude-code", ".claude", "skills", "zentri-implement", "SKILL.md"),
		filepath.Join(out, "etc", "claude-code", ".claude", "skills", "zentri-plan", "SKILL.md"),
		filepath.Join(out, "etc", "claude-code", ".claude", "skills", "zentri-prd", "SKILL.md"),
		filepath.Join(out, "etc", "claude-code", ".claude", "skills", "zentri-review", "SKILL.md"),
		filepath.Join(out, "etc", "claude-code", "managed-mcp.json"),
		filepath.Join(out, "etc", "claude-code", "managed-settings.json"),
		filepath.Join(out, "etc", "zentri", "sandbox"),
	}
	if got := slices.Sorted(slices.Values(strings.Fields(stdout))); !slices.Equal(got, want) {
		t.Fatalf("printed %q, want %q", got, want)
	}
	for _, p := range want {
		if m := mode(t, p); m != 0o644 {
			t.Errorf("%s has mode %o", p, m)
		}
		if m := mode(t, filepath.Dir(p)); m != 0o755 {
			t.Errorf("%s has mode %o", filepath.Dir(p), m)
		}
	}
	marker := sandbox.Marker{Path: filepath.Join(out, "etc", "zentri", "sandbox"), Owner: os.Getuid()}
	if ok, err := marker.Detect(); !ok || err != nil {
		t.Fatalf("the rendered marker is not trusted: %v, %v", ok, err)
	}
}

// TestKitRenderWritesTheTemplateSkillsWhereEachAgentReadsThem renders each
// sandbox kit and checks the skill files on disk against the one source.
func TestKitRenderWritesTheTemplateSkillsWhereEachAgentReadsThem(t *testing.T) {
	for agent, dir := range map[string]string{
		"claude-code": "etc/claude-code/.claude/skills",
		"codex":       "etc/codex/skills",
		"opencode":    "etc/opencode/zentri/skills",
	} {
		t.Run(agent, func(t *testing.T) {
			h := newHarness(t)
			out := t.TempDir()
			if _, _, err := h.run("kit", "render", "--target", "sandbox", "--agent", agent, "--out", out); err != nil {
				t.Fatal(err)
			}
			assertTemplateSkills(t, filepath.Join(out, filepath.FromSlash(dir)))
		})
	}
}

func TestKitRenderForTheStubWritesOnlyTheMarker(t *testing.T) {
	h := newHarness(t)
	out := t.TempDir()
	if _, _, err := h.run("kit", "render", "--target", "sandbox", "--agent", "stub", "--out", out); err != nil {
		t.Fatal(err)
	}
	var files []string
	_ = filepath.WalkDir(out, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(out, p)
			files = append(files, filepath.ToSlash(rel))
		}
		return err
	})
	if !slices.Equal(files, []string{"etc/zentri/sandbox"}) {
		t.Fatalf("files = %v", files)
	}
}

func TestKitRenderRefusesBadInput(t *testing.T) {
	h := newHarness(t)
	out := t.TempDir()
	for name, args := range map[string][]string{
		"other target":  {"--target", "host", "--agent", "codex", "--out", out},
		"unknown agent": {"--target", "sandbox", "--agent", "cursor", "--out", out},
		"no out":        {"--target", "sandbox", "--agent", "codex"},
	} {
		if _, _, err := h.run(append([]string{"kit", "render"}, args...)...); err == nil {
			t.Errorf("%s: kit render succeeded", name)
		}
	}
	link := filepath.Join(out, "etc", "zentri", "sandbox")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.run("kit", "render", "--target", "sandbox", "--agent", "stub", "--out", out); err == nil {
		t.Error("kit render wrote through a symlink")
	}
	if _, err := os.Lstat(target); err == nil {
		t.Error("the symlink's target exists")
	}
}
