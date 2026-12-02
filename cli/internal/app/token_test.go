// SPDX-License-Identifier: Apache-2.0

package app

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"zentri.dev/zentri/cli/internal/keyring"
	"zentri.dev/zentri/cli/internal/local"
)

// serveRedeem makes the fake coordinator take fakeInvite for alice.
func (h *harness) serveRedeem() {
	h.api.handle("POST /v1/auth/redeem", reply(201, map[string]any{
		"token":      fakeUserToken,
		"token_info": map[string]any{"id": "01900000-0000-7000-8000-0000000000d1", "kind": "user", "user_id": userID, "scopes": []string{}, "created_at": "2026-11-24T10:00:00Z"},
		"user":       map[string]any{"id": userID, "org_id": orgID, "handle": "alice", "role": "member", "display_name": "Alice", "created_at": "2026-11-24T10:00:00Z"},
	}))
}

// account is alice's keychain account on the fake coordinator.
func (h *harness) account() string {
	return local.KeychainAccount(h.api.srv.URL, "alice")
}

// configHolds reports whether the config file's bytes hold the user token.
func (h *harness) configHolds() bool {
	h.t.Helper()
	b, err := os.ReadFile(h.env["ZENTRI_CONFIG"])
	if errors.Is(err, os.ErrNotExist) {
		return false
	}
	if err != nil {
		h.t.Fatal(err)
	}
	return strings.Contains(string(b), fakeUserToken)
}

func TestLoginWithNoKeychainSavesTheTokenToTheFile(t *testing.T) {
	h := newHarness(t)
	h.keyring = nil
	h.serveRedeem()
	out, errOut, err := h.run("login", "--server", h.api.srv.URL, "--invite", fakeInvite)
	if err != nil {
		t.Fatal(err)
	}
	if !h.configHolds() {
		t.Fatal("the config file lacks the token")
	}
	if !strings.Contains(out, "Saved your token to "+h.env["ZENTRI_CONFIG"]+" (mode 0600).") {
		t.Fatalf("stdout does not name the file:\n%s", out)
	}
	if !strings.Contains(errOut, "the OS keychain did not take the token (no OS keychain answers)") {
		t.Fatalf("stderr does not say why the keychain was skipped:\n%s", errOut)
	}
}

