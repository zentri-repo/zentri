// SPDX-License-Identifier: Apache-2.0

package launcher

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// realTmuxScript runs the real tmux on a private server socket, without the
// user's config, so the test never touches the user's sessions.
const realTmuxScript = `#!/bin/sh
exec "$ZENTRI_TEST_TMUX" -f /dev/null -S "$ZENTRI_TEST_SOCKET" "$@"
`

// TestRealTmux proves the argv the fake tmux records means what the launcher
// intends to a real tmux: -c with "##", -e with a trailing ';', the agent
// argv after "--", a lone argv element with a space, the sidecar window, and
// exact session targets.
func TestRealTmux(t *testing.T) {
	bin, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("tmux is not installed")
	}
	isolateGit(t)
	// tmux leaves its socket behind after kill-server, so the socket lives in
	// a directory the test removes. /tmp keeps the path under the 104-byte
	// limit for socket paths on macOS, which a deep $TMPDIR can exceed.
	sockDir, err := os.MkdirTemp("/tmp", "zentri-tmux-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	t.Setenv("ZENTRI_TEST_TMUX", bin)
	t.Setenv("ZENTRI_TEST_SOCKET", filepath.Join(sockDir, "s"))
	wrapper := filepath.Join(t.TempDir(), "tmux")
	if err := os.WriteFile(wrapper, []byte(realTmuxScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = exec.Command(wrapper, "kill-server").Run() })
	t.Setenv("ZENTRI_TMUX", wrapper)
	// Without the launcher's escaping, tmux would read "##" in -c as "#".
	t.Setenv("ZENTRI_WORKTREE_ROOT", filepath.Join(t.TempDir(), "wt##1"))

	// A lone argv element would split on the space if tmux ran it through sh -c.
	sidecar := filepath.Join(t.TempDir(), "my sidecar", "run")
	if err := os.MkdirAll(filepath.Dir(sidecar), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sidecar, []byte("#!/bin/sh\necho sidecar > sidecar-marker\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	l := NewLocalDev()
	ctx := t.Context()
	h, err := l.Launch(ctx, Spec{
		SessionID:    sessionID,
		Slug:         "real tmux",
		RepoDir:      newRepo(t),
		AgentCommand: []string{"sh", "-c", `echo ok "$ZENTRI_SESSION_ID" "$NOTE" "$ZENTRI_WORKTREE" > marker; sleep 30`},
		Env:          map[string]string{"NOTE": "a;b;"},
		Sidecar:      []string{sidecar},
	})
	if err != nil {
		t.Fatal(err)
	}

	if got, want := waitForLine(t, filepath.Join(h.Worktree, "marker")), "ok "+sessionID+" a;b; "+h.Worktree; got != want {
		t.Fatalf("agent wrote %q, want %q", got, want)
	}
	if got := waitForLine(t, filepath.Join(h.Worktree, "sidecar-marker")); got != "sidecar" {
		t.Fatalf("sidecar wrote %q", got)
	}
	out, err := exec.Command(wrapper, "list-windows", "-t", "="+h.Name, "-F", "#{window_name}").Output()
	if err != nil {
		t.Fatal(err)
	}
	if windows := strings.Fields(string(out)); len(windows) != 2 || windows[1] != "zentri" {
		t.Fatalf("windows = %q, want the agent window and \"zentri\"", windows)
	}

	if alive, err := l.Alive(ctx, h); err != nil || !alive {
		t.Fatalf("Alive = %v, %v; want true", alive, err)
	}
	if err := l.Stop(ctx, h); err != nil {
		t.Fatal(err)
	}
	if alive, err := l.Alive(ctx, h); err != nil || alive {
		t.Fatalf("Alive after Stop = %v, %v; want false", alive, err)
	}
	if err := l.Stop(ctx, h); err != nil {
		t.Fatalf("second Stop: %v", err)
	}

	// A user session whose name merely starts with ours is not ours.
	other := h.Name + "-other"
	if out, err := exec.Command(wrapper, "new-session", "-d", "-s", other, "--", "sleep", "30").CombinedOutput(); err != nil {
		t.Fatalf("new-session %s: %v\n%s", other, err, out)
	}
	if alive, err := l.Alive(ctx, h); err != nil || alive {
		t.Fatalf("Alive matched %s: %v, %v", other, alive, err)
	}
	if err := l.Stop(ctx, h); err != nil {
		t.Fatalf("Stop with only %s running: %v", other, err)
	}
	if err := exec.Command(wrapper, "has-session", "-t", "="+other).Run(); err != nil {
		t.Fatalf("Stop killed %s: %v", other, err)
	}
}

// waitForLine returns the first line of path once a full line is there.
func waitForLine(t *testing.T, path string) string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if b, err := os.ReadFile(path); err == nil && strings.HasSuffix(string(b), "\n") {
			return strings.TrimSuffix(string(b), "\n")
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s did not appear within 10s", path)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
