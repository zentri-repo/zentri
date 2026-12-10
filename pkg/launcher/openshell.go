// SPDX-License-Identifier: Apache-2.0

package launcher

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"zentri.dev/zentri/pkg/version"
	"zentri.dev/zentri/sandbox/openshell/policies"
)

// OpenShellMinVersion is the oldest OpenShell CLI that the openshell
// launcher drives.
const OpenShellMinVersion = "0.1.10"

// OpenShellName is the openshell launcher's name.
const OpenShellName = "openshell"

// The sandbox side of the openshell launcher. The images under
// sandbox/openshell/images and `zentri sandbox run` use the same paths.
const (
	SandboxZentri = "/usr/local/bin/zentri"
	SandboxGit    = "/usr/bin/git"
	SandboxTmux   = "/usr/bin/tmux"
	// SandboxRoot is the sandbox user's home and workdir. The agent's clone
	// is SandboxRoot/<repo>.
	SandboxRoot = "/sandbox"
	// Launch uploads these before the agent starts, SandboxReady last.
	SandboxRepoBundle = "/tmp/zentri/repo.bundle"
	SandboxPrompt     = "/tmp/zentri/prompt"
	SandboxReady      = "/tmp/zentri/ready"
	// SandboxTokenFile holds the session token with mode 0600, in a
	// directory that only the sandbox user can read.
	SandboxTokenFile = "/var/lib/zentri/session.token" //nolint:gosec // G101: a path, not a credential.
	// SandboxHomeBundle is the branch that Stop downloads. OpenShell
	// downloads only from under SandboxRoot.
	SandboxHomeBundle = SandboxRoot + "/.zentri-home.bundle"
	// SandboxHomeStatus is the clone's git StatusArgs output, which
	// `zentri sandbox run` leaves next to SandboxHomeBundle when the agent
	// exits. Uncommitted downloads it once exec no longer works.
	SandboxHomeStatus = SandboxRoot + "/.zentri-home.status"
	// SandboxHomeLog is the agent's terminal, history included, which
	// `zentri sandbox run` leaves when the agent exits. AgentLog downloads it.
	SandboxHomeLog = SandboxRoot + "/.zentri-home.log"
	// SandboxHostAlias is how a sandbox names the gateway host.
	SandboxHostAlias = "host.openshell.internal"
	// StubAgent is the scripted agent of the stub image.
	StubAgent = "zentri-stub-agent"
)

// Limits of openshell sandbox create.
const (
	maxEnvValue   = 8 << 10  // bytes per --env value
	maxCommandArg = 32 << 10 // bytes per argument of the trailing command
)

var (
	providerPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)
	workdirPattern  = regexp.MustCompile(`^/sandbox/[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	branchPattern   = regexp.MustCompile(`^zentri/[a-z0-9-]+-[0-9a-f]{8}$`)
	repoJunk        = regexp.MustCompile(`[^A-Za-z0-9._-]+`)
	tagJunk         = regexp.MustCompile(`[^A-Za-z0-9_.-]+`)
	semverPattern   = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$`)
)

// OpenShell runs the agent in an OpenShell sandbox, through the openshell
// CLI and a gateway that the user runs. The CLI finds the gateway as it
// always does, for example from OPENSHELL_GATEWAY_ENDPOINT. The host keeps
// a worktree and branch as local-dev does. The sandbox clones the branch,
// and Stop brings the branch home. NewOpenShell fills the defaults.
type OpenShell struct {
	Bin            string    // default: $ZENTRI_OPENSHELL, else "openshell"
	Git            string    // default "git"
	WorktreeRoot   string    // default as for LocalDev
	ImageTag       string    // tag of the zentri-agent-<kit> images; default the zentri version
	Providers      []string  // OpenShell providers to attach; default $ZENTRI_OPENSHELL_PROVIDERS, comma-separated
	Stdin          io.Reader // for Attach
	Stdout, Stderr io.Writer // for Attach and notes; default os.Std*
	// FetchOnly lets the agent's git fetch from origin but not push to it.
	// A factory runner sets it and pushes with Push instead.
	FetchOnly bool
}

var (
	_ Launcher = (*OpenShell)(nil)
	_ Uploader = (*OpenShell)(nil)
)

