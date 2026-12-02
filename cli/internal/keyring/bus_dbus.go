// SPDX-License-Identifier: Apache-2.0

//go:build !darwin && !windows

package keyring

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
)

// busReady reports whether a D-Bus session bus already runs, found the way
// the D-Bus library finds one. Without one, the library would run
// dbus-launch and leave a bus daemon behind, so zt counts the keychain as
// unavailable instead. That is the usual case on a server, in a container
// and in CI.
func busReady(getenv func(string) string) error {
	if a := getenv("DBUS_SESSION_BUS_ADDRESS"); a != "" && a != "autolaunch:" {
		return nil
	}
	dir := filepath.Join("/run/user", strconv.Itoa(os.Getuid()))
	for _, name := range []string{"bus", "dbus-session"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			return nil
		}
	}
	return fmt.Errorf("%w: no D-Bus session bus runs (DBUS_SESSION_BUS_ADDRESS is unset)", ErrUnavailable)
}
