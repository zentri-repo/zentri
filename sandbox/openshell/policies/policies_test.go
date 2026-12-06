// SPDX-License-Identifier: Apache-2.0

package policies

import (
	"slices"
	"strings"
	"testing"
)

func values() Values {
	return Values{CoordinatorHost: "host.openshell.internal", CoordinatorPort: 18085}
}

func TestAgents(t *testing.T) {
	want := []string{"claude-code", "codex", "opencode", "stub"}
	if got := Agents(); !slices.Equal(got, want) {
		t.Fatalf("Agents() = %v, want %v", got, want)
	}
}

func TestRenderFillsCoordinatorAndDropsGit(t *testing.T) {
	for _, agent := range Agents() {
		out, err := Render(agent, values())
		if err != nil {
			t.Fatalf("Render(%s): %v", agent, err)
		}
		s := string(out)
		for _, want := range []string{
			`host: "host.openshell.internal"`,
			"port: 18085",
			"- path: /usr/local/bin/zentri",
			"read_only: [/usr, /lib, /etc, /opt]",
			"read_write: [/sandbox, /tmp, /var/lib/zentri, /dev/pts, /dev/ptmx]",
			"compatibility: hard_requirement",
		} {
			if !strings.Contains(s, want) {
				t.Errorf("%s: rendered policy lacks %q", agent, want)
			}
		}
		for _, banned := range []string{"@", "git_remote", "/usr/bin/git", "git.example"} {
			if strings.Contains(s, banned) {
				t.Errorf("%s: rendered policy without a git remote contains %q", agent, banned)
			}
		}
		checkEnforced(t, agent, s)
	}
}

func TestRenderKeepsGitWhenConfigured(t *testing.T) {
	v := values()
	v.Git = &GitRemote{Host: "github.com", Port: 443, Path: "/acme/widgets.git"}
	for _, agent := range Agents() {
		out, err := Render(agent, v)
		if err != nil {
			t.Fatalf("Render(%s): %v", agent, err)
		}
		s := string(out)
		for _, want := range []string{
			"git_remote:",
			`host: "github.com"`,
			`path: "/acme/widgets.git/info/refs*"`,
			`path: "/acme/widgets.git/git-receive-pack"`,
			"- path: /usr/bin/git",
		} {
			if !strings.Contains(s, want) {
				t.Errorf("%s: rendered policy lacks %q", agent, want)
			}
		}
		if strings.Contains(s, "@") {
			t.Errorf("%s: placeholder or marker left:\n%s", agent, s)
		}
		checkEnforced(t, agent, s)
	}
}

func TestRenderRefusesBadValues(t *testing.T) {
	git := func(host string, port int, path string) Values {
		v := values()
		v.Git = &GitRemote{Host: host, Port: port, Path: path}
		return v
	}
	cases := map[string]Values{
		"empty host":       {CoordinatorPort: 80},
		"host with port":   {CoordinatorHost: "host:80", CoordinatorPort: 80},
		"host with quote":  {CoordinatorHost: `a"b`, CoordinatorPort: 80},
		"host with space":  {CoordinatorHost: "a b", CoordinatorPort: 80},
		"newline in host":  {CoordinatorHost: "a\nb", CoordinatorPort: 80},
		"upper host":       {CoordinatorHost: "Example.com", CoordinatorPort: 80},
		"zero port":        {CoordinatorHost: "example.com"},
		"big port":         {CoordinatorHost: "example.com", CoordinatorPort: 70000},
		"git glob path":    git("github.com", 443, "/acme/**"),
		"git dotdot path":  git("github.com", 443, "/acme/../x.git"),
		"git quote path":   git("github.com", 443, `/acme/x"`),
		"git root path":    git("github.com", 443, "/"),
		"git relative":     git("github.com", 443, "acme/x.git"),
		"git bad host":     git("git hub", 443, "/acme/x.git"),
		"git bad port":     git("github.com", 0, "/acme/x.git"),
		"git dotdot final": git("github.com", 443, "/acme/.."),
	}
	for name, v := range cases {
		if _, err := Render("stub", v); err == nil {
			t.Errorf("%s: Render accepted %+v", name, v)
		}
	}
	if _, err := Render("nope", values()); err == nil {
		t.Error("Render accepted an unknown agent")
	}
	if _, err := Render("../stub", values()); err == nil {
		t.Error("Render accepted a path as an agent")
	}
}