func TestLoginUnderKeychainPolicyWithNoKeychainKeepsTheInvite(t *testing.T) {
	h := newHarness(t)
	h.keyring = nil
	h.env["ZENTRI_TOKEN_STORE"] = "keychain"
	h.serveRedeem()
	_, _, err := h.run("login", "--server", h.api.srv.URL, "--invite", fakeInvite)
	if !errors.Is(err, keyring.ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
	if calls := h.api.find("POST", "/v1/auth/redeem"); len(calls) != 0 {
		t.Fatal("zt spent the invite with nowhere to keep the token")
	}
}

func TestLoginUnderFilePolicyLeavesTheKeychainAlone(t *testing.T) {
	h := newHarness(t)
	h.env["ZENTRI_TOKEN_STORE"] = "file"
	h.serveRedeem()
	if _, _, err := h.run("login", "--server", h.api.srv.URL, "--invite", fakeInvite); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.run("status"); err != nil {
		t.Fatal(err)
	}
	if !h.configHolds() || h.keyring.Len() != 0 {
		t.Fatalf("file holds token: %v; keychain entries: %d", h.configHolds(), h.keyring.Len())
	}
}

func TestATokenStoreThatIsNoPolicyIsRefused(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.env["ZENTRI_TOKEN_STORE"] = fakeUserToken // pasted into the wrong variable
	_, _, err := h.run("status")
	if err == nil || !strings.Contains(err.Error(), "ZENTRI_TOKEN_STORE must be auto, file or keychain") {
		t.Fatalf("err = %v", err)
	}
}

// TestAFileTokenMovesToTheKeychainOnFirstUse covers a login from before zt
// used the keychain: the first command that loads the token moves it, and
// zt status says where it is.
func TestAFileTokenMovesToTheKeychainOnFirstUse(t *testing.T) {
	h := newHarness(t)
	h.login() // the token is in the file
	if !h.configHolds() {
		t.Fatal("setup: the config file lacks the token")
	}
	out, _, err := h.run("status")
	if err != nil {
		t.Fatal(err)
	}
	if h.configHolds() {
		t.Fatal("the config file still holds the token")
	}
	if tok, err := h.keyring.Get(local.KeychainService, h.account()); err != nil || tok != fakeUserToken {
		t.Fatalf("the keychain does not hold the token: %v", err)
	}
	if !strings.Contains(out, "Token in the OS keychain (service zentri, account "+h.account()+").") {
		t.Fatalf("status does not say where the token is:\n%s", out)
	}
	if me := h.api.find("GET", "/v1/me"); len(me) == 0 || me[len(me)-1].Auth != "Bearer "+fakeUserToken {
		t.Fatal("status did not send the token from the keychain")
	}
}

func TestStatusSaysWhyTheTokenStayedInTheFile(t *testing.T) {
	h := newHarness(t)
	h.login()
	h.keyring.Err = errors.New("exit status 36")
	out, _, err := h.run("status")
	if err != nil {
		t.Fatal(err)
	}
	if !h.configHolds() {
		t.Fatal("the file lost the token although the keychain did not take it")
	}
	if !strings.Contains(out, "Token in "+h.env["ZENTRI_CONFIG"]+" (mode 0600).") || !strings.Contains(out, "The OS keychain did not take it: exit status 36") {
		t.Fatalf("status:\n%s", out)
	}
	out, _, err = h.run("status", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		TokenStore    string `json:"token_store"`
		KeychainError string `json:"keychain_error"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if got.TokenStore != "file" || got.KeychainError != "exit status 36" {
		t.Fatalf("status --json = %+v", got)
	}
}

func TestLogoutRemovesTheTokenFromBothStores(t *testing.T) {
	h := newHarness(t)
	h.serveRedeem()
	if _, _, err := h.run("login", "--server", h.api.srv.URL, "--invite", fakeInvite, "--project", "web"); err != nil {
		t.Fatal(err)
	}
	out, _, err := h.run("logout")
	if err != nil {
		t.Fatal(err)
	}
	if h.keyring.Len() != 0 || h.configHolds() {
		t.Fatalf("a token survived logout: %d keychain entries, file holds it: %v", h.keyring.Len(), h.configHolds())
	}
	if !strings.Contains(out, "Removed your token from the OS keychain (service zentri, account "+h.account()+").") {
		t.Fatalf("logout:\n%s", out)
	}
	if _, _, err := h.run("status"); !errors.Is(err, local.ErrNotLoggedIn) {
		t.Fatalf("status after logout = %v, want ErrNotLoggedIn", err)
	}
	cfg, err := local.ReadConfig(h.env["ZENTRI_CONFIG"])
	if err != nil || cfg.Project != "web" || cfg.Server != h.api.srv.URL {
		t.Fatalf("logout lost the settings: %+v, %v", cfg, err)
	}
	if out, _, err := h.run("logout"); err != nil || !strings.Contains(out, "No token to remove") {
		t.Fatalf("second logout = %q, %v", out, err)
	}

	// A token in the file goes from the file and any copy from the keychain.
	h.login()
	_ = h.keyring.Set(local.KeychainService, h.account(), fakeUserToken)
	out, _, err = h.run("logout")
	if err != nil {
		t.Fatal(err)
	}
	if h.keyring.Len() != 0 || h.configHolds() || !strings.Contains(out, "Removed your token from "+h.env["ZENTRI_CONFIG"]+".") {
		t.Fatalf("logout of a file token:\n%s", out)
	}
}

func TestDoctorSaysWhereTheTokenIs(t *testing.T) {
	h := newDoctorHarness(t)
	got, _ := h.doctor()
	if c := got["config"]; c.Status != statusOK || !strings.Contains(c.Detail, "token in the OS keychain (service zentri, account alice@"+h.url+")") {
		t.Fatalf("config = %s %q", c.Status, c.Detail)
	}

	h = newDoctorHarness(t)
	h.keyring = nil
	got, _ = h.doctor()
	if c := got["config"]; c.Status != statusWarn || !strings.Contains(c.Detail, "the OS keychain did not take it: no OS keychain answers") {
		t.Fatalf("config with no keychain = %s %q", c.Status, c.Detail)
	}

	h = newDoctorHarness(t)
	h.env["ZENTRI_TOKEN_STORE"] = "file"
	got, _ = h.doctor()
	if c := got["config"]; c.Status != statusOK || !strings.Contains(c.Detail, "(mode 0600)") || h.keyring.Len() != 0 {
		t.Fatalf("config under ZENTRI_TOKEN_STORE=file = %s %q", c.Status, c.Detail)
	}
}
