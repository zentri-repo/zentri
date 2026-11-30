// SPDX-License-Identifier: Apache-2.0

package main

import (
	"io"
	"strings"
	"testing"

	"zentri.dev/zentri/internal/refdoc"
)

// TestReferenceDocsServerCLI generates the zentri-server CLI reference from
// the command tree.
func TestReferenceDocsServerCLI(t *testing.T) {
	// serve's --addr default reads ZENTRI_ADDR; the page shows the built-in one.
	t.Setenv(envAddr, "")
	var b strings.Builder
	b.WriteString("`zentri-server` is the coordinator. `zentri-server serve` runs the HTTP API that the CLI, agents and integrations talk to.\n\n")
	b.WriteString("Every command also takes `-h` or `--help`, and `zentri-server --version` prints the same as `zentri-server version`. " +
		"Cobra's built-in `zentri-server help [command]` prints a command's help and is left out.\n\n")
	b.WriteString("Environment variables are on [Environment variables](/reference/environment/).\n\n")
	b.WriteString(refdoc.Commands(newRootCmd(io.Discard)))
	refdoc.Check(t, refdoc.Page{
		File:        "server-cli.md",
		Title:       "zentri-server CLI",
		Description: "Every zentri-server command and flag, generated from the command tree.",
		Order:       3,
		Body:        b.String(),
	})
}