// NewOpenShell returns an OpenShell configured from the environment. It
// runs nothing.
func NewOpenShell() *OpenShell {
	var providers []string
	for p := range strings.SplitSeq(os.Getenv("ZENTRI_OPENSHELL_PROVIDERS"), ",") {
		if p = strings.TrimSpace(p); p != "" {
			providers = append(providers, p)
		}
	}
	return &OpenShell{
		Bin:          cmp.Or(os.Getenv("ZENTRI_OPENSHELL"), "openshell"),
		Git:          "git",
		WorktreeRoot: defaultWorktreeRoot(),
		ImageTag:     ImageTag(version.Version),
		Providers:    providers,
		Stdin:        os.Stdin,
		Stdout:       os.Stdout,
		Stderr:       os.Stderr,
	}
}

// ImageTag turns a zentri version into the tag of its sandbox images.
func ImageTag(v string) string {
	t := strings.TrimLeft(tagJunk.ReplaceAllString(v, "-"), ".-")
	if len(t) > 128 {
		t = t[:128]
	}
	return cmp.Or(t, "dev")
}

// MaxSandboxName is the longest sandbox name OpenShell accepts:
// MAX_ROUTABLE_NAME_LEN in openshell-server's grpc/validation.rs, 19 at
// v0.1.10. A longer name fails sandbox create with invalid_argument.
const MaxSandboxName = 19

// SessionName is the name of the sandbox that runs session sessionID, a
// UUID, and of the tmux session in it: zentri- and the last 8 hex digits.
func SessionName(sessionID string) string {
	return "zentri-" + strings.ToLower(sessionID[max(0, len(sessionID)-8):])
}

// IsSessionBranch reports whether branch is the branch that a launcher made
// for session sessionID.
func IsSessionBranch(branch, sessionID string) bool {
	return branchPattern.MatchString(branch) && strings.HasSuffix(branch, strings.TrimPrefix(SessionName(sessionID), "zentri"))
}

// Name returns "openshell".
func (o *OpenShell) Name() string { return OpenShellName }

// Warning returns "": the agent runs in a sandbox.
func (o *OpenShell) Warning() string { return "" }

// Image is the local image that runs agents of kit.
func (o *OpenShell) Image(kit string) string { return "zentri-agent-" + kit + ":" + o.ImageTag }

// SandboxKit returns the kit, which names the image and the policy, that
// runs the agent argv0 names: claude-code, codex, opencode or stub. Only
// the base name counts, because the image puts the agent on its own PATH.
func SandboxKit(argv0 string) (string, error) {
	base := filepath.Base(argv0)
	switch base {
	case "claude":
		return "claude-code", nil
	case "codex":
		return "codex", nil
	case "opencode":
		return "opencode", nil
	case StubAgent:
		return "stub", nil
	}
	if tokenPattern.MatchString(base) {
		base = "(redacted)"
	}
	return "", fmt.Errorf("%w: openshell has no sandbox image for agent %q; the agents are claude, codex, opencode and %s", ErrInvalidSpec, base, StubAgent)
}

