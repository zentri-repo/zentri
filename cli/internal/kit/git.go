// SPDX-License-Identifier: Apache-2.0

package kit

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// GitHooksDir is where a worktree's Zentri git hooks live.
const GitHooksDir = ".zentri/git-hooks"

// clientHooks are the hooks git runs in a working tree (githooks(5)). Zentri
// writes one script for each, so pointing core.hooksPath at its own
// directory hides none of the repository's hooks.
var clientHooks = []string{
	"applypatch-msg", "pre-applypatch", "post-applypatch",
	"pre-commit", "pre-merge-commit", "prepare-commit-msg", "commit-msg", "post-commit",
	"pre-rebase", "post-checkout", "post-merge", "pre-push", "pre-auto-gc", "post-rewrite",
	"sendemail-validate", "post-index-change", "reference-transaction",
	"p4-changelist", "p4-prepare-changelist", "p4-post-changelist", "p4-pre-submit",
}

// Git is what InstallGitHooks set up.
type Git struct {
	// HooksPath is core.hooksPath as it was before Zentri's override, with
	// a leading ~ expanded; empty when it was unset.
	HooksPath string
	// Env points core.hooksPath at the Zentri hooks for git run in the
	// agent's environment.
	Env map[string]string
}

// InstallGitHooks writes the worktree's git hooks. Each runs the hook git
// would have run without Zentri, with the same arguments, stdin and exit
// code. pre-commit then runs `<exe> hook git pre-commit`, which warns about
// staged files that another session holds and never blocks the commit.
// getenv is the environment of the agent's launcher, whose GIT_CONFIG_*
// variables the returned Env keeps.
func InstallGitHooks(ctx context.Context, worktree, exe string, getenv func(string) string) (Git, error) {
	env, err := gitConfigEnv(getenv, filepath.Join(worktree, GitHooksDir))
	if err != nil {
		return Git{}, err
	}
	hooksPath, err := gitOptional(ctx, worktree, "config", "--type=path", "--get", "core.hooksPath")
	if err != nil {
		return Git{}, err
	}
	original, err := originalHooksDir(ctx, worktree, hooksPath)
	if err != nil {
		return Git{}, err
	}
	dir := filepath.Join(worktree, GitHooksDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Git{}, fmt.Errorf("kit: %w", err)
	}
	for _, name := range clientHooks {
		if err := writeFile(filepath.Join(dir, name), []byte(hookScript(name, original, exe)), 0o700); err != nil {
			return Git{}, err
		}
	}
	return Git{HooksPath: hooksPath, Env: env}, nil
}

// originalHooksDir is the directory git would have taken hooks from: the
// configured core.hooksPath, relative to the worktree top when relative,
// else the hooks directory of the repository's common git dir.
func originalHooksDir(ctx context.Context, worktree, hooksPath string) (string, error) {
	switch {
	case hooksPath == "":
		common, err := gitOutput(ctx, worktree, "rev-parse", "--path-format=absolute", "--git-common-dir")
		if err != nil {
			return "", err
		}
		return filepath.Join(common, "hooks"), nil
	case filepath.IsAbs(hooksPath):
		return filepath.Clean(hooksPath), nil
	}
	return filepath.Join(worktree, hooksPath), nil
}

// hookScript runs the original hook named name from dir. Only pre-commit
// does more.
func hookScript(name, dir, exe string) string {
	var b strings.Builder
	b.WriteString("#!/bin/sh\n# SPDX-License-Identifier: Apache-2.0\n")
	fmt.Fprintf(&b, "# Written by zentri when it launched this session. It runs the %s hook\n", name)
	b.WriteString("# that git would have run without Zentri.\n")
	fmt.Fprintf(&b, "hook=%s\n", shellQuote(filepath.Join(dir, name)))
	if name != "pre-commit" {
		b.WriteString("if [ -x \"$hook\" ]; then exec \"$hook\" \"$@\"; fi\nexit 0\n")
		return b.String()
	}
	b.WriteString("if [ -x \"$hook\" ]; then \"$hook\" \"$@\" || exit $?; fi\n")
	b.WriteString("# Zentri only warns about files that another session holds.\n")
	fmt.Fprintf(&b, "%s hook git pre-commit </dev/null\nexit 0\n", shellQuote(exe))
	return b.String()
}

// gitConfigEnv adds core.hooksPath=dir to the GIT_CONFIG_* list in getenv's
// environment, keeping the entries already there.
func gitConfigEnv(getenv func(string) string, dir string) (map[string]string, error) {
	n := 0
	if s := getenv("GIT_CONFIG_COUNT"); s != "" {
		var err error
		if n, err = strconv.Atoi(s); err != nil || n < 0 {
			return nil, fmt.Errorf("kit: GIT_CONFIG_COUNT %q is not a count", s)
		}
	}
	env := make(map[string]string, 2*n+3)
	for i := range n {
		key := "GIT_CONFIG_KEY_" + strconv.Itoa(i)
		if getenv(key) == "" {
			return nil, fmt.Errorf("kit: GIT_CONFIG_COUNT is %d, but %s is unset", n, key)
		}
		env[key] = getenv(key)
		env["GIT_CONFIG_VALUE_"+strconv.Itoa(i)] = getenv("GIT_CONFIG_VALUE_" + strconv.Itoa(i))
	}
	env["GIT_CONFIG_COUNT"] = strconv.Itoa(n + 1)
	env["GIT_CONFIG_KEY_"+strconv.Itoa(n)] = "core.hooksPath"
	env["GIT_CONFIG_VALUE_"+strconv.Itoa(n)] = dir
	return env, nil
}

// shellQuote quotes s for sh.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// gitOutput runs git -C dir and returns its output without the final newline.
func gitOutput(ctx context.Context, dir string, args ...string) (string, error) {
	out, err := gitBytes(ctx, dir, args...)
	return strings.TrimSuffix(string(out), "\n"), err
}

// gitBytes runs git in dir and returns its output as is.
func gitBytes(ctx context.Context, dir string, args ...string) ([]byte, error) {
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...) //nolint:gosec // G204: fixed git subcommands from this package.
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return nil, fmt.Errorf("kit: git %s: %w: %s", args[0], err, msg)
		}
		return nil, fmt.Errorf("kit: git %s: %w", args[0], err)
	}
	return stdout.Bytes(), nil
}

// gitOptional is gitOutput for a git config lookup, where exit status 1
// means the key is unset.
func gitOptional(ctx context.Context, dir string, args ...string) (string, error) {
	out, err := gitOutput(ctx, dir, args...)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return "", nil
	}
	return out, err
}
