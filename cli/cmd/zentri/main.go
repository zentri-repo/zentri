// SPDX-License-Identifier: Apache-2.0

// Command zentri is the Zentri CLI. It is also installed as `zt`.
package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"zentri.dev/zentri/pkg/version"
)

func newRootCmd() *cobra.Command {
	name := filepath.Base(os.Args[0])
	if name != "zt" {
		name = "zentri"
	}
	root := &cobra.Command{
		Use:           name,
		Short:         "Coordinate parallel AI coding agents",
		Long:          "zentri (alias zt) talks to a Zentri coordinator to dedupe intents, claim files and launch sandboxed agent sessions.",
		Version:       version.Version,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.SetVersionTemplate(version.String("zentri") + "\n")
	root.AddCommand(&cobra.Command{
		Use:   "version",
		Short: "Print version information",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, _ []string) {
			fmt.Fprintln(cmd.OutOrStdout(), version.String("zentri"))
		},
	})
	return root
}

func main() {
	if err := newRootCmd().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}