// Launch creates the worktree and branch as local-dev does, then a sandbox
// whose main process is `zentri sandbox run`. It uploads the branch as a
// bundle, the prompt, the token file and the ready marker, in that order.
// If any step fails, Launch deletes the sandbox and removes the worktree
// and the branch again.
func (o *OpenShell) Launch(ctx context.Context, s Spec) (Handle, error) {
	id, err := checkSpec(s)
	if err != nil {
		return Handle{}, err
	}
	switch {
	case len(s.Sidecar) > 0:
		return Handle{}, fmt.Errorf("%w: openshell runs the heartbeat in the sandbox, so Sidecar must be empty", ErrInvalidSpec)
	case s.Prepare != nil:
		return Handle{}, fmt.Errorf("%w: openshell images carry the kit, so Prepare must be nil", ErrInvalidSpec)
	case !filepath.IsAbs(s.TokenFile):
		return Handle{}, fmt.Errorf("%w: TokenFile must be an absolute path", ErrInvalidSpec)
	}
	kit, err := SandboxKit(s.AgentCommand[0])
	if err != nil {
		return Handle{}, err
	}
	for _, p := range o.Providers {
		if !providerPattern.MatchString(p) {
			return Handle{}, fmt.Errorf("%w: OpenShell provider %q must match %s", ErrInvalidSpec, p, providerPattern)
		}
	}
	server, coord, err := sandboxServer(s.Env["ZENTRI_SERVER"])
	if err != nil {
		return Handle{}, err
	}
	if err := o.checkVersion(ctx); err != nil {
		return Handle{}, err
	}
	// The name must be free, so that a failed create deletes only a sandbox
	// that this Launch made.
	if _, found, err := o.phase(ctx, "zentri-"+id); err != nil {
		return Handle{}, err
	} else if found {
		return Handle{}, fmt.Errorf("launcher: sandbox zentri-%s already exists", id)
	}

	top, h, err := createWorktree(ctx, o.Git, o.WorktreeRoot, s, id, OpenShellName)
	if err != nil {
		return Handle{}, err
	}
	h.Workdir = path.Join(SandboxRoot, sandboxRepo(filepath.Base(top)))
	created := false
	fail := func(err error) (Handle, error) {
		// A canceled ctx must not stop the cleanup.
		ctx := context.WithoutCancel(ctx)
		var derr error
		if created {
			derr = o.delete(ctx, h.Name)
		}
		return Handle{}, errors.Join(err, derr, removeWorktree(ctx, o.Git, top, h))
	}
	stage, err := os.MkdirTemp("", "zentri-openshell-")
	if err != nil {
		return fail(fmt.Errorf("launcher: %w", err))
	}
	defer func() { _ = os.RemoveAll(stage) }()
	files, err := o.stage(ctx, stage, top, h, kit, coord, s.Prompt)
	if err != nil {
		return fail(err)
	}
	s.Env = o.gitIdentity(ctx, top, s.Env)
	args, err := o.createArgs(s, h, kit, server, files.policy)
	if err != nil {
		return fail(err)
	}
	created = true
	if _, err := o.cli(ctx, args...); err != nil {
		return fail(err)
	}
	for _, u := range []struct{ src, dest string }{
		{files.bundle, SandboxRepoBundle},
		{files.prompt, SandboxPrompt},
		{s.TokenFile, SandboxTokenFile},
		{files.ready, SandboxReady},
	} {
		if u.src == "" {
			continue
		}
		if err := o.upload(ctx, h.Name, u.src, u.dest); err != nil {
			return fail(err)
		}
	}
	return h, nil
}

// gitIdentity adds the repository's user.name and user.email to env as the
// GIT_AUTHOR_* and GIT_COMMITTER_* variables, so that the agent can commit
// in the sandbox, which has no git config, under the user's name. A key
// already in env wins. It returns a new map.
func (o *OpenShell) gitIdentity(ctx context.Context, top string, env map[string]string) map[string]string {
	out := make(map[string]string)
	for _, c := range []struct{ key, role string }{{"user.name", "NAME"}, {"user.email", "EMAIL"}} {
		// git config exits 1 when the key is unset.
		v, err := gitIn(ctx, o.Git, top, "config", "--get", c.key)
		if err != nil || v == "" {
			continue
		}
		out["GIT_AUTHOR_"+c.role], out["GIT_COMMITTER_"+c.role] = v, v
	}
	maps.Copy(out, env)
	return out
}

// staged are the host files that Launch uploads, in a private directory.
type staged struct{ bundle, prompt, ready, policy string }

func (o *OpenShell) stage(ctx context.Context, dir, top string, h Handle, kit string, coord hostPort, prompt string) (staged, error) {
	f := staged{
		bundle: filepath.Join(dir, path.Base(SandboxRepoBundle)),
		ready:  filepath.Join(dir, path.Base(SandboxReady)),
		policy: filepath.Join(dir, "policy.yaml"),
	}
	if _, err := gitIn(ctx, o.Git, top, "bundle", "create", "--quiet", f.bundle, "refs/heads/"+h.Branch); err != nil {
		return staged{}, fmt.Errorf("launcher: %w", err)
	}
	if err := os.Chmod(f.bundle, 0o600); err != nil {
		return staged{}, fmt.Errorf("launcher: %w", err)
	}
	policy, err := o.policy(ctx, top, kit, coord)
	if err != nil {
		return staged{}, err
	}
	writes := map[string][]byte{f.policy: policy, f.ready: nil}
	if prompt != "" {
		f.prompt = filepath.Join(dir, path.Base(SandboxPrompt))
		writes[f.prompt] = []byte(prompt)
	}
	for _, p := range slices.Sorted(maps.Keys(writes)) {
		if err := os.WriteFile(p, writes[p], 0o600); err != nil {
			return staged{}, fmt.Errorf("launcher: %w", err)
		}
	}
	return f, nil
}