func TestGitBlockMarkers(t *testing.T) {
	for name, tmpl := range map[string]string{
		"no end":    "a\n# @GIT_BEGIN@\nb\n",
		"no begin":  "a\n# @GIT_END@\n",
		"two begin": "# @GIT_BEGIN@\n# @GIT_END@\n# @GIT_BEGIN@\n# @GIT_END@\n",
	} {
		if _, err := gitBlock([]byte(tmpl), false); err == nil {
			t.Errorf("%s: gitBlock accepted the markers", name)
		}
	}
}

// checkEnforced fails when an endpoint in a rendered policy has no
// `enforcement: enforce`. It reads the block style the templates use, like
// scripts/check-openshell-policies.sh.
func checkEnforced(t *testing.T, agent, policy string) {
	t.Helper()
	endpoints, enforced := 0, 0
	for _, line := range strings.Split(policy, "\n") {
		switch strings.TrimSpace(line) {
		case "enforcement: enforce":
			enforced++
		case "protocol: tcp", "enforcement: audit":
			t.Errorf("%s: %q is not allowed", agent, strings.TrimSpace(line))
		}
		if strings.HasPrefix(strings.TrimSpace(line), "- host:") {
			endpoints++
		}
	}
	if endpoints == 0 || endpoints != enforced {
		t.Errorf("%s: %d endpoints but %d enforce lines", agent, endpoints, enforced)
	}
}

func TestRenderFetchOnlyDropsPush(t *testing.T) {
	v := values()
	v.Git = &GitRemote{Host: "github.com", Port: 443, Path: "/acme/widgets.git", FetchOnly: true}
	for _, agent := range Agents() {
		out, err := Render(agent, v)
		if err != nil {
			t.Fatalf("Render(%s): %v", agent, err)
		}
		s := string(out)
		if strings.Contains(s, "git-receive-pack") {
			t.Errorf("%s: a fetch-only policy lets git push:\n%s", agent, s)
		}
		for _, want := range []string{`path: "/acme/widgets.git/info/refs*"`, `path: "/acme/widgets.git/git-upload-pack"`} {
			if !strings.Contains(s, want) {
				t.Errorf("%s: fetch-only policy lacks %q", agent, want)
			}
		}
		checkEnforced(t, agent, s)
	}
}

func TestRenderPush(t *testing.T) {
	out, err := RenderPush(GitRemote{Host: "github.com", Port: 443, Path: "/acme/widgets.git"})
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	for _, want := range []string{
		`host: "github.com"`,
		`path: "/acme/widgets.git/info/refs*"`,
		`path: "/acme/widgets.git/git-receive-pack"`,
		"- path: /usr/bin/git",
		"compatibility: hard_requirement",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("push policy lacks %q", want)
		}
	}
	// It reaches the remote only: no coordinator, no vendor, no fetch.
	for _, banned := range []string{"@", "zentri_coordinator", "/usr/local/bin", "git-upload-pack", "anthropic"} {
		if strings.Contains(s, banned) {
			t.Errorf("push policy contains %q:\n%s", banned, s)
		}
	}
	if strings.Count(s, "- host:") != 1 {
		t.Errorf("push policy has more than one endpoint:\n%s", s)
	}
	checkEnforced(t, "push", s)

	for _, g := range []GitRemote{
		{Host: "github.com", Port: 443, Path: "/acme/widgets.git", FetchOnly: true},
		{Host: "GitHub.com", Port: 443, Path: "/acme/widgets.git"},
		{Host: "github.com", Port: 443, Path: "/acme/*"},
		{Host: "github.com", Port: 0, Path: "/acme/widgets.git"},
	} {
		if _, err := RenderPush(g); err == nil {
			t.Errorf("RenderPush(%+v) succeeded", g)
		}
	}
}
