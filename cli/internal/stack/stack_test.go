// SPDX-License-Identifier: Apache-2.0

package stack

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// fakeDocker records each command. A command that starts with a key of fail
// fails with its error.
type fakeDocker struct {
	calls []string
	fail  map[string]error
}

func (f *fakeDocker) run(_ context.Context, out io.Writer, args ...string) error {
	line := strings.Join(args, " ")
	f.calls = append(f.calls, line)
	for prefix, err := range f.fail {
		if strings.HasPrefix(line, prefix) {
			_, _ = io.WriteString(out, "details from docker\n")
			return err
		}
	}
	return nil
}

func newStack(t *testing.T) (Stack, *fakeDocker) {
	t.Helper()
	// A new machine has no volume.
	f := &fakeDocker{fail: map[string]error{"volume inspect": errors.New("no such volume")}}
	return Stack{Dir: filepath.Join(t.TempDir(), "stack"), Project: "zentri-test", Docker: f.run}, f
}

func settings(t *testing.T, s Stack) map[string]string {
	t.Helper()
	lines, err := s.env()
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]string{}
	for _, l := range lines {
		if k, v, ok := strings.Cut(l, "="); ok {
			m[k] = v
		}
	}
	return m
}

func TestWriteKeepsSettingsAndChangesTheImage(t *testing.T) {
	s, _ := newStack(t)
	if s.Exists() {
		t.Fatal("the stack exists before Write")
	}
	if err := s.Write(t.Context(), "img:1"); err != nil {
		t.Fatal(err)
	}
	first := settings(t, s)
	if first["ZENTRI_IMAGE"] != "img:1" || len(first["POSTGRES_PASSWORD"]) != 48 || first["POSTGRES_PASSWORD"] == first["ZENTRI_APP_DB_PASSWORD"] {
		t.Fatal("the settings lack the image or two random passwords")
	}
	if err := s.Write(t.Context(), "img:2"); err != nil {
		t.Fatal(err)
	}
	second := settings(t, s)
	if second["ZENTRI_IMAGE"] != "img:2" {
		t.Fatalf("image = %q after the second Write", second["ZENTRI_IMAGE"])
	}
	delete(first, "ZENTRI_IMAGE")
	for k, v := range first {
		if second[k] != v {
			t.Errorf("%s changed on the second Write", k)
		}
	}
	for _, name := range []string{composeFile, "postgres/init"} {
		if _, err := os.Stat(filepath.Join(s.Dir, name)); err != nil {
			t.Error(err)
		}
	}
	if runtime.GOOS != "windows" {
		for name, want := range map[string]os.FileMode{".": 0o700, envFile: 0o600} {
			fi, err := os.Stat(filepath.Join(s.Dir, name))
			if err != nil {
				t.Fatal(err)
			}
			if fi.Mode().Perm() != want {
				t.Errorf("%s has mode %o, want %o", name, fi.Mode().Perm(), want)
			}
		}
	}
}

// New random passwords cannot open a database that an older stack made.
func TestWriteRefusesADatabaseWithNoSettings(t *testing.T) {
	s, f := newStack(t)
	f.fail = nil // the volume exists
	if err := s.Write(t.Context(), "img"); !errors.Is(err, ErrOrphanedData) {
		t.Fatalf("err = %v, want ErrOrphanedData", err)
	}
	if s.Exists() {
		t.Fatal("Write left settings that cannot open the database")
	}
	if err := s.Delete(t.Context()); err != nil {
		t.Fatalf("Delete of the orphaned data: %v", err)
	}
	if !slices.ContainsFunc(f.calls, func(c string) bool { return strings.HasSuffix(c, "down -v --remove-orphans") }) {
		t.Fatalf("Delete did not remove the volume: %q", f.calls)
	}
}

func TestDeleteRemovesDataAndFilesAndMayRepeat(t *testing.T) {
	s, f := newStack(t)
	if err := s.Write(t.Context(), "img"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := s.Delete(t.Context()); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(s.Dir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("the folder is still there: %v", err)
		}
	}
	// A failed delete keeps the settings, which hold the database password.
	if err := s.Write(t.Context(), "img"); err != nil {
		t.Fatal(err)
	}
	f.fail["compose"] = errors.New("exit status 1")
	if err := s.Delete(t.Context()); err == nil || !s.Exists() {
		t.Fatalf("err = %v, settings kept = %v", err, s.Exists())
	}
}

func TestReadySaysWhatToFix(t *testing.T) {
	for _, tc := range []struct {
		name, command string
		err           error
		want          string
	}{
		{"missing", "info", &exec.Error{Name: "docker", Err: exec.ErrNotFound}, "docker is not installed"},
		{"stopped", "info", errors.New("exit status 1"), "start Docker"},
		{"old", "compose version", errors.New("exit status 1"), "no Compose v2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, f := newStack(t)
			f.fail = map[string]error{tc.command: tc.err}
			if err := s.Ready(t.Context()); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
	s, _ := newStack(t)
	if err := s.Ready(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestFreePortSkipsATakenOne(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	taken := l.Addr().(*net.TCPAddr).Port
	got, err := freePort(taken)
	if err != nil {
		t.Fatal(err)
	}
	if got == taken || got == 0 {
		t.Fatalf("freePort(%d) = %d", taken, got)
	}
}

// A variable in the person's shell would win over the stack's own .env.
func TestSystemDockerDropsStackVariables(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake docker is a shell script")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte("#!/bin/sh\n/usr/bin/env\n"), 0o700); err != nil { //nolint:gosec // G306: it must be executable.
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("ZENTRI_IMAGE", "other")
	t.Setenv("POSTGRES_PASSWORD", "other")
	t.Setenv("COMPOSE_PROFILES", "other")
	t.Setenv("DOCKER_HOST", "unix:///kept")
	var out bytes.Buffer
	if err := SystemDocker(t.Context(), &out); err != nil {
		t.Fatal(err)
	}
	if s := out.String(); strings.Contains(s, "=other") || !strings.Contains(s, "DOCKER_HOST=unix:///kept") {
		t.Fatalf("docker saw:\n%s", s)
	}
}
