// SPDX-License-Identifier: Apache-2.0

package app

import (
	"fmt"

	"github.com/spf13/cobra"

	"zentri.dev/zentri/cli/internal/local"
)

func newLogoutCmd(d Deps) *cobra.Command {
	return &cobra.Command{
		Use:   "logout",
		Short: "Remove your user token from this machine",
		Long: `Delete the OS keychain entry that holds your user token, and the token in
the config file if it is there. Your other settings, such as the default
project, stay. ZENTRI_TOKEN_STORE=file leaves the keychain alone.

The coordinator still accepts the token until someone revokes it. Running
zt logout again, or when you are not logged in, is no error.`,
		Args: cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			return d.logout()
		},
	}
}

func (d Deps) logout() error {
	path, err := local.ConfigPath(d.Getenv)
	if err != nil {
		return err
	}
	tokens, err := d.tokens()
	if err != nil {
		return err
	}
	r, err := tokens.Remove(path)
	if err != nil {
		return err
	}
	if r.Keychain {
		fmt.Fprintf(d.Stdout, "Removed your token from the OS keychain (service %s, account %s).\n", local.KeychainService, r.Account)
	}
	if r.File {
		fmt.Fprintf(d.Stdout, "Removed your token from %s.\n", path)
	}
	if !r.Keychain && !r.File {
		fmt.Fprintln(d.Stdout, "No token to remove; you are logged out.")
	}
	return nil
}
