// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"io"
	"log/slog"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"zentri.dev/zentri/cli/internal/mcpshim"
	"zentri.dev/zentri/pkg/version"
)

func newMCPCmd(d Deps) *cobra.Command {
	return &cobra.Command{
		Use:   "mcp",
		Short: "Serve the coordinator's MCP tools on stdio (agent kits run this)",
		Long: "mcp is an MCP server on stdin and stdout. It forwards every tool call to the\n" +
			"coordinator's /mcp endpoint with the session token, which comes from\n" +
			"ZENTRI_SESSION_TOKEN or the file named by ZENTRI_SESSION_TOKEN_FILE.\n" +
			"ZENTRI_SERVER names the coordinator. Logs go to stderr.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return d.mcp(cmd.Context())
		},
	}
}

func (d Deps) mcp(ctx context.Context) error {
	s, err := d.sessionFromEnv()
	if err != nil {
		return err
	}
	log := slog.New(slog.NewTextHandler(d.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	return mcpshim.Run(ctx, mcpshim.Options{
		Endpoint: s.Server + "/mcp",
		Token:    s.token,
		Version:  version.Version,
		Logger:   log,
	}, &mcp.IOTransport{Reader: io.NopCloser(d.Stdin), Writer: nopWriteCloser{d.Stdout}})
}

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }
