// SPDX-License-Identifier: Apache-2.0

package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"zentri.dev/zentri/adapters"
	"zentri.dev/zentri/cli/internal/client"
	"zentri.dev/zentri/cli/internal/kit"
	"zentri.dev/zentri/cli/internal/local"
	"zentri.dev/zentri/pkg/launcher"
)

// Each request and each program run is short, so doctor finishes even when
// the coordinator or a program hangs.
const (
	doctorHTTPTimeout = 3 * time.Second
	doctorExecTimeout = 5 * time.Second
)

// The versions doctor compares programs with.
const (
	// gitMinVersion is the first git that reads GIT_CONFIG_COUNT.
	gitMinVersion = "2.31"
	// tmuxMinVersion is the tmux the local-dev launcher needs.
	tmuxMinVersion = "3.2"
	// The Codex and OpenCode kits target these releases (ADR-0007). An older
	// one only warns: Claude Code alone has a floor zt start enforces.
	codexTargetVersion    = "0.172.0"
	openCodeTargetVersion = "2.4.2"
)

// checkStatus is how one check came out. Only statusFail fails zt doctor.
type checkStatus string

const (
	statusOK   checkStatus = "ok"
	statusWarn checkStatus = "warn"
	statusFail checkStatus = "fail"
)

// checkResult is one line of zt doctor. Hint is empty for statusOK.
type checkResult struct {
	Name   string      `json:"name"`
	Status checkStatus `json:"status"`
	Detail string      `json:"detail"`
	Hint   string      `json:"hint"`
}

func newCheck(name string, status checkStatus, detail, hint string) checkResult {
	return checkResult{Name: name, Status: status, Detail: detail, Hint: hint}
}

// printable redacts every token, then makes the text safe and short. Every
// string zt doctor prints passes here first. Redacting before truncating
// keeps a cut from leaving part of a token.
func (c checkResult) printable() checkResult {
	c.Name = truncate(launcher.RedactTokens(c.Name), 20)
	c.Detail = truncate(launcher.RedactTokens(c.Detail), 500)
	c.Hint = truncate(launcher.RedactTokens(c.Hint), 200)
	return c
}

// doctorReport is what zt doctor --json prints.
type doctorReport struct {
	Checks []checkResult `json:"checks"`
	OK     bool          `json:"ok"`
}

