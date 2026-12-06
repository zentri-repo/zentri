// SPDX-License-Identifier: Apache-2.0

package launcher

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestMain lets the test binary stand in for the openshell CLI. With
// ZENTRI_FAKE_OPENSHELL set to a directory, the binary runs fakeOpenShell
// instead of the tests.
func TestMain(m *testing.M) {
	if dir := os.Getenv("ZENTRI_FAKE_OPENSHELL"); dir != "" {
		os.Exit(fakeOpenShell(dir, os.Args[1:]))
	}
	os.Exit(m.Run())
}

// fakeCall is one openshell call as the fake logs it.
type fakeCall struct {
	Args []string `json:"args"`
	Env  []string `json:"env"`
}

// fakeOpenShell mimics the openshell v0.1.10 commands that the launcher
// runs, in dir:
//
//   - log.jsonl gets one fakeCall per call.
//   - fail-<subcommand> makes that subcommand print the file to stderr and
//     exit 1. The subcommand of --version is "version".
//   - version overrides the --version output.
//   - sandboxes/<name> holds a sandbox's phase.
//   - fs/<path> is the sandbox's file system.
//   - policy.yaml is a copy of the policy that create got.
//   - home.bundle is what exec of git bundle create writes to the
//     sandbox's SandboxHomeBundle.
//   - status is what exec of git status prints; without it, git status
//     prints nothing.
//   - push.status is the result that a push sandbox (one that runs
//     zentri sandbox push) leaves at SandboxPushStatus. Such a sandbox is
//     Completed as soon as it is created, or in the phase that push.phase
//     names; without push.status it leaves nothing.
//
// download hands over a symlink or a directory in the sandbox as one, the
// worst that a real download could do with what an agent left.
func fakeOpenShell(dir string, args []string) int {
	logCall(dir, args)
	sub := "version"
	if len(args) >= 2 && args[0] == "sandbox" {
		sub = args[1]
	}
	if msg, err := os.ReadFile(filepath.Join(dir, "fail-"+sub)); err == nil {
		fmt.Fprint(os.Stderr, string(msg))
		return 1
	}
	if err := fakeRun(dir, sub, args); err != nil {
		fmt.Fprintf(os.Stderr, "Error: × %v\n", err)
		return 1
	}
	return 0
}

