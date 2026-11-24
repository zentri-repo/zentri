// SPDX-License-Identifier: Apache-2.0

// Package version holds build metadata injected at link time by the Makefile
// and GoReleaser via -ldflags "-X zentri.dev/zentri/pkg/version.Version=...".
package version

import (
	"fmt"
	"runtime"
)

var (
	Version = "dev"
	Commit  = "none"
	Date    = "unknown"
)

// String renders the one-line version banner shared by every Zentri binary.
func String(binary string) string {
	return fmt.Sprintf("%s %s (commit %s, built %s, %s/%s)", binary, Version, Commit, Date, runtime.GOOS, runtime.GOARCH)
}
