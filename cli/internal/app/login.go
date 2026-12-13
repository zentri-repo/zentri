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
	l, err := d.saveLogin(ctx, loginTarget{server: server, project: project, path: path, tokens: tokens, prev: prev}, red)
	if err != nil {
		return err
	}
	fmt.Fprintf(d.Stdout, "Logged in to %s as @%s (%s).\n", server, client.Clean(l.me.Handle), client.Clean(l.me.Role))
	if l.cfg.Project != "" {
		fmt.Fprintf(d.Stdout, "Default project: %s\n", client.Clean(l.cfg.Project))
	}
	fmt.Fprintf(d.Stdout, "Saved your token to %s.\n", tokenPlace(l.saved, path))
	d.keychainNote(l.saved)
	return nil
}

// loginTarget is where a new login goes.
type loginTarget struct {
	server  string
	project string // default project, by name or ID; may be empty
	path    string // the config file
	tokens  local.Tokens
	prev    local.Config // the login it replaces
}

// savedLogin is a login that is on disk and works.
type savedLogin struct {
	cfg     local.Config
	saved   local.Login
	me      client.Me
	api     *client.Client
	project client.Project // zero when none was asked for or found
}

// saveLogin stores the token of zt login or zt join, keeping the settings a
// person chose before, and checks who it belongs to.
func (d Deps) saveLogin(ctx context.Context, t loginTarget, red client.Redeemed) (savedLogin, error) {
	out := savedLogin{cfg: local.Config{Server: t.server, Token: red.Token, Handle: red.User.Handle,
		Project: t.project, Agent: t.prev.Agent, Launcher: t.prev.Launcher}}
	// The invite or the approval is spent now, so save the token before
	// anything else can fail.
	var err error
	if out.saved, err = t.tokens.Save(t.path, out.cfg); err != nil {
		return out, fmt.Errorf("save your token: %w; it cannot be fetched again, so run zt join again or ask for a new invite", err)
	}
	if out.api, err = client.New(t.server, red.Token); err != nil {
		return out, err
	}
	if out.me, err = out.api.Me(ctx); err != nil {
		return out, fmt.Errorf("logged in and saved the token in %s, but GET /v1/me failed: %w", tokenPlace(out.saved, t.path), err)
	}
	out.cfg.Handle = out.me.Handle
	if t.project != "" {
		p, err := d.project(ctx, connection{cfg: local.Login{Config: out.cfg}, api: out.api}, t.project)
		if err != nil {
			fmt.Fprintf(d.Stderr, "warning: %v; keeping %q as the default project anyway\n", err, t.project)
		} else {
			out.project, out.cfg.Project = p, p.Name
		}
	}
	if out.saved, err = t.tokens.Save(t.path, out.cfg); err != nil {
		return out, fmt.Errorf("save your token: %w", err)
	}
	return out, nil
}

func (d Deps) keychainNote(l local.Login) {
	if l.KeychainErr != nil {
		fmt.Fprintf(d.Stderr, "note: the OS keychain did not take the token (%v); set ZENTRI_TOKEN_STORE=file to skip the keychain\n", l.KeychainErr)
	}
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