// policy renders the kit's policy. origin gets a git rule when it is an
// http or https URL that fits one; otherwise the sandbox cannot reach it,
// which Stop does not need.
func (o *OpenShell) policy(ctx context.Context, top, kit string, coord hostPort) ([]byte, error) {
	v := policies.Values{CoordinatorHost: coord.host, CoordinatorPort: coord.port}
	if v.Git = o.gitRemote(ctx, top); v.Git != nil {
		v.Git.FetchOnly = o.FetchOnly
		b, err := policies.Render(kit, v)
		if err == nil {
			return b, nil
		}
		fmt.Fprintf(o.Stderr, "zentri: the sandbox gets no rule for git remote origin: %v\n", err)
		v.Git = nil
	}
	b, err := policies.Render(kit, v)
	if err != nil {
		return nil, fmt.Errorf("launcher: policy: %w", err)
	}
	return b, nil
}

// gitRemote returns origin's host, port and path when origin is an http or
// https URL. Its user part, which may hold a credential, is never used.
func (o *OpenShell) gitRemote(ctx context.Context, top string) *policies.GitRemote {
	raw, err := gitIn(ctx, o.Git, top, "remote", "get-url", "origin")
	if err != nil {
		return nil
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" {
		return nil
	}
	port := map[string]int{"https": 443, "http": 80}[u.Scheme]
	if port == 0 {
		return nil
	}
	if p := u.Port(); p != "" {
		if port, err = strconv.Atoi(p); err != nil {
			return nil
		}
	}
	return &policies.GitRemote{Host: strings.ToLower(u.Hostname()), Port: port, Path: strings.TrimRight(u.Path, "/")}
}

// createArgs is the argv of openshell sandbox create. The sandbox gets
// Spec.Env with the launcher's own keys on top, and never the token: only
// the path of the file that Launch uploads.
func (o *OpenShell) createArgs(s Spec, h Handle, kit, server, policyFile string) ([]string, error) {
	env := make(map[string]string)
	maps.Copy(env, s.Env)
	env["ZENTRI_SERVER"] = server
	env["ZENTRI_SESSION_ID"] = s.SessionID
	env["ZENTRI_SESSION_TOKEN_FILE"] = SandboxTokenFile
	env["ZENTRI_WORKTREE"] = h.Workdir
	env["ZENTRI_EDITS_FAIL_OPEN"] = strconv.FormatBool(s.EditsFailOpen)

	args := []string{
		"sandbox", "create", "--name", h.Name, "--from", o.Image(kit), "--policy", policyFile,
		"--detach", "--no-tty", "--no-auto-providers",
	}
	for _, p := range o.Providers {
		args = append(args, "--provider", p)
	}
	for _, k := range slices.Sorted(maps.Keys(env)) {
		v := env[k]
		switch {
		case tokenPattern.MatchString(v):
			return nil, fmt.Errorf("%w: Env[%s]", ErrTokenInSpec, k)
		case strings.ContainsAny(v, "\r\n") || len(v) > maxEnvValue:
			return nil, fmt.Errorf("%w: Env[%s] must be one line of at most %d bytes", ErrInvalidSpec, k, maxEnvValue)
		}
		args = append(args, "--env", k+"="+v)
	}
	agent := slices.Concat([]string{filepath.Base(s.AgentCommand[0])}, s.AgentCommand[1:])
	for i, a := range agent {
		if len(a) > maxCommandArg {
			return nil, fmt.Errorf("%w: AgentCommand[%d] is over %d bytes", ErrInvalidSpec, i, maxCommandArg)
		}
	}
	return slices.Concat(args, []string{"--", SandboxZentri, "sandbox", "run", "--session", s.SessionID, "--"}, agent), nil
}

type hostPort struct {
	host string
	port int
}

