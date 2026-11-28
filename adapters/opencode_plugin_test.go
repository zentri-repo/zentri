// SPDX-License-Identifier: Apache-2.0

package adapters_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"zentri.dev/zentri/adapters"
)

// The stand-in zentri for the plugin test. It logs "<cwd>|<args>|<stdin>"
// and answers the way ZENTRI_FAKE_MODE says.
const fakeHook = `#!/bin/sh
{ printf '%s|%s|' "$(pwd -P)" "$*"; cat; printf '\n'; } >> "$ZENTRI_FAKE_LOG"
case "$ZENTRI_FAKE_MODE" in
allow) printf '{"decision":"allow","context":"from %s"}\n' "$3" ;;
deny) printf '{"decision":"deny","reason":"bob holds a.txt. Do not write it another way."}\n' ;;
fail) echo boom >&2; exit 3 ;;
junk) echo 'not json' ;;
esac
`

// TestOpenCodePluginGuardsEditsAndPassesOnNotices loads the rendered plugin
// in Node with a stand-in @opencode/plugin and drives its hooks the way
// OpenCode calls them (testdata/opencode_driver.mjs).
func TestOpenCodePluginGuardsEditsAndPassesOnNotices(t *testing.T) {
	node := nodeWithTypeStripping(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	write := func(rel, data string, mode os.FileMode) string {
		t.Helper()
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), mode); err != nil {
			t.Fatal(err)
		}
		return p
	}
	exe := write(`it's a "bin" $HOME/zentri`, fakeHook, 0o700)
	files, err := adapters.OpenCodePlugin(exe)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		write("plugin/"+f.Path, string(f.Data), 0o600)
	}
	write("package.json", `{"type":"module"}`, 0o600)
	write("node_modules/@opencode/plugin/package.json", `{"name":"@opencode/plugin","type":"module","exports":"./index.js"}`, 0o600)
	write("node_modules/@opencode/plugin/index.js", "export const Plugin = { define: (plugin) => plugin }\n", 0o600)
	work := filepath.Join(root, "work")
	if err := os.Mkdir(work, 0o700); err != nil {
		t.Fatal(err)
	}
	driver, err := filepath.Abs(filepath.Join("testdata", "opencode_driver.mjs"))
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, node, driver, filepath.Join(root, "plugin"), work, filepath.Join(root, "calls.log"), exe)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + root,
		"ZENTRI_FAKE_LOG=" + filepath.Join(root, "calls.log"),
		"NODE_NO_WARNINGS=1",
	}
	out, err := cmd.CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("the plugin driver failed: %v\n%s", err, out)
	}
}

// nodeWithTypeStripping finds a Node that runs TypeScript as is, which
// needs 22.18 or later; it skips the test otherwise.
func nodeWithTypeStripping(t *testing.T) string {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	out, err := exec.Command(node, "--version").Output()
	if err != nil {
		t.Skipf("node --version: %v", err)
	}
	parts := strings.SplitN(strings.TrimPrefix(strings.TrimSpace(string(out)), "v"), ".", 3)
	if len(parts) < 2 {
		t.Skipf("cannot read the node version %q", out)
	}
	major, err1 := strconv.Atoi(parts[0])
	minor, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || major < 22 || (major == 22 && minor < 18) {
		t.Skipf("node %s cannot strip TypeScript types", strings.TrimSpace(string(out)))
	}
	return node
}
