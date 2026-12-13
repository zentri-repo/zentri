// SPDX-License-Identifier: Apache-2.0

// Package stack runs a coordinator on this machine with Docker Compose, from
// the Compose file embedded in zt.
package stack

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"zentri.dev/zentri/deploy"
)

// Docker runs the docker CLI with args and writes what it prints to out.
type Docker func(ctx context.Context, out io.Writer, args ...string) error

// Stack is one Compose project, whose files live in Dir.
type Stack struct {
	Dir     string
	Project string
	Docker  Docker
}

const (
	composeFile = "docker-compose.yml"
	envFile     = ".env"
	imageKey    = "ZENTRI_IMAGE"
	portKey     = "ZENTRI_PORT"
)

// ErrOrphanedData means the project's database outlived its settings, and
// with them the only copy of its password.
var ErrOrphanedData = errors.New("the database of an earlier coordinator is still here, but its settings are gone")

// SystemDocker runs docker from PATH. The stack's settings come only from its
// own .env: Compose would let a variable in the person's shell win over it.
func SystemDocker(ctx context.Context, out io.Writer, args ...string) error {
	cmd := exec.CommandContext(ctx, "docker", args...) //nolint:gosec // G204: fixed docker subcommands from this package.
	cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return slices.ContainsFunc([]string{"ZENTRI_", "POSTGRES_", "COMPOSE_", "OLLAMA_", "OTEL_"}, func(prefix string) bool {
			return strings.HasPrefix(kv, prefix)
		})
	})
	cmd.Stdout, cmd.Stderr = out, out
	ownGroup(cmd)
	cmd.WaitDelay = 10 * time.Second
	return cmd.Run()
}

// Ready reports whether Docker and Compose v2 answer.
func (s Stack) Ready(ctx context.Context) error {
	var out bytes.Buffer
	if err := s.Docker(ctx, &out, "info", "--format", "{{.ServerVersion}}"); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return errors.New("docker is not installed; install Docker Desktop (https://docs.docker.com/get-started/get-docker/) or Docker Engine, then run this again")
		}
		return fmt.Errorf("docker does not answer; start Docker, then run this again: %w%s", err, tail(out.String()))
	}
	out.Reset()
	if err := s.Docker(ctx, &out, "compose", "version"); err != nil {
		return fmt.Errorf("docker has no Compose v2; install the docker compose plugin: %w%s", err, tail(out.String()))
	}
	return nil
}

// Exists reports whether Write has made this stack before.
func (s Stack) Exists() bool {
	_, err := os.Stat(filepath.Join(s.Dir, envFile))
	return err == nil
}

// Write puts the Compose files in Dir and points them at image. The first
// call picks free ports and random passwords; later calls keep them.
func (s Stack) Write(ctx context.Context, image string) error {
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	if err := fs.WalkDir(deploy.Compose, ".", func(name string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		dest := filepath.Join(s.Dir, filepath.FromSlash(name))
		if name == "." {
			return nil
		}
		if e.IsDir() {
			if err := os.MkdirAll(dest, 0o750); err != nil {
				return err
			}
			// The database container runs the init scripts as its own user.
			return os.Chmod(dest, 0o755) //nolint:gosec // G302: no secret, and Dir itself is 0700.
		}
		data, err := deploy.Compose.ReadFile(name)
		if err != nil {
			return err
		}
		if err := os.WriteFile(dest, data, 0o600); err != nil {
			return err
		}
		return os.Chmod(dest, 0o755) //nolint:gosec // G302: as above.
	}); err != nil {
		return fmt.Errorf("write the Compose files: %w", err)
	}

	lines, err := s.env()
	if errors.Is(err, fs.ErrNotExist) {
		if s.Docker(ctx, io.Discard, "volume", "inspect", s.Project+"_postgres-data") == nil {
			return ErrOrphanedData
		}
		lines, err = newEnv()
	}
	if err != nil {
		return err
	}
	lines = slices.DeleteFunc(lines, func(l string) bool { return strings.HasPrefix(l, imageKey+"=") })
	lines = append(lines, imageKey+"="+image)
	path := filepath.Join(s.Dir, envFile)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (s Stack) env() ([]string, error) {
	data, err := os.ReadFile(filepath.Join(s.Dir, envFile))
	if err != nil {
		return nil, err
	}
	return strings.Split(strings.TrimRight(string(data), "\n"), "\n"), nil
}

func newEnv() ([]string, error) {
	server, err := freePort(8080)
	if err != nil {
		return nil, err
	}
	db, err := freePort(5432)
	if err != nil {
		return nil, err
	}
	return []string{
		"# Written by zt. Add any setting from deploy/.env.example, then run zt again.",
		portKey + "=" + strconv.Itoa(server),
		"POSTGRES_PORT=" + strconv.Itoa(db),
		"POSTGRES_PASSWORD=" + password(),
		"ZENTRI_APP_DB_PASSWORD=" + password(),
	}, nil
}

func password() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b) // never fails
	return hex.EncodeToString(b)
}

