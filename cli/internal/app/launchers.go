// SPDX-License-Identifier: Apache-2.0

package app

import (
	"fmt"
	"strings"

	"zentri.dev/zentri/cli/internal/client"
	"zentri.dev/zentri/pkg/launcher"
)

// launchers returns Deps.Launcher, the default, then Deps.Launchers.
func (d Deps) launchers() []launcher.Launcher {
	return append([]launcher.Launcher{d.Launcher}, d.Launchers...)
}

// launcherNamed returns the launcher that name names, or the default for
// "".
func (d Deps) launcherNamed(name string) (launcher.Launcher, error) {
	if name == "" {
		return d.Launcher, nil
	}
	var names []string
	for _, l := range d.launchers() {
		if l.Name() == name {
			return l, nil
		}
		names = append(names, l.Name())
	}
	return nil, fmt.Errorf("no launcher is named %q; the launchers are %s", client.Clean(name), strings.Join(names, ", "))
}

// launcherFor returns the launcher that started the session of h.
func (d Deps) launcherFor(h launcher.Handle) (launcher.Launcher, error) {
	for _, l := range d.launchers() {
		if l.Name() == h.Launcher {
			return l, nil
		}
	}
	return nil, fmt.Errorf("the session was started by launcher %q, which this zt does not have", client.Clean(h.Launcher))
}

// sandboxed reports whether l runs the agent away from the host, where the
// host's hooks, kit and sidecar cannot reach it.
func sandboxed(l launcher.Launcher) bool { return l.Name() == launcher.OpenShellName }
