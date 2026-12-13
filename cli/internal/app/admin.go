// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"zentri.dev/zentri/cli/internal/client"
	lic "zentri.dev/zentri/pkg/license"
)

func newAdminCmd(d Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "admin",
		Short: "Administer the coordinator",
		Args:  cobra.NoArgs,
	}
	license := &cobra.Command{
		Use:   "license",
		Short: "Install or show the license that turns on ee/ features",
		Long: `A license turns on the ee/ features it names on a self-hosted coordinator.
The coordinator checks it offline and keeps one. Installing a new one
replaces it. Only an admin can install or read it.`,
		Args: cobra.NoArgs,
	}
	license.AddCommand(newLicenseInstallCmd(d), newLicenseShowCmd(d))
	cmd.AddCommand(newBootstrapCmd(d), newIntegrationTokenCmd(d), license)
	return cmd
}

func newLicenseInstallCmd(d Deps) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "install FILE",
		Short: "Install a license file",
		Long: `Send the license file to the coordinator, which checks its signature and
replaces the installed license with it. A file that does not check out, or
whose grace has ended, is refused and the installed license stays.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.installLicense(cmd.Context(), args[0], asJSON)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the API's license status as JSON")
	return cmd
}

func newLicenseShowCmd(d Deps) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "show",
		Short: "Show the installed license and its warnings",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return d.showLicense(cmd.Context(), asJSON)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the API's license status as JSON")
	return cmd
}

// errLicenseAdminOnly is what zt says when the coordinator refuses a
// license route.
var errLicenseAdminOnly = errors.New("only an admin can install or read the license")

func (d Deps) installLicense(ctx context.Context, path string, asJSON bool) error {
	file, err := readLicenseFile(path)
	if err != nil {
		return err
	}
	c, err := d.connect()
	if err != nil {
		return err
	}
	st, err := c.api.InstallLicense(ctx, file)
	if client.HasStatus(err, http.StatusForbidden) {
		return errLicenseAdminOnly
	}
	if err != nil {
		return fmt.Errorf("install the license in %s: %w", path, err)
	}
	if asJSON {
		return writeJSON(d.Stdout, st)
	}
	fmt.Fprintln(d.Stdout, "Installed the license.")
	d.printLicense(st)
	return nil
}

func (d Deps) showLicense(ctx context.Context, asJSON bool) error {
	c, err := d.connect()
	if err != nil {
		return err
	}
	st, err := c.api.License(ctx)
	if client.HasStatus(err, http.StatusForbidden) {
		return errLicenseAdminOnly
	}
	if err != nil {
		return err
	}
	if asJSON {
		return writeJSON(d.Stdout, st)
	}
	d.printLicense(st)
	return nil
}

// readLicenseFile reads at most lic.MaxFileBytes, the most the coordinator
// takes.
func readLicenseFile(path string) ([]byte, error) {
	f, err := os.Open(path) //nolint:gosec // G304: the person names the file.
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, lic.MaxFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > lic.MaxFileBytes {
		return nil, fmt.Errorf("%s is over 16 KiB, so it is not a license file", path)
	}
	return b, nil
}

func (d Deps) printLicense(st client.LicenseStatus) {
	w := d.Stdout
	ee := "off"
	if st.EEEnabled {
		ee = "on"
	}
	fmt.Fprintf(w, "Phase: %s (ee/ features %s)\n", client.Clean(st.Phase), ee)
	if l := st.License; l != nil {
		features := make([]string, len(l.Features))
		for i, f := range l.Features {
			features[i] = client.Clean(f)
		}
		fmt.Fprintf(w, "License: %s\n", client.Clean(l.ID))
		fmt.Fprintf(w, "Org: %s (%s)\n", client.Clean(l.OrgName), client.Clean(l.OrgID))
		fmt.Fprintf(w, "Tier: %s, %d seats\n", client.Clean(l.Tier), l.Seats)
		fmt.Fprintf(w, "Issued: %s\n", day(l.IssuedAt))
		fmt.Fprintf(w, "Expires: %s\n", day(l.ExpiresAt))
		if st.GraceEndsAt != nil {
			fmt.Fprintf(w, "Grace ends: %s\n", day(*st.GraceEndsAt))
		}
		fmt.Fprintf(w, "Features: %s\n", strings.Join(features, ", "))
	} else {
		fmt.Fprintln(w, "No license is installed.")
	}
	for _, x := range st.Warnings {
		fmt.Fprintf(w, "Warning: %s (%s)\n", client.Clean(x.Message), client.Clean(x.Code))
	}
}

// day prints a license date. Licenses run in whole days, in UTC.
func day(t time.Time) string { return t.UTC().Format("2006-01-02") }