// freePort returns want when nothing on this machine uses it, else a port the
// system picks.
func freePort(want int) (int, error) {
	if c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(want)), time.Second); err == nil {
		_ = c.Close()
		want = 0
	}
	l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(want)))
	if err != nil && want != 0 {
		l, err = net.Listen("tcp", "127.0.0.1:0")
	}
	if err != nil {
		return 0, fmt.Errorf("find a free port: %w", err)
	}
	defer func() { _ = l.Close() }()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// URL is where the coordinator listens, on loopback only.
func (s Stack) URL() (string, error) {
	lines, err := s.env()
	if err != nil {
		return "", err
	}
	for _, l := range lines {
		if port, ok := strings.CutPrefix(l, portKey+"="); ok {
			return "http://127.0.0.1:" + strings.TrimSpace(port), nil
		}
	}
	return "", fmt.Errorf("%s sets no %s", filepath.Join(s.Dir, envFile), portKey)
}

// Up starts the stack and waits until the coordinator is ready.
func (s Stack) Up(ctx context.Context) error {
	if err := s.compose(ctx, "up", "-d", "--no-build"); err != nil {
		return fmt.Errorf("start the coordinator: %w", err)
	}
	url, err := s.URL()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	hc := &http.Client{Timeout: 2 * time.Second}
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url+"/readyz", nil)
		if err != nil {
			return err
		}
		if res, err := hc.Do(req); err == nil {
			_ = res.Body.Close()
			if res.StatusCode == http.StatusOK {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("the coordinator at %s did not become ready; see: docker compose -p %s logs server", url, s.Project)
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// Logs returns the coordinator's output, which holds its bootstrap token.
// Never print it.
func (s Stack) Logs(ctx context.Context) (io.Reader, error) {
	var out bytes.Buffer
	if err := s.Docker(ctx, &out, s.args("logs", "--no-color", "server")...); err != nil {
		return nil, fmt.Errorf("read the coordinator's output: %w", err)
	}
	return &out, nil
}

// Stop stops the stack and keeps its data.
func (s Stack) Stop(ctx context.Context) error { return s.compose(ctx, "down") }

// Delete stops the stack and deletes its data and its files.
func (s Stack) Delete(ctx context.Context) error {
	// Compose needs the files, which may be gone while the volume is not.
	if !s.Exists() {
		if err := s.Write(ctx, "unused"); err != nil && !errors.Is(err, ErrOrphanedData) {
			return err
		}
	}
	if err := s.compose(ctx, "down", "-v", "--remove-orphans"); err != nil {
		return err
	}
	return os.RemoveAll(s.Dir)
}

func (s Stack) args(args ...string) []string {
	return append([]string{"compose", "-p", s.Project, "-f", filepath.Join(s.Dir, composeFile)}, args...)
}

func (s Stack) compose(ctx context.Context, args ...string) error {
	var out bytes.Buffer
	if err := s.Docker(ctx, &out, s.args(args...)...); err != nil {
		return fmt.Errorf("docker compose %s: %w%s", args[0], err, tail(out.String()))
	}
	return nil
}

// tail is the last lines of out, on lines of their own.
func tail(out string) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) > 8 {
		lines = lines[len(lines)-8:]
	}
	if s := strings.Join(lines, "\n  "); s != "" {
		return "\n  " + s
	}
	return ""
}
