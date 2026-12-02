// SPDX-License-Identifier: Apache-2.0

package local

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"zentri.dev/zentri/cli/internal/keyring"
)

const (
	testToken  = "zt_u_0123456789abcdefghijklmnopqrstuvwxyzABCDEFG"
	testServer = "https://zentri.example.com"
)

func configFile(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "zentri", "config.json")
}

func alice() Config {
	return Config{Server: testServer, Token: testToken, Handle: "alice", Project: "web"}
}

// fileHolds reports whether the config file's bytes hold the token.
func fileHolds(t *testing.T, path, token string) bool {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Contains(string(b), token)
}

// untouchable fails the test on any call: the policy said not to touch the
// keychain.
type untouchable struct{ t *testing.T }

func (u untouchable) Get(string, string) (string, error) {
	u.t.Fatal("zt read the keychain")
	return "", nil
}

func (u untouchable) Set(string, string, string) error {
	u.t.Fatal("zt wrote the keychain")
	return nil
}

func (u untouchable) Delete(string, string) error {
	u.t.Fatal("zt deleted from the keychain")
	return nil
}

// forgetful stores nothing it is given, as a keychain whose write fails
// without saying so.
type forgetful struct{ keyring.Memory }

func (f *forgetful) Set(service, account, _ string) error {
	return f.Memory.Set(service, account, "something else")
}

