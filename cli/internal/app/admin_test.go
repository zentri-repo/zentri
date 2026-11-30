// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	lic "zentri.dev/zentri/pkg/license"
)

// fakeLicenseFile is shaped like a license file and signed by no key.
const fakeLicenseFile = `{"v":1,"kid":"00000000fa4e0000","claims":"RkFLRS1ub3QtcmVhbA","sig":"RkFLRS1ub3QtcmVhbA"}` + "\n"

// licenseStatus is the status the fake coordinator gives for an installed
// license. Its org name carries an escape, which zt must not print.
func licenseStatus() map[string]any {
	return map[string]any{
		"phase": "expiring", "ee_enabled": true,
		"license": map[string]any{
			"lid": "lic_FAKE01", "org": "org_FAKE01", "org_name": "Acme\x1b[2J", "tier": "team", "seats": 10,
			"issued_at": "2026-01-01T00:00:00Z", "expires_at": "2026-12-01T00:00:00Z", "features": []string{"sso", "analytics"},
		},
		"grace_ends_at": "2026-12-31T00:00:00Z",
		"warnings": []any{
			map[string]any{"code": "license_expiring", "message": "the license expires on 2026-12-01"},
			map[string]any{"code": "seats_exceeded", "message": "12 people are active and the license covers 10"},
		},
	}
}

func (h *harness) licenseFile(body string) string {
	h.t.Helper()
	path := filepath.Join(h.t.TempDir(), "zentri.license")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		h.t.Fatal(err)
	}
	return path
}

func TestLicenseInstallSendsTheFileAsItIsAndPrintsTheStatus(t *testing.T) {
	h := newHarness(t)
	h.login()
	var got []byte
	h.api.handle("PUT /v1/admin/license", func(w http.ResponseWriter, r *http.Request) {
		got, _ = io.ReadAll(r.Body)
		writeReply(w, 200, licenseStatus())
	})

	out, _, err := h.run("admin", "license", "install", h.licenseFile(fakeLicenseFile))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != fakeLicenseFile {
		t.Fatalf("body = %q, want the file unchanged", got)
	}
	if puts := h.api.find("PUT", "/v1/admin/license"); len(puts) != 1 || puts[0].Auth != "Bearer "+fakeUserToken {
		t.Fatalf("puts = %+v", puts)
	}
	for _, want := range []string{
		"Installed the license.\n",
		"Phase: expiring (ee/ features on)\n",
		"License: lic_FAKE01\n",
		"Org: Acme [2J (org_FAKE01)\n",
		"Tier: team, 10 seats\n",
		"Issued: 2026-01-01\n",
		"Expires: 2026-12-01\n",
		"Grace ends: 2026-12-31\n",
		"Features: sso, analytics\n",
		"Warning: the license expires on 2026-12-01 (license_expiring)\n",
		"Warning: 12 people are active and the license covers 10 (seats_exceeded)\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "\x1b") {
		t.Errorf("stdout carries an escape from the server:\n%q", out)
	}
}

func TestLicenseJSONPrintsTheAPIStatus(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.api.handle("PUT /v1/admin/license", reply(200, licenseStatus()))
	h.api.handle("GET /v1/admin/license", reply(200, licenseStatus()))
	for _, args := range [][]string{
		{"admin", "license", "install", "--json", h.licenseFile(fakeLicenseFile)},
		{"admin", "license", "show", "--json"},
	} {
		out, _, err := h.run(args...)
		if err != nil {
			t.Fatalf("zt %s: %v", strings.Join(args, " "), err)
		}
		var v struct {
			Phase   string `json:"phase"`
			License struct {
				ID       string   `json:"lid"`
				Features []string `json:"features"`
			} `json:"license"`
			Warnings []struct {
				Code string `json:"code"`
			} `json:"warnings"`
		}
		if err := json.Unmarshal([]byte(out), &v); err != nil {
			t.Fatalf("zt %s printed %q: %v", strings.Join(args, " "), out, err)
		}
		if v.Phase != "expiring" || v.License.ID != "lic_FAKE01" || len(v.License.Features) != 2 ||
			len(v.Warnings) != 2 || v.Warnings[1].Code != "seats_exceeded" {
			t.Errorf("zt %s: %+v", strings.Join(args, " "), v)
		}
	}
}

func TestLicenseShowWithNoLicense(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.api.handle("GET /v1/admin/license", reply(200, map[string]any{
		"phase": "none", "ee_enabled": false, "license": nil, "warnings": []any{},
	}))
	out, _, err := h.run("admin", "license", "show")
	if err != nil {
		t.Fatal(err)
	}
	if want := "Phase: none (ee/ features off)\nNo license is installed.\n"; out != want {
		t.Fatalf("stdout = %q, want %q", out, want)
	}
}

func TestLicenseCommandsNeedAnAdmin(t *testing.T) {
	h := newHarness(t)
	h.login()
	forbidden := func(w http.ResponseWriter, _ *http.Request) {
		apiError(w, 403, "forbidden", "this token may not perform this action")
	}
	h.api.handle("PUT /v1/admin/license", forbidden)
	h.api.handle("GET /v1/admin/license", forbidden)
	for _, args := range [][]string{
		{"admin", "license", "install", h.licenseFile(fakeLicenseFile)},
		{"admin", "license", "show"},
	} {
		out, _, err := h.run(args...)
		if !errors.Is(err, errLicenseAdminOnly) || out != "" {
			t.Errorf("zt %s: err = %v, stdout = %q, want %v", strings.Join(args, " "), err, out, errLicenseAdminOnly)
		}
	}
}

// A refused file names the coordinator's reason and prints no status.
func TestLicenseInstallReportsARefusedFile(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.api.handle("PUT /v1/admin/license", func(w http.ResponseWriter, _ *http.Request) {
		apiError(w, 422, "license_expired", "the license's grace ended on 2026-01-31, so it unlocks nothing")
	})
	out, _, err := h.run("admin", "license", "install", h.licenseFile(fakeLicenseFile))
	if err == nil || !strings.Contains(err.Error(), "422 license_expired: the license's grace ended on 2026-01-31") || out != "" {
		t.Fatalf("err = %v, stdout = %q", err, out)
	}
}

// zt reads at most 16 KiB, so a larger file never reaches the coordinator.
func TestLicenseInstallCapsTheFile(t *testing.T) {
	h := newHarness(t)
	h.login()
	var got []byte
	h.api.handle("PUT /v1/admin/license", func(w http.ResponseWriter, r *http.Request) {
		got, _ = io.ReadAll(r.Body)
		writeReply(w, 200, licenseStatus())
	})

	_, _, err := h.run("admin", "license", "install", h.licenseFile(strings.Repeat(" ", lic.MaxFileBytes+1)))
	if err == nil || !strings.Contains(err.Error(), "is over 16 KiB") {
		t.Fatalf("err = %v, want the file refused", err)
	}
	if n := h.api.count(); n != 0 {
		t.Fatalf("%d requests for an oversize file", n)
	}

	full := strings.Repeat(" ", lic.MaxFileBytes-len(fakeLicenseFile)) + fakeLicenseFile
	if _, _, err := h.run("admin", "license", "install", h.licenseFile(full)); err != nil {
		t.Fatalf("a 16 KiB file: %v", err)
	}
	if !bytes.Equal(got, []byte(full)) {
		t.Fatalf("sent %d bytes, want the whole %d-byte file", len(got), len(full))
	}
}