// sandboxServer returns the coordinator URL as the sandbox reaches it, and
// its host and port for the policy. A loopback host becomes
// SandboxHostAlias, which reaches the gateway host's loopback.
func sandboxServer(raw string) (string, hostPort, error) {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", hostPort{}, fmt.Errorf("%w: Env[ZENTRI_SERVER] must be the coordinator URL, such as http://127.0.0.1:8080", ErrInvalidSpec)
	}
	host, port := strings.ToLower(u.Hostname()), u.Port()
	if port == "" {
		port = map[string]string{"https": "443", "http": "80"}[u.Scheme]
	}
	n, err := strconv.Atoi(port)
	if err != nil {
		return "", hostPort{}, fmt.Errorf("%w: Env[ZENTRI_SERVER] has port %q", ErrInvalidSpec, port)
	}
	if isLoopback(host) {
		host = SandboxHostAlias
		u.Host = net.JoinHostPort(host, port)
	}
	return u.String(), hostPort{host: host, port: n}, nil
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// sandboxRepo turns the host repository's directory name into a name for
// the clone under SandboxRoot.
func sandboxRepo(base string) string {
	r := strings.TrimLeft(repoJunk.ReplaceAllString(base, "-"), "._-")
	if len(r) > 64 {
		r = r[:64]
	}
	return cmp.Or(r, "repo")
}

// checkVersion refuses an openshell CLI older than OpenShellMinVersion.
func (o *OpenShell) checkVersion(ctx context.Context) error {
	out, err := o.cli(ctx, "--version")
	if err != nil {
		return err
	}
	line, _, _ := strings.Cut(out, "\n")
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return errors.New("launcher: openshell --version printed nothing")
	}
	v := fields[len(fields)-1]
	ok, err := versionAtLeast(v, OpenShellMinVersion)
	if err != nil {
		return fmt.Errorf("launcher: openshell --version printed %q, which ends in no version", line)
	}
	if !ok {
		return fmt.Errorf("launcher: openshell %s is too old; the openshell launcher needs %s or later", v, OpenShellMinVersion)
	}
	return nil
}

// versionAtLeast compares semantic versions. A pre-release comes before
// its release, so 0.1.10-dev is older than 0.1.10.
func versionAtLeast(v, floor string) (bool, error) {
	a, aPre, err := parseVersion(v)
	if err != nil {
		return false, err
	}
	b, bPre, err := parseVersion(floor)
	if err != nil {
		return false, err
	}
	if c := slices.Compare(a, b); c != 0 {
		return c > 0, nil
	}
	return !aPre || bPre, nil
}

func parseVersion(v string) ([]int, bool, error) {
	m := semverPattern.FindStringSubmatch(v)
	if m == nil {
		return nil, false, fmt.Errorf("%q is not a version", v)
	}
	n := make([]int, 3)
	for i := range n {
		var err error
		if n[i], err = strconv.Atoi(m[i+1]); err != nil {
			return nil, false, err
		}
	}
	return n, m[4] != "", nil
}

// Attach runs tmux attach-session in the sandbox, with a TTY, on the
// OpenShell's stdio.
func (o *OpenShell) Attach(ctx context.Context, h Handle) error {
	if err := checkOpenShellHandle(h); err != nil {
		return err
	}
	cmd := command(ctx, o.Bin, "sandbox", "exec", h.Name, "--tty", "--no-login-shell", "--", SandboxTmux, "attach-session", "-t", target(h))
	cmd.Stdin, cmd.Stdout, cmd.Stderr = o.Stdin, o.Stdout, o.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("launcher: openshell sandbox exec: %w", err)
	}
	return nil
}

// Alive reports whether the sandbox's main process runs, or is about to.
// The main process is `zentri sandbox run`, which exits with the agent.
func (o *OpenShell) Alive(ctx context.Context, h Handle) (bool, error) {
	if err := checkOpenShellHandle(h); err != nil {
		return false, err
	}
	phase, found, err := o.phase(ctx, h.Name)
	return found && alivePhase(phase), err
}

func alivePhase(p string) bool { return p == "Provisioning" || p == "Starting" || p == "Ready" }

