// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"zentri.dev/zentri/cli/internal/client"
	"zentri.dev/zentri/cli/internal/local"
)

const maxLabel = 100

func newLoginCmd(d Deps) *cobra.Command {
	var server, invite, label, project string
	cmd := &cobra.Command{
		Use:   "login --server URL --invite CODE",
		Short: "Redeem an invite and save your user token",
		Long: `Redeem a single-use invite code, save the user token it returns, and print who you are.

The server URL must use https. Plain http is allowed only for a loopback
host (127.0.0.0/8, ::1, localhost), because the token would otherwise cross
the network in clear text.

The invite comes from --invite CODE, from stdin with --invite -, or from
ZENTRI_INVITE. Reading it from stdin or the environment keeps it out of your
shell history and the process list.

The token is never printed. It goes to the OS keychain (macOS Keychain,
Windows Credential Manager, or the Secret Service on Linux) under service
zentri and account HANDLE@SERVER. When no keychain answers, as in an SSH
session, a container or CI, it goes to the config file instead.
ZENTRI_TOKEN_STORE picks the store: auto (the default) tries the keychain
first, file never touches it, and keychain fails rather than use the file.

The config file holds your other settings. It is $ZENTRI_CONFIG, else
$XDG_CONFIG_HOME/zentri/config.json, else config.json in the zentri folder of
your OS config dir. It is written with mode 0600 in a 0700 folder, and zt
refuses to read it if others can.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return d.login(cmd.Context(), server, invite, label, project)
		},
	}
	f := cmd.Flags()
	f.StringVar(&server, "server", "", "coordinator URL, such as https://zentri.example.com")
	f.StringVar(&invite, "invite", "", `invite code, or "-" to read it from stdin`)
	f.StringVar(&label, "label", "", "name for this token in zt's token list (default zt@HOSTNAME)")
	f.StringVar(&project, "project", "", "default project for later commands, by name or ID")
	_ = cmd.MarkFlagRequired("server")
	return cmd
}

func (d Deps) login(ctx context.Context, server, invite, label, project string) error {
	server, err := client.CheckServer(server)
	if err != nil {
		return err
	}
	path, err := local.ConfigPath(d.Getenv)
	if err != nil {
		return err
	}
	tokens, err := d.tokens()
	if err != nil {
		return err
	}
	// Stop before the invite is spent if the token would have nowhere to go.
	if err := tokens.Ready(); err != nil {
		return err
	}
	code, err := d.inviteCode(invite)
	if err != nil {
		return err
	}
	if label == "" {
		label = "zt"
		if host, err := d.Hostname(); err == nil && host != "" {
			label = "zt@" + host
		}
	}
	if r := []rune(label); len(r) > maxLabel {
		label = string(r[:maxLabel])
	}

	// Keep the settings a person chose before, unless the old file is unsafe.
	prev, _ := local.ReadConfig(path)
	if project == "" && prev.Server == server {
		project = prev.Project
	}

	anon, err := client.New(server, "")
	if err != nil {
		return err
	}
	red, err := anon.Redeem(ctx, code, label)
	if err != nil {
		return fmt.Errorf("redeem invite: %w", err)
	}
	cfg := local.Config{Server: server, Token: red.Token, Handle: red.User.Handle, Project: project, Agent: prev.Agent}
	// The invite is spent now, so save the token before anything else can fail.
	saved, err := tokens.Save(path, cfg)
	if err != nil {
		return fmt.Errorf("save your token: %w; the invite is spent, so ask for a new one", err)
	}

	api, err := client.New(server, red.Token)
	if err != nil {
		return err
	}
	me, err := api.Me(ctx)
	if err != nil {
		return fmt.Errorf("logged in and saved the token in %s, but GET /v1/me failed: %w", tokenPlace(saved, path), err)
	}
	cfg.Handle = me.Handle
	if project != "" {
		p, err := d.project(ctx, connection{cfg: local.Login{Config: cfg}, api: api}, project)
		if err != nil {
			fmt.Fprintf(d.Stderr, "warning: %v; keeping %q as the default project anyway\n", err, project)
		} else {
			cfg.Project = p.Name
		}
	}
	if saved, err = tokens.Save(path, cfg); err != nil {
		return fmt.Errorf("save your token: %w", err)
	}

	fmt.Fprintf(d.Stdout, "Logged in to %s as @%s (%s).\n", server, client.Clean(me.Handle), client.Clean(me.Role))
	if cfg.Project != "" {
		fmt.Fprintf(d.Stdout, "Default project: %s\n", client.Clean(cfg.Project))
	}
	fmt.Fprintf(d.Stdout, "Saved your token to %s.\n", tokenPlace(saved, path))
	if saved.KeychainErr != nil {
		fmt.Fprintf(d.Stderr, "note: the OS keychain did not take the token (%v); set ZENTRI_TOKEN_STORE=file to skip the keychain\n", saved.KeychainErr)
	}
	return nil
}

// inviteCode reads the invite from the flag, from stdin for "-", or from
// ZENTRI_INVITE.
func (d Deps) inviteCode(flag string) (string, error) {
	code := flag
	switch flag {
	case "-":
		line, err := bufio.NewReader(d.Stdin).ReadString('\n')
		if err != nil && line == "" {
			return "", fmt.Errorf("read the invite from stdin: %w", err)
		}
		code = line
	case "":
		code = d.Getenv("ZENTRI_INVITE")
	}
	code = strings.TrimSpace(code)
	if code == "" {
		return "", errors.New("no invite code; pass --invite CODE, pass --invite - and pipe it on stdin, or set ZENTRI_INVITE")
	}
	return code, nil
}
