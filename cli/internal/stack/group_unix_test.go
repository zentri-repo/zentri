// SPDX-License-Identifier: Apache-2.0

//go:build unix

package stack

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A Ctrl-C in the terminal goes to zt's whole process group. docker must hear
// of it only through its context, so that a cleanup runs to its end.
func TestSystemDockerRunsInItsOwnGroupAndStopsWithItsContext(t *testing.T) {
	dir := t.TempDir()
	script := "#!/bin/sh\ntrap 'echo interrupted; exit 1' INT\necho group $(ps -o pgid= -p $$)\nwhile :; do sleep 0.1; done\n"
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(script), 0o700); err != nil { //nolint:gosec // G306: it must be executable.
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	r, w := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := SystemDocker(ctx, w)
		_ = w.Close()
		done <- err
	}()
	first := make([]byte, 64)
	n, err := r.Read(first)
	if err != nil {
		t.Fatal(err)
	}
	fields := strings.Fields(string(first[:n]))
	if len(fields) != 2 || fields[0] != "group" {
		t.Fatalf("docker printed %q", first[:n])
	}
	if ours := syscall.Getpgrp(); fields[1] == strconv.Itoa(ours) {
		t.Fatalf("docker shares zt's process group %d", ours)
	}
	cancel()
	rest, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil || !strings.Contains(string(rest), "interrupted") {
		t.Fatalf("err = %v, docker printed %q", err, rest)
	}
}