// Stop brings the branch home and then deletes the sandbox. While the
// agent runs, Stop bundles the branch inside the sandbox first; once it
// has exited, `zentri sandbox run` has left the bundle. Stop downloads the
// bundle and fast-forwards the host branch to it. When that fails, Stop
// keeps the sandbox, so that nothing the agent committed is lost.
func (o *OpenShell) Stop(ctx context.Context, h Handle) error {
	if err := checkOpenShellHandle(h); err != nil {
		return err
	}
	phase, found, err := o.phase(ctx, h.Name)
	if err != nil {
		return err
	}
	if !found {
		fmt.Fprintf(o.Stderr, "zentri: sandbox %s is gone, so there is nothing to bring home from it.\n", h.Name)
		return nil
	}
	if err := o.bringHome(ctx, h, alivePhase(phase)); err != nil {
		return fmt.Errorf("launcher: kept sandbox %s, because bringing branch %s home failed. "+
			"To drop its work, run openshell sandbox delete %s: %w", h.Name, h.Branch, h.Name, err)
	}
	return o.delete(ctx, h.Name)
}

func (o *OpenShell) bringHome(ctx context.Context, h Handle, running bool) error {
	ref := "refs/heads/" + h.Branch
	if running {
		if _, err := o.cli(ctx, "sandbox", "exec", h.Name, "--no-tty", "--no-login-shell", "--",
			SandboxGit, "-C", h.Workdir, "bundle", "create", "--quiet", SandboxHomeBundle, ref); err != nil {
			return err
		}
	}
	dir, err := os.MkdirTemp("", "zentri-home-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if _, err := o.cli(ctx, "sandbox", "download", h.Name, SandboxHomeBundle, dir); err != nil {
		return err
	}
	bundle := filepath.Join(dir, path.Base(SandboxHomeBundle))
	if fi, err := os.Lstat(bundle); err != nil || !fi.Mode().IsRegular() {
		return fmt.Errorf("openshell sandbox download left no bundle at %s", bundle)
	}
	// The bundle comes from the agent, so git checks every object in it.
	if _, err := gitIn(ctx, o.Git, h.Worktree, "-c", "fetch.fsckObjects=true", "fetch", "--no-tags", "--quiet", bundle, ref); err != nil {
		return err
	}
	if _, err := gitIn(ctx, o.Git, h.Worktree, "merge", "--ff-only", "--quiet", "FETCH_HEAD"); err != nil {
		return fmt.Errorf("the sandbox's branch does not fast-forward the host's: %w", err)
	}
	return nil
}

// Uncommitted lists what the agent's clone holds that no commit does.
// While the agent runs, it runs git status in the sandbox. Once the agent
// has exited, it reads the status that `zentri sandbox run` left at
// SandboxHomeStatus. When there is no such file, it fails rather than
// guess. A sandbox that is gone holds nothing.
func (o *OpenShell) Uncommitted(ctx context.Context, h Handle) ([]Change, error) {
	if err := checkOpenShellHandle(h); err != nil {
		return nil, err
	}
	phase, found, err := o.phase(ctx, h.Name)
	if err != nil || !found {
		return nil, err
	}
	var out []byte
	if alivePhase(phase) {
		s, err := o.cli(ctx, append([]string{"sandbox", "exec", h.Name, "--no-tty", "--no-login-shell", "--",
			SandboxGit, "-C", h.Workdir}, StatusArgs...)...)
		if err != nil {
			return nil, err
		}
		out = []byte(s)
	} else if out, err = o.download(ctx, h.Name, SandboxHomeStatus, maxStatus); err != nil {
		return nil, fmt.Errorf("launcher: cannot tell whether sandbox %s holds uncommitted work. "+
			"To drop its work, run openshell sandbox delete %s: %w", h.Name, h.Name, err)
	}
	changes, err := parseStatus(out)
	if err != nil {
		return nil, fmt.Errorf("launcher: sandbox %s: %w", h.Name, err)
	}
	return changes, nil
}

// maxAgentLog bounds the agent's log that AgentLog reads.
const maxAgentLog = 4 << 20

// AgentLog returns the agent's terminal, which `zentri sandbox run` left
// at SandboxHomeLog when the agent exited. The agent wrote it, so it is
// for a person to read, never for zt to act on.
func (o *OpenShell) AgentLog(ctx context.Context, h Handle) ([]byte, error) {
	if err := checkOpenShellHandle(h); err != nil {
		return nil, err
	}
	return o.download(ctx, h.Name, SandboxHomeLog, maxAgentLog)
}