func logCall(dir string, args []string) {
	line, _ := json.Marshal(fakeCall{Args: args, Env: os.Environ()})
	f, err := os.OpenFile(filepath.Join(dir, "log.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		panic(err)
	}
	defer f.Close()
	if _, err := f.Write(append(line, '\n')); err != nil {
		panic(err)
	}
}

var errFakeNotFound = errors.New(`code: 'Some requested entity was not found', message: "sandbox not found"`)

func fakeRun(dir, sub string, args []string) error {
	if sub == "version" {
		out := "openshell 0.1.10"
		if b, err := os.ReadFile(filepath.Join(dir, "version")); err == nil {
			out = strings.TrimSpace(string(b))
		}
		fmt.Println(out)
		return nil
	}
	rest := args[2:]
	name := ""
	if sub == "create" {
		name = flagValue(rest, "--name")
	} else {
		pos := positional(rest)
		if len(pos) == 0 {
			return errors.New("no sandbox name")
		}
		name = pos[0]
	}
	state := filepath.Join(dir, "sandboxes", name)
	phase, err := os.ReadFile(state)
	exists := err == nil
	if !exists && sub != "create" && sub != "delete" {
		return errFakeNotFound
	}
	sandboxFile := func(p string) string { return filepath.Join(dir, "fs", filepath.FromSlash(p)) }

	switch sub {
	case "create":
		if exists {
			return errors.New("sandbox already exists")
		}
		if err := copyFile(flagValue(rest, "--policy"), filepath.Join(dir, "policy.yaml")); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(state), 0o700); err != nil {
			return err
		}
		fmt.Fprintln(os.Stderr, "Created sandbox", name)
		fmt.Printf("{\"name\":%q,\"phase\":\"Ready\"}\n", name)
		argv := rest[slices.Index(rest, "--")+1:]
		if len(argv) > 2 && argv[1] == "sandbox" && argv[2] == "push" {
			if b, err := os.ReadFile(filepath.Join(dir, "push.status")); err == nil {
				if err := os.MkdirAll(filepath.Dir(sandboxFile(SandboxPushStatus)), 0o700); err != nil {
					return err
				}
				if err := os.WriteFile(sandboxFile(SandboxPushStatus), b, 0o600); err != nil {
					return err
				}
			}
			phase := []byte("Completed")
			if b, err := os.ReadFile(filepath.Join(dir, "push.phase")); err == nil {
				phase = b
			}
			return os.WriteFile(state, phase, 0o600)
		}
		return os.WriteFile(state, []byte("Ready"), 0o600)
	case "get":
		fmt.Printf("{\"name\":%q,\"phase\":%q,\"exit_code\":null}\n", name, strings.TrimSpace(string(phase)))
		return nil
	case "upload":
		pos := positional(rest)
		return copyFile(pos[1], sandboxFile(pos[2]))
	case "download":
		pos := positional(rest)
		if !strings.HasPrefix(pos[1], SandboxRoot+"/") {
			return fmt.Errorf("sandbox source path %s is outside the sandbox workspace (/sandbox)", pos[1])
		}
		dest := pos[2]
		if fi, err := os.Stat(dest); err == nil && fi.IsDir() {
			dest = filepath.Join(dest, filepath.Base(pos[1]))
		}
		return download(sandboxFile(pos[1]), dest)
	case "exec":
		if p := strings.TrimSpace(string(phase)); p != "Ready" {
			return fmt.Errorf("sandbox '%s' is not ready (phase: %s); wait for it to reach Ready state", name, p)
		}
		argv := rest[slices.Index(rest, "--")+1:]
		switch {
		case argv[0] == SandboxGit && slices.Contains(argv, "bundle"):
			return copyFile(filepath.Join(dir, "home.bundle"), sandboxFile(SandboxHomeBundle))
		case argv[0] == SandboxGit && slices.Contains(argv, "status"):
			b, err := os.ReadFile(filepath.Join(dir, "status"))
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			_, _ = os.Stdout.Write(b)
			return err
		case argv[0] == SandboxTmux:
			_, err := io.Copy(os.Stdout, os.Stdin)
			return err
		}
		return fmt.Errorf("fake exec does not know %v", argv)
	case "delete":
		if !exists {
			fmt.Println("already deleted")
			return nil
		}
		fmt.Println("deletion accepted; cleanup is pending")
		return os.Remove(state)
	}
	return fmt.Errorf("fake openshell does not know sandbox %s", sub)
}

// flagValue returns the value after flag, before any "--".
func flagValue(args []string, flag string) string {
	for i, a := range args {
		if a == "--" {
			break
		}
		if a == flag && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

// positional returns the arguments before "--" that are no flag and no
// flag's value. Only the flags that the launcher passes take a value.
func positional(args []string) []string {
	withValue := map[string]bool{"--name": true, "--from": true, "--policy": true, "--provider": true, "--env": true, "--output": true, "-o": true}
	var pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			return pos
		case withValue[a]:
			i++
		case strings.HasPrefix(a, "-"):
		default:
			pos = append(pos, a)
		}
	}
	return pos
}

// download copies src to dest as openshell download does, keeping a
// symlink a symlink and a directory a directory.
func download(src, dest string) error {
	fi, err := os.Lstat(src)
	switch {
	case err != nil:
		return err
	case fi.Mode()&fs.ModeSymlink != 0:
		target, err := os.Readlink(src)
		if err != nil {
			return err
		}
		return os.Symlink(target, dest)
	case fi.IsDir():
		return os.Mkdir(dest, 0o700)
	}
	return copyFile(src, dest)
}

// copyFile copies src to dest with src's mode, as openshell upload and
// download do.
func copyFile(src, dest string) error {
	fi, err := os.Stat(src)
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%s: %w", src, fs.ErrInvalid)
	}
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return err
	}
	return os.WriteFile(dest, b, fi.Mode().Perm())
}