func newDoctorCmd(d Deps) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Check this machine's Zentri setup",
		Long: `Check the config, the modes of the files that hold tokens, the
coordinator and the stored user token, and the programs zt runs: git, tmux,
the agent CLIs, docker and openshell.

Each line says ok, warn or fail, with a hint after a warning or a failure.
zt doctor exits 1 when a check fails. A warning does not fail it. A missing
agent CLI warns, and so do docker and openshell, which only the openshell
launcher needs.

No output carries a token.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return d.doctor(cmd.Context(), asJSON)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, `print {"checks":[{"name","status","detail","hint"}],"ok":bool}`)
	return cmd
}

func (d Deps) doctor(ctx context.Context, asJSON bool) error {
	r := &doctorRun{d: d}
	checks := []func(context.Context) checkResult{
		r.config, r.permissions, r.coordinator, r.token,
		r.git, r.tmux, r.claude, r.codex, r.openCode, r.docker, r.openShell,
	}
	rep := doctorReport{Checks: make([]checkResult, 0, len(checks))}
	failed := 0
	for _, check := range checks {
		c := check(ctx).printable()
		if c.Status == statusFail {
			failed++
		}
		rep.Checks = append(rep.Checks, c)
	}
	rep.OK = failed == 0
	if asJSON {
		if err := writeJSON(d.Stdout, rep); err != nil {
			return err
		}
	} else {
		for _, c := range rep.Checks {
			line := fmt.Sprintf("%-4s  %-11s  %s", c.Status, c.Name, c.Detail)
			if c.Hint != "" {
				line += "; " + c.Hint
			}
			fmt.Fprintln(d.Stdout, line)
		}
	}
	if failed > 0 {
		return &exitError{code: ExitError, err: fmt.Errorf("%d of %d checks failed", failed, len(rep.Checks))}
	}
	return nil
}

// doctorRun carries what the coordinator checks need from the config check.
type doctorRun struct {
	d       Deps
	server  string         // the checked server URL
	api     *client.Client // nil when the config check failed
	reached bool           // whether the coordinator answered /healthz
}

func (r *doctorRun) config(context.Context) checkResult {
	const name = "config"
	path, err := local.ConfigPath(r.d.Getenv)
	if err != nil {
		return newCheck(name, statusFail, err.Error(), "set ZENTRI_CONFIG to the config file's path")
	}
	tokens, err := r.d.tokens()
	if err != nil {
		return newCheck(name, statusFail, err.Error(), "unset ZENTRI_TOKEN_STORE, or set it to auto, file or keychain")
	}
	cfg, err := tokens.Load(path)
	switch {
	case err == local.ErrNotLoggedIn: // the bare error: no config file
		return newCheck(name, statusFail, path+" is missing", "run zt login --server URL --invite CODE")
	case errors.Is(err, local.ErrNotLoggedIn):
		return newCheck(name, statusFail, err.Error(), "run zt login --server URL --invite CODE")
	case err != nil:
		return newCheck(name, statusFail, err.Error(), "fix the file or the keychain, or run zt login again")
	}
	server, err := client.CheckServer(cfg.Server)
	if err == nil {
		r.api, err = client.New(server, cfg.Token)
	}
	if err != nil {
		return newCheck(name, statusFail, path+": "+err.Error(), "run zt login again with the coordinator's https URL")
	}
	r.server = server
	detail := fmt.Sprintf("%s, server %s, token in %s", path, server, tokenPlace(cfg, path))
	if cfg.KeychainErr != nil {
		return newCheck(name, statusWarn, fmt.Sprintf("%s; the OS keychain did not take it: %v", detail, cfg.KeychainErr),
			"unlock the OS keychain, or set ZENTRI_TOKEN_STORE=file if this machine has none")
	}
	return newCheck(name, statusOK, detail, "")
}

// permissions checks the files that hold a token or session state, which zt
// refuses to read when others may read them, and their directories. A
// directory others may write fails. One they may only list warns: the files
// in it stay private.
func (r *doctorRun) permissions(context.Context) checkResult {
	const name = "permissions"
	var bad, loose []string
	files := 0
	// look notes a mode problem in path and says whether path exists.
	look := func(path string, dir bool) bool {
		fi, err := os.Stat(path)
		if errors.Is(err, fs.ErrNotExist) {
			return false
		}
		if err != nil {
			bad = append(bad, err.Error())
			return false
		}
		perm := fi.Mode().Perm()
		switch {
		case !dir && perm&0o077 != 0, dir && perm&0o022 != 0:
			bad = append(bad, fmt.Sprintf("%s is %04o", path, perm))
		case dir && perm&0o077 != 0:
			loose = append(loose, fmt.Sprintf("%s is %04o", path, perm))
		}
		if !dir {
			files++
		}
		return true
	}
	if path, err := local.ConfigPath(r.d.Getenv); err != nil {
		bad = append(bad, err.Error())
	} else if look(path, false) {
		look(filepath.Dir(path), true)
	}
	store, err := local.NewStore(r.d.Getenv)
	if err != nil {
		bad = append(bad, err.Error())
	} else if look(store.Dir, true) {
		entries, err := os.ReadDir(store.Dir)
		if err != nil {
			bad = append(bad, err.Error())
		}
		for _, e := range entries {
			if ext := filepath.Ext(e.Name()); ext == ".token" || ext == ".state" {
				look(filepath.Join(store.Dir, e.Name()), false)
			}
		}
	}
	switch {
	case len(bad) > 0:
		return newCheck(name, statusFail, strings.Join(append(bad, loose...), "; "),
			"run chmod 600 on each file and chmod 700 on each directory, and revoke any token others could read")
	case len(loose) > 0:
		return newCheck(name, statusWarn, strings.Join(loose, "; "),
			"run chmod 700 on each directory, so others cannot list the files in it")
	case files == 0:
		return newCheck(name, statusOK, "no token files yet", "")
	}
	return newCheck(name, statusOK, fmt.Sprintf("each token and state file is owner-only, in an owner-only directory (%d checked)", files), "")
}

func (r *doctorRun) coordinator(ctx context.Context) checkResult {
	const name = "coordinator"
	if r.api == nil {
		return newCheck(name, statusFail, "not checked, because the config check failed", "fix the config first")
	}
	const down = "check the server URL in the config, and that the coordinator runs"
	hctx, cancel := context.WithTimeout(ctx, doctorHTTPTimeout)
	defer cancel()
	code, _, err := r.api.Healthz(hctx)
	if err != nil {
		return newCheck(name, statusFail, err.Error(), down)
	}
	r.reached = true
	if code != http.StatusOK {
		return newCheck(name, statusFail, fmt.Sprintf("%s answered /healthz with %d", r.server, code), down)
	}
	rctx, cancel := context.WithTimeout(ctx, doctorHTTPTimeout)
	defer cancel()
	code, ready, err := r.api.Readyz(rctx)
	if err != nil {
		return newCheck(name, statusFail, err.Error(), down)
	}
	if code != http.StatusOK {
		return newCheck(name, statusFail,
			fmt.Sprintf("%s is not ready: /readyz answered %d %s %s", r.server, code, ready.Status, ready.Reason),
			"check the coordinator's logs and its database")
	}
	return newCheck(name, statusOK, r.server+" is live and ready", "")
}

func (r *doctorRun) token(ctx context.Context) checkResult {
	const name = "token"
	switch {
	case r.api == nil:
		return newCheck(name, statusFail, "not checked, because the config check failed", "fix the config first")
	case !r.reached:
		return newCheck(name, statusFail, "not checked, because the coordinator did not answer", "fix the coordinator first")
	}
	ctx, cancel := context.WithTimeout(ctx, doctorHTTPTimeout)
	defer cancel()
	me, err := r.api.Me(ctx)
	switch {
	case client.HasStatus(err, http.StatusUnauthorized):
		return newCheck(name, statusFail, "the coordinator refused the stored user token: "+err.Error(),
			"run zt login --server URL --invite CODE for a new token")
	case err != nil:
		return newCheck(name, statusFail, err.Error(), "check the coordinator's logs")
	}
	detail := fmt.Sprintf("the stored user token works for %s (%s); %s", me.Handle, me.Role, r.serverInfo(ctx))
	return newCheck(name, statusOK, detail, "")
}

// serverInfo describes the coordinator's build. It needs the user token, so
// the token check reports it. A coordinator older than GET /v1/server
// answers 404.
func (r *doctorRun) serverInfo(ctx context.Context) string {
	info, err := r.api.Server(ctx)
	switch {
	case client.HasStatus(err, http.StatusNotFound):
		return "the coordinator does not report its version"
	case err != nil:
		return "its version is unknown: " + err.Error()
	}
	return fmt.Sprintf("coordinator version %s, embedder %s", info.Version, info.Embedder)
}

func (r *doctorRun) git(ctx context.Context) checkResult {
	return r.program(ctx, program{
		name: "git", path: "git", args: []string{"--version"}, min: gitMinVersion, need: statusFail,
		hint: "install git " + gitMinVersion + " or later, which reads GIT_CONFIG_COUNT",
	})
}

func (r *doctorRun) tmux(ctx context.Context) checkResult {
	return r.program(ctx, program{
		name: "tmux", path: cmp.Or(r.d.Getenv("ZENTRI_TMUX"), "tmux"), args: []string{"-V"}, min: tmuxMinVersion, need: statusFail,
		hint: "install tmux " + tmuxMinVersion + " or later; the local-dev launcher runs agents in it",
	})
}

func (r *doctorRun) codex(ctx context.Context) checkResult {
	return r.program(ctx, program{
		name: kit.Codex, path: kit.Codex, args: []string{"--version"}, min: codexTargetVersion, need: statusWarn,
		hint: "install Codex CLI " + codexTargetVersion + " or later to run it as the agent",
	})
}

func (r *doctorRun) openCode(ctx context.Context) checkResult {
	return r.program(ctx, program{
		name: kit.OpenCode, path: kit.OpenCode, args: []string{"--version"}, min: openCodeTargetVersion, need: statusWarn,
		hint: "install OpenCode " + openCodeTargetVersion + " or later to run it as the agent",
	})
}

func (r *doctorRun) openShell(ctx context.Context) checkResult {
	return r.program(ctx, program{
		name: "openshell", path: cmp.Or(r.d.Getenv("ZENTRI_OPENSHELL"), "openshell"), args: []string{"--version"}, min: launcher.OpenShellMinVersion, need: statusWarn,
		hint: "install openshell " + launcher.OpenShellMinVersion + " or later; only the openshell launcher needs it",
	})
}

// claude applies the floor zt start enforces, so it fails where start
// would refuse. A missing claude only warns.
func (r *doctorRun) claude(ctx context.Context) checkResult {
	const name = kit.Claude
	hint := "install Claude Code " + adapters.ClaudeCodeMinVersion + " or later"
	out, err := r.run(ctx, kit.Claude, "--version")
	switch {
	case errors.Is(err, exec.ErrNotFound):
		return newCheck(name, statusWarn, "claude is not on PATH", hint+" to run it as the agent")
	case err != nil:
		return newCheck(name, statusFail, err.Error(), hint)
	}
	if err := adapters.CheckClaudeCodeVersion(out); err != nil {
		return newCheck(name, statusFail, err.Error(), hint+"; zt start refuses older ones")
	}
	return newCheck(name, statusOK, fmt.Sprintf("%s (want %s or later)", strings.Fields(out)[0], adapters.ClaudeCodeMinVersion), "")
}

func (r *doctorRun) docker(ctx context.Context) checkResult {
	const name = "docker"
	const hint = "start Docker, or pick a context with docker context use; only the openshell launcher needs it"
	out, err := r.run(ctx, "docker", "version", "--format", "{{.Client.Context}} {{.Server.Version}}")
	switch {
	case errors.Is(err, exec.ErrNotFound):
		return newCheck(name, statusWarn, "docker is not on PATH", "install Docker; only the openshell launcher needs it")
	case err != nil:
		return newCheck(name, statusWarn, err.Error(), hint)
	}
	f := strings.Fields(out)
	if len(f) != 2 {
		return newCheck(name, statusWarn, fmt.Sprintf("cannot read docker version output %q", firstLine(out)), hint)
	}
	return newCheck(name, statusOK, fmt.Sprintf("server %s answers on context %s", f[1], f[0]), "")
}

// program is a program doctor asks for its version.
type program struct {
	name string      // the check's name
	path string      // what to run
	args []string    // what makes it print its version
	min  string      // the version wanted
	need checkStatus // the status when it is missing, broken or older than min
	hint string      // the hint for those
}

func (r *doctorRun) program(ctx context.Context, p program) checkResult {
	out, err := r.run(ctx, p.path, p.args...)
	switch {
	case errors.Is(err, exec.ErrNotFound):
		return newCheck(p.name, p.need, p.path+" is not on PATH", p.hint)
	case err != nil:
		return newCheck(p.name, p.need, err.Error(), p.hint)
	}
	have := versionPattern.FindString(out)
	switch {
	case have == "":
		return newCheck(p.name, statusWarn, fmt.Sprintf("cannot read a version from %q", firstLine(out)), p.hint)
	case !versionAtLeast(have, p.min):
		return newCheck(p.name, p.need, fmt.Sprintf("%s is older than %s", have, p.min), p.hint)
	}
	return newCheck(p.name, statusOK, fmt.Sprintf("%s (want %s or later)", have, p.min), "")
}

// run runs a program for at most doctorExecTimeout.
func (r *doctorRun) run(ctx context.Context, path string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, doctorExecTimeout)
	defer cancel()
	return r.d.Command(ctx, path, args...)
}

// versionPattern finds the first dotted version in a program's output, such
// as 2.50.1 in "git version 2.50.1 (Apple Git-155)" or 3.5 in "tmux 3.5a".
var versionPattern = regexp.MustCompile(`\d+(?:\.\d+){1,2}`)

// versionAtLeast compares dotted versions part by part. A missing part
// reads as 0.
func versionAtLeast(have, want string) bool {
	return slices.Compare(versionParts(have), versionParts(want)) >= 0
}

func versionParts(v string) []int {
	out := make([]int, 3)
	for i, p := range strings.SplitN(v, ".", 3) {
		out[i], _ = strconv.Atoi(p)
	}
	return out
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return line
}
