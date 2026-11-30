// SPDX-License-Identifier: Apache-2.0

// Command zentri is the Zentri CLI. It is also installed as `zt`.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"zentri.dev/zentri/cli/internal/app"
)

func newRootCmd() *cobra.Command {
	return app.NewRoot(commandName(os.Args[0]), app.SystemDeps())
}

// commandName is "zt" when the binary runs as zt (a symlink, or the zt.exe
// hard link the Windows installer makes) and "zentri" otherwise.
func commandName(arg0 string) string {
	name := strings.TrimSuffix(strings.ToLower(filepath.Base(arg0)), ".exe")
	if name == "zt" {
		return "zt"
	}
	return "zentri"
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := newRootCmd().ExecuteContext(ctx)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(app.ExitCode(err))
	}
}
