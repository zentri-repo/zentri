// SPDX-License-Identifier: Apache-2.0

// Command zentri is the Zentri CLI. It is also installed as `zt`.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/spf13/cobra"

	"zentri.dev/zentri/cli/internal/app"
)

func newRootCmd() *cobra.Command {
	name := filepath.Base(os.Args[0])
	if name != "zt" {
		name = "zentri"
	}
	return app.NewRoot(name, app.SystemDeps())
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