// download reads the sandbox's file src, which the agent could have made
// anything: zt reads it only when it arrives as a regular file of at most
// limit bytes in a directory of its own.
func (o *OpenShell) download(ctx context.Context, name, src string, limit int64) ([]byte, error) {
	dir, err := os.MkdirTemp("", "zentri-home-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if _, err := o.cli(ctx, "sandbox", "download", name, src, dir); err != nil {
		return nil, err
	}
	p := filepath.Join(dir, path.Base(src))
	fi, err := os.Lstat(p)
	if err != nil || !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("openshell sandbox download left no regular file at %s", p)
	}
	if fi.Size() > limit {
		return nil, fmt.Errorf("%s is %d bytes, over the limit of %d", src, fi.Size(), limit)
	}
	f, err := os.Open(p) //nolint:gosec // G304: a file in zt's own temp dir.
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("%s is over the limit of %d bytes", src, limit)
	}
	return b, nil
}

// Upload copies src into the sandbox at <Workdir>/.zentri/uploads/<name>,
// replacing a file of that name.
func (o *OpenShell) Upload(ctx context.Context, h Handle, src, name string) (string, error) {
	if err := checkOpenShellHandle(h); err != nil {
		return "", err
	}
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return "", fmt.Errorf("%w: upload name %q", ErrInvalidSpec, name)
	}
	dest := path.Join(h.Workdir, ".zentri", "uploads", name)
	if err := o.upload(ctx, h.Name, src, dest); err != nil {
		return "", err
	}
	return dest, nil
}

func (o *OpenShell) upload(ctx context.Context, name, src, dest string) error {
	_, err := o.cli(ctx, "sandbox", "upload", "--no-git-ignore", name, src, dest)
	return err
}

// delete deletes the sandbox. A sandbox that is already gone is not an
// error.
func (o *OpenShell) delete(ctx context.Context, name string) error {
	_, stderr, err := o.call(ctx, "sandbox", "delete", name)
	if err == nil || (notFound(stderr) && ctx.Err() == nil) {
		return nil
	}
	return err
}

// phase returns the sandbox's phase, and false when no sandbox has that
// name.
func (o *OpenShell) phase(ctx context.Context, name string) (string, bool, error) {
	out, stderr, err := o.call(ctx, "sandbox", "get", name, "--output", "json")
	if err != nil {
		if notFound(stderr) && ctx.Err() == nil {
			return "", false, nil
		}
		return "", false, err
	}
	var sb struct {
		Name  string `json:"name"`
		Phase string `json:"phase"`
	}
	if err := json.Unmarshal([]byte(out), &sb); err != nil || sb.Name != name {
		return "", false, fmt.Errorf("launcher: openshell sandbox get %s printed no sandbox of that name", name)
	}
	return sb.Phase, true, nil
}

// notFound matches the CLI's error for a missing sandbox, which reads
// `code: 'Some requested entity was not found', message: "sandbox not
// found"` in v0.1.10.
func notFound(stderr string) bool { return strings.Contains(stderr, "not found") }

// cli runs one openshell command and returns its stdout. The error holds
// the trimmed stderr.
func (o *OpenShell) cli(ctx context.Context, args ...string) (string, error) {
	out, _, err := o.call(ctx, args...)
	return out, err
}

func (o *OpenShell) call(ctx context.Context, args ...string) (stdout, stderr string, err error) {
	var out, errOut bytes.Buffer
	cmd := command(ctx, o.Bin, args...)
	cmd.Stdout, cmd.Stderr = &out, &errOut
	label := "openshell " + strings.Join(args[:min(2, len(args))], " ")
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(errOut.String()); msg != "" {
			return "", msg, fmt.Errorf("launcher: %s: %w: %s", label, err, msg)
		}
		return "", "", fmt.Errorf("launcher: %s: %w", label, err)
	}
	return strings.TrimSuffix(out.String(), "\n"), errOut.String(), nil
}

// checkOpenShellHandle rejects a handle from another launcher or a
// corrupted record, so that Stop never deletes a sandbox or moves a branch
// that Launch did not name.
func checkOpenShellHandle(h Handle) error {
	if h.Launcher != OpenShellName || !namePattern.MatchString(h.Name) || !workdirPattern.MatchString(h.Workdir) ||
		!branchPattern.MatchString(h.Branch) || !filepath.IsAbs(h.Worktree) {
		return fmt.Errorf("launcher: not an openshell handle (launcher %q, name %q)", h.Launcher, h.Name)
	}
	return nil
}