func TestParseTokenPolicy(t *testing.T) {
	for in, want := range map[string]TokenPolicy{"": PolicyAuto, "auto": PolicyAuto, " File ": PolicyFile, "keychain": PolicyKeychain} {
		if got, err := ParseTokenPolicy(in); err != nil || got != want {
			t.Errorf("ParseTokenPolicy(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	_, err := ParseTokenPolicy(testToken)
	if err == nil || strings.Contains(err.Error(), testToken) {
		t.Fatalf("err = %v, want a refusal that does not echo the value", err)
	}
}

func TestSaveKeepsTheTokenInTheKeychainNotTheFile(t *testing.T) {
	path := configFile(t)
	kr := &keyring.Memory{}
	tokens := Tokens{Policy: PolicyAuto, Keyring: kr}

	l, err := tokens.Save(path, alice())
	if err != nil {
		t.Fatal(err)
	}
	if l.TokenStore != TokenInKeychain || l.KeychainErr != nil {
		t.Fatalf("saved to %q (%v), want the keychain", l.TokenStore, l.KeychainErr)
	}
	if fileHolds(t, path, testToken) {
		t.Fatal("the config file holds the token")
	}
	if got, err := kr.Get(KeychainService, KeychainAccount(testServer, "alice")); err != nil || got != testToken {
		t.Fatalf("keychain entry = %v; want the token", err)
	}
	loaded, err := tokens.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Token != testToken || loaded.TokenStore != TokenInKeychain || loaded.Project != "web" {
		t.Fatalf("loaded store %q, project %q, token match %v", loaded.TokenStore, loaded.Project, loaded.Token == testToken)
	}
}

func TestAutoFallsBackToTheFileWhenNoKeychainAnswers(t *testing.T) {
	for name, kr := range map[string]keyring.Keyring{
		"none":    nil,
		"failing": &keyring.Memory{Err: keyring.ErrUnavailable},
		"lying":   &forgetful{},
	} {
		t.Run(name, func(t *testing.T) {
			path := configFile(t)
			tokens := Tokens{Policy: PolicyAuto, Keyring: kr}
			l, err := tokens.Save(path, alice())
			if err != nil {
				t.Fatal(err)
			}
			if l.TokenStore != TokenInFile || l.KeychainErr == nil {
				t.Fatalf("saved to %q (%v), want the file and a reason", l.TokenStore, l.KeychainErr)
			}
			if !fileHolds(t, path, testToken) {
				t.Fatal("the config file lacks the token")
			}
			loaded, err := tokens.Load(path)
			if err != nil || loaded.Token != testToken || loaded.TokenStore != TokenInFile {
				t.Fatalf("Load = %q, %v", loaded.TokenStore, err)
			}
		})
	}
}

func TestFilePolicyNeverTouchesTheKeychain(t *testing.T) {
	path := configFile(t)
	tokens := Tokens{Policy: PolicyFile, Keyring: untouchable{t}}
	l, err := tokens.Save(path, alice())
	if err != nil {
		t.Fatal(err)
	}
	if l.TokenStore != TokenInFile || !fileHolds(t, path, testToken) {
		t.Fatalf("saved to %q, want the file", l.TokenStore)
	}
	if _, err := tokens.Load(path); err != nil {
		t.Fatal(err)
	}
	if r, err := tokens.Remove(path); err != nil || !r.File || r.Keychain {
		t.Fatalf("Remove = %+v, %v", r, err)
	}
}

func TestKeychainPolicyFailsWithoutAKeychain(t *testing.T) {
	path := configFile(t)
	tokens := Tokens{Policy: PolicyKeychain}
	if err := tokens.Ready(); !errors.Is(err, keyring.ErrUnavailable) {
		t.Fatalf("Ready = %v, want ErrUnavailable", err)
	}
	if _, err := tokens.Save(path, alice()); !errors.Is(err, keyring.ErrUnavailable) {
		t.Fatalf("Save = %v, want ErrUnavailable", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Save wrote a config with no keychain: %v", err)
	}
	if err := (Tokens{Policy: PolicyKeychain, Keyring: &keyring.Memory{}}).Ready(); err != nil {
		t.Fatalf("Ready with a keychain = %v", err)
	}
}

func TestAFileTokenMovesToTheKeychainAfterItReadsBack(t *testing.T) {
	path := configFile(t)
	if err := SaveConfig(path, alice()); err != nil { // a login from before the keychain
		t.Fatal(err)
	}
	kr := &keyring.Memory{}
	l, err := Tokens{Policy: PolicyAuto, Keyring: kr}.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if l.Token != testToken || l.TokenStore != TokenInKeychain {
		t.Fatalf("loaded from %q", l.TokenStore)
	}
	if fileHolds(t, path, testToken) {
		t.Fatal("the config file still holds the token after the move")
	}
	again, err := Tokens{Policy: PolicyAuto, Keyring: kr}.Load(path)
	if err != nil || again.Token != testToken || kr.Len() != 1 {
		t.Fatalf("second Load = %q, %v, %d entries", again.TokenStore, err, kr.Len())
	}
}

func TestAFileTokenStaysWhenTheKeychainFails(t *testing.T) {
	for name, kr := range map[string]keyring.Keyring{
		"failing": &keyring.Memory{Err: errors.New("exit status 36")},
		"lying":   &forgetful{},
	} {
		t.Run(name, func(t *testing.T) {
			path := configFile(t)
			if err := SaveConfig(path, alice()); err != nil {
				t.Fatal(err)
			}
			l, err := Tokens{Policy: PolicyAuto, Keyring: kr}.Load(path)
			if err != nil {
				t.Fatal(err)
			}
			if l.Token != testToken || l.TokenStore != TokenInFile || l.KeychainErr == nil {
				t.Fatalf("loaded from %q (%v)", l.TokenStore, l.KeychainErr)
			}
			if !fileHolds(t, path, testToken) {
				t.Fatal("the file lost the token although the keychain did not take it")
			}
			if _, err := (Tokens{Policy: PolicyKeychain, Keyring: kr}).Load(path); err == nil {
				t.Fatal("PolicyKeychain used a token the keychain would not take")
			}
		})
	}
}

func TestEachServerAndUserHasItsOwnEntry(t *testing.T) {
	kr := &keyring.Memory{}
	tokens := Tokens{Policy: PolicyAuto, Keyring: kr}
	logins := map[string]Config{
		"ana":       {Server: testServer, Token: "zt_u_ana", Handle: "ana"},
		"ben":       {Server: testServer, Token: "zt_u_ben", Handle: "ben"},
		"ana-other": {Server: "https://other.example.com", Token: "zt_u_ana2", Handle: "ana"},
	}
	paths := map[string]string{}
	for name, c := range logins {
		paths[name] = configFile(t)
		if _, err := tokens.Save(paths[name], c); err != nil {
			t.Fatal(err)
		}
	}
	for name, c := range logins {
		l, err := tokens.Load(paths[name])
		if err != nil || l.Token != c.Token {
			t.Fatalf("%s loaded %v, %v", name, l.Token == c.Token, err)
		}
	}
	if kr.Len() != 3 {
		t.Fatalf("%d keychain entries, want 3", kr.Len())
	}
}

func TestLoggingInElsewhereDropsTheOldEntry(t *testing.T) {
	path := configFile(t)
	kr := &keyring.Memory{}
	tokens := Tokens{Policy: PolicyAuto, Keyring: kr}
	if _, err := tokens.Save(path, alice()); err != nil {
		t.Fatal(err)
	}
	if _, err := tokens.Save(path, Config{Server: "https://other.example.com", Token: "zt_u_new", Handle: "alice"}); err != nil {
		t.Fatal(err)
	}
	if _, err := kr.Get(KeychainService, KeychainAccount(testServer, "alice")); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatalf("the replaced login's entry is still there: %v", err)
	}
	if kr.Len() != 1 {
		t.Fatalf("%d keychain entries, want 1", kr.Len())
	}
}

func TestRemoveClearsBothStoresAndKeepsSettings(t *testing.T) {
	path := configFile(t)
	kr := &keyring.Memory{}
	tokens := Tokens{Policy: PolicyAuto, Keyring: kr}
	if _, err := tokens.Save(path, alice()); err != nil {
		t.Fatal(err)
	}
	r, err := tokens.Remove(path)
	if err != nil || !r.Keychain || r.File {
		t.Fatalf("Remove = %+v, %v", r, err)
	}
	if kr.Len() != 0 {
		t.Fatal("the keychain entry survived")
	}
	if _, err := tokens.Load(path); !errors.Is(err, ErrNotLoggedIn) {
		t.Fatalf("Load after Remove = %v, want ErrNotLoggedIn", err)
	}
	c, err := ReadConfig(path)
	if err != nil || c.Project != "web" || c.Server != testServer {
		t.Fatalf("settings after Remove = %+v, %v", c, err)
	}
	if r, err := tokens.Remove(path); err != nil || r.Keychain || r.File {
		t.Fatalf("second Remove = %+v, %v", r, err)
	}
	if r, err := tokens.Remove(configFile(t)); err != nil || r.Keychain || r.File {
		t.Fatalf("Remove with no config = %+v, %v", r, err)
	}

	// A token in the file goes from the file, and any copy from the keychain.
	if err := SaveConfig(path, alice()); err != nil {
		t.Fatal(err)
	}
	_ = kr.Set(KeychainService, KeychainAccount(testServer, "alice"), testToken)
	if r, err := tokens.Remove(path); err != nil || !r.Keychain || !r.File || fileHolds(t, path, testToken) || kr.Len() != 0 {
		t.Fatalf("Remove of a file token = %+v, %v", r, err)
	}
}

func TestRemoveKeepsTheConfigWhenTheKeychainKeepsTheToken(t *testing.T) {
	path := configFile(t)
	kr := &keyring.Memory{}
	if _, err := (Tokens{Policy: PolicyAuto, Keyring: kr}).Save(path, alice()); err != nil {
		t.Fatal(err)
	}
	kr.Err = errors.New("exit status 51")
	if _, err := (Tokens{Policy: PolicyAuto, Keyring: kr}).Remove(path); err == nil {
		t.Fatal("Remove claimed success while the keychain kept the token")
	}
	if _, err := (Tokens{Policy: PolicyFile}).Remove(path); err == nil || !strings.Contains(err.Error(), "ZENTRI_TOKEN_STORE=file") {
		t.Fatalf("Remove under PolicyFile = %v, want a refusal that names the variable", err)
	}
	if c, err := LoadConfig(path); err != nil || c.TokenStore != TokenInKeychain {
		t.Fatalf("the config lost track of the token: %+v, %v", c, err)
	}
}

func TestAKeychainTokenUnderFilePolicyIsRefused(t *testing.T) {
	path := configFile(t)
	if _, err := (Tokens{Policy: PolicyAuto, Keyring: &keyring.Memory{}}).Save(path, alice()); err != nil {
		t.Fatal(err)
	}
	_, err := Tokens{Policy: PolicyFile, Keyring: untouchable{t}}.Load(path)
	if err == nil || !strings.Contains(err.Error(), "ZENTRI_TOKEN_STORE=file") {
		t.Fatalf("err = %v, want a refusal that names the variable", err)
	}
}

func TestAMissingKeychainEntryIsNotLoggedIn(t *testing.T) {
	path := configFile(t)
	kr := &keyring.Memory{}
	if _, err := (Tokens{Policy: PolicyAuto, Keyring: kr}).Save(path, alice()); err != nil {
		t.Fatal(err)
	}
	_ = kr.Delete(KeychainService, KeychainAccount(testServer, "alice"))
	if _, err := (Tokens{Policy: PolicyAuto, Keyring: kr}).Load(path); !errors.Is(err, ErrNotLoggedIn) {
		t.Fatalf("err = %v, want ErrNotLoggedIn", err)
	}
}
