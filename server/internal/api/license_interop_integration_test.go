// SPDX-License-Identifier: Apache-2.0

//go:build integration

package api_test

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	lic "zentri.dev/zentri/pkg/license"
	"zentri.dev/zentri/server/internal/license"
	"zentri.dev/zentri/server/internal/testdb"
)

// A license that the accounts Worker's own signing code issues installs
// through the coordinator API, and a tampered copy does not replace it.
func TestInstallsALicenseTheAccountsWorkerSigned(t *testing.T) {
	node := interopNode(t)
	script, err := filepath.Abs(filepath.Join("..", "..", "..", "web", "accounts", "scripts", "issue-license.ts"))
	if err != nil {
		t.Fatal(err)
	}
	w := testdb.NewWorld(t)
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := w.Clock.Now()
	file := issueLicense(t, node, script, priv, map[string]any{
		"lid": "lic_interop", "org": "org_interop", "org_name": "Interop", "tier": "business", "seats": 5,
		"iat": now.Add(-time.Hour).Unix(), "exp": now.AddDate(1, 0, 0).Unix(),
		"features": []string{"analytics", "sso", "audit_export"},
	})

	var env struct {
		Kid    string `json:"kid"`
		Claims string `json:"claims"`
		Sig    string `json:"sig"`
	}
	if err := json.Unmarshal(file, &env); err != nil {
		t.Fatalf("the issued file is not an envelope: %v", err)
	}
	if want := lic.KeyID(pub); env.Kid != want {
		t.Fatalf("the Worker's kid = %q, the coordinator's = %q", env.Kid, want)
	}
	keys, err := lic.ParseKeys(map[string]string{env.Kid: base64.RawURLEncoding.EncodeToString(pub)})
	if err != nil {
		t.Fatal(err)
	}
	l := newLicensed(t, w, keys)

	res := l.do(t, http.MethodPut, w.Admin.Token, file)
	if res.Status != http.StatusOK {
		t.Fatalf("install: %d %s", res.Status, res.Body)
	}
	var v license.View
	if err := json.Unmarshal(res.Body, &v); err != nil {
		t.Fatal(err)
	}
	want := []lic.Feature{lic.FeatureSSO, lic.FeatureAuditExport, lic.FeatureAnalytics}
	if v.Phase != lic.PhaseActive || !v.EEEnabled || v.License == nil || v.License.ID != "lic_interop" ||
		v.License.Tier != lic.TierBusiness || v.License.Seats != 5 || !slices.Equal(v.License.Features, want) {
		t.Fatalf("status after install = %+v", v)
	}
	if st := l.svc.Status(); !st.Allows(lic.FeatureSSO) || st.Allows(lic.FeatureSCIM) {
		t.Fatal("the service does not allow exactly the licensed features")
	}
	var stored []byte
	if err := w.Owner.QueryRow(testdb.Ctx(t), "SELECT file FROM license").Scan(&stored); err != nil || !bytes.Equal(stored, file) {
		t.Fatalf("the table holds %d bytes (%v), want the issued file", len(stored), err)
	}

	// Raise the seats and keep the Worker's signature.
	raw, err := base64.RawURLEncoding.DecodeString(env.Claims)
	if err != nil {
		t.Fatal(err)
	}
	var claims map[string]any
	if err := json.Unmarshal(raw, &claims); err != nil {
		t.Fatal(err)
	}
	claims["lid"], claims["seats"] = "lic_tampered", 500
	raw, err = json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	tampered, err := json.Marshal(map[string]any{"v": 1, "kid": env.Kid, "claims": base64.RawURLEncoding.EncodeToString(raw), "sig": env.Sig})
	if err != nil {
		t.Fatal(err)
	}
	if res := l.do(t, http.MethodPut, w.Admin.Token, tampered); res.Status != http.StatusUnprocessableEntity || res.ErrorCode() != "license_invalid" {
		t.Fatalf("tampered install: %d %s, want 422 license_invalid", res.Status, res.Body)
	}
	res = l.do(t, http.MethodGet, w.Admin.Token, nil)
	if err := json.Unmarshal(res.Body, &v); err != nil || res.Status != http.StatusOK {
		t.Fatalf("GET: %d %s", res.Status, res.Body)
	}
	if v.License == nil || v.License.ID != "lic_interop" || v.License.Seats != 5 {
		t.Fatalf("after a tampered install the license is %+v", v.License)
	}
	var installs int
	if err := w.Owner.QueryRow(testdb.Ctx(t),
		"SELECT count(*) FROM audit_log WHERE action = 'license.installed' AND NOT detail ? 'sig'").Scan(&installs); err != nil || installs != 1 {
		t.Fatalf("license.installed audits without the file = %d (%v), want 1", installs, err)
	}
}

// interopNode returns a node that runs TypeScript as it is (22.18 or later).
// It skips when there is none, except in CI.
func interopNode(t *testing.T) string {
	t.Helper()
	node, err := exec.LookPath("node")
	if err == nil {
		var out []byte
		out, err = exec.Command(node, "--version").Output() //nolint:gosec // G204: node from PATH, a fixed argument.
		if err == nil {
			err = nodeAtLeast(strings.TrimSpace(string(out)), 22, 18)
		}
	}
	if err == nil {
		return node
	}
	if os.Getenv("CI") != "" {
		t.Fatalf("the license interop test needs Node 22.18 or later: %v", err)
	}
	t.Skipf("the license interop test needs Node 22.18 or later: %v", err)
	return ""
}

func nodeAtLeast(version string, major, minor int) error {
	parts := strings.SplitN(strings.TrimPrefix(version, "v"), ".", 3)
	if len(parts) < 2 {
		return fmt.Errorf("node --version printed %q", version)
	}
	gotMajor, err1 := strconv.Atoi(parts[0])
	gotMinor, err2 := strconv.Atoi(parts[1])
	if err := errors.Join(err1, err2); err != nil {
		return fmt.Errorf("node --version printed %q: %w", version, err)
	}
	if gotMajor < major || gotMajor == major && gotMinor < minor {
		return fmt.Errorf("node is %s", version)
	}
	return nil
}

// issueLicense signs claims with the Worker's issue-license script. The
// private key lives only in the test's temp dir.
func issueLicense(t *testing.T, node, script string, priv ed25519.PrivateKey, claims map[string]any) []byte {
	t.Helper()
	jwk, err := json.Marshal(map[string]string{
		"kty": "OKP", "crv": "Ed25519",
		"x": base64.RawURLEncoding.EncodeToString(priv.Public().(ed25519.PublicKey)),
		"d": base64.RawURLEncoding.EncodeToString(priv.Seed()),
	})
	if err != nil {
		t.Fatal(err)
	}
	keyFile := filepath.Join(t.TempDir(), "signing.jwk")
	if err := os.WriteFile(keyFile, jwk, 0o600); err != nil {
		t.Fatal(err)
	}
	in, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(testdb.Ctx(t), node, script, "--key", keyFile) //nolint:gosec // G204: node from PATH and the repo's own script.
	cmd.Stdin = bytes.NewReader(in)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("issue-license.ts: %v: %s", err, stderr.Bytes())
	}
	return out
}
