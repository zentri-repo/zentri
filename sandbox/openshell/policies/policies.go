// SPDX-License-Identifier: Apache-2.0

// Package policies holds the OpenShell policy templates, one per agent
// (ADR-0008 section 3.3). They are embedded, so the openshell launcher always
// renders the policy that matches the CLI.
//
// A template is OpenShell policy YAML with placeholders. Render fills in the
// coordinator, and keeps the git remote rule only when one is configured.
// scripts/check-openshell-policies.sh renders the same placeholders with sed,
// so the two must stay in step.
package policies

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

//go:embed *.yaml
var templates embed.FS

// pushTemplate is the push sandbox's policy (RenderPush). It sits in its
// own directory, so Agents does not list it.
//
//go:embed push/push.yaml
var pushTemplate []byte

// Values is what Render fills in.
type Values struct {
	// CoordinatorHost and CoordinatorPort are the coordinator as the
	// sandbox reaches it, such as host.openshell.internal and 8080.
	CoordinatorHost string
	CoordinatorPort int
	// Git is the HTTPS git remote the agent may fetch from and push to.
	// Nil drops the rule, so git has no egress.
	Git *GitRemote
}

// GitRemote is an HTTPS git remote. Path is the repository path, such as
// /org/repo.git.
type GitRemote struct {
	Host string
	Port int
	Path string
	// FetchOnly drops the push rule, so git may fetch but not push. A
	// factory runner's agent gets it: the runner pushes the session's
	// branch from a push sandbox of its own (ADR-0019, section 3.4).
	FetchOnly bool
}

// receivePack is the end of the rule line that lets git push.
const receivePack = `/git-receive-pack"}`

var (
	hostPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$`)
	// A git path is plain segments, so it cannot widen a rule with a glob.
	gitPathPattern = regexp.MustCompile(`^(/[A-Za-z0-9._~-]+)+$`)
	placeholder    = regexp.MustCompile(`@[A-Z_]+@`)
)

const (
	gitBegin = "# @GIT_BEGIN@"
	gitEnd   = "# @GIT_END@"
)

// Agents lists the agents that have a policy, sorted.
func Agents() []string {
	entries, err := templates.ReadDir(".")
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		out = append(out, strings.TrimSuffix(e.Name(), ".yaml"))
	}
	sort.Strings(out)
	return out
}

// Template returns the raw template for agent.
func Template(agent string) ([]byte, error) {
	if !validAgent(agent) {
		return nil, fmt.Errorf("no OpenShell policy for agent %q; have %s", agent, strings.Join(Agents(), ", "))
	}
	return templates.ReadFile(agent + ".yaml")
}

// Render returns the policy for agent with v filled in.
func Render(agent string, v Values) ([]byte, error) {
	tmpl, err := Template(agent)
	if err != nil {
		return nil, err
	}
	if err := checkHostPort("coordinator", v.CoordinatorHost, v.CoordinatorPort); err != nil {
		return nil, err
	}
	repl := []string{
		"@COORDINATOR_HOST@", v.CoordinatorHost,
		"@COORDINATOR_PORT@", strconv.Itoa(v.CoordinatorPort),
	}
	if v.Git != nil {
		r, err := gitReplacements(*v.Git)
		if err != nil {
			return nil, err
		}
		repl = append(repl, r...)
	}
	body, err := gitBlock(tmpl, v.Git != nil)
	if err != nil {
		return nil, fmt.Errorf("policy %s: %w", agent, err)
	}
	if v.Git != nil && v.Git.FetchOnly {
		if body, err = dropReceivePack(body); err != nil {
			return nil, fmt.Errorf("policy %s: %w", agent, err)
		}
	}
	return fill("policy "+agent, body, repl)
}

// RenderPush returns the push sandbox's policy for git remote g: git may
// discover refs on g and push to it, and reach nothing else.
func RenderPush(g GitRemote) ([]byte, error) {
	if g.FetchOnly {
		return nil, errors.New("the push policy cannot be fetch-only")
	}
	repl, err := gitReplacements(g)
	if err != nil {
		return nil, err
	}
	return fill("push policy", pushTemplate, repl)
}

func gitReplacements(g GitRemote) ([]string, error) {
	if err := checkHostPort("git remote", g.Host, g.Port); err != nil {
		return nil, err
	}
	if !gitPathPattern.MatchString(g.Path) || strings.Contains(g.Path, "/../") || strings.HasSuffix(g.Path, "/..") {
		return nil, fmt.Errorf("git remote path %q is not a plain repository path such as /org/repo.git", g.Path)
	}
	return []string{"@GIT_HOST@", g.Host, "@GIT_PORT@", strconv.Itoa(g.Port), "@GIT_PATH@", g.Path}, nil
}

func fill(what string, body []byte, repl []string) ([]byte, error) {
	out := []byte(strings.NewReplacer(repl...).Replace(string(body)))
	if left := placeholder.Find(out); left != nil {
		return nil, fmt.Errorf("%s: placeholder %s is not filled in", what, left)
	}
	return out, nil
}

// dropReceivePack removes the one rule line that lets git push.
func dropReceivePack(body []byte) ([]byte, error) {
	var out bytes.Buffer
	n := 0
	for line := range bytes.Lines(body) {
		if strings.HasSuffix(strings.TrimSpace(string(line)), receivePack) {
			n++
			continue
		}
		out.Write(line)
	}
	if n != 1 {
		return nil, fmt.Errorf("want one git-receive-pack rule, found %d", n)
	}
	return out.Bytes(), nil
}

// gitBlock keeps or drops the lines between the git markers, and always
// drops the marker lines.
func gitBlock(tmpl []byte, keep bool) ([]byte, error) {
	var out bytes.Buffer
	inside, seen := false, false
	for line := range bytes.Lines(tmpl) {
		switch strings.TrimSpace(string(line)) {
		case gitBegin:
			if inside || seen {
				return nil, errors.New("git markers are not one begin and one end")
			}
			inside, seen = true, true
			continue
		case gitEnd:
			if !inside {
				return nil, errors.New("git end marker without a begin marker")
			}
			inside = false
			continue
		}
		if !inside || keep {
			out.Write(line)
		}
	}
	if inside {
		return nil, errors.New("git begin marker without an end marker")
	}
	return out.Bytes(), nil
}

func checkHostPort(what, host string, port int) error {
	if !hostPattern.MatchString(host) {
		return fmt.Errorf("%s host %q is not a lowercase DNS name", what, host)
	}
	if port < 1 || port > 65535 {
		return fmt.Errorf("%s port %d is out of range", what, port)
	}
	return nil
}

func validAgent(agent string) bool {
	for _, a := range Agents() {
		if a == agent {
			return true
		}
	}
	return false
}
