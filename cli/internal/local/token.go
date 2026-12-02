// SPDX-License-Identifier: Apache-2.0

package local

import (
	"errors"
	"fmt"
	"strings"

	"zentri.dev/zentri/cli/internal/keyring"
)

// TokenStore is where the user token lives.
type TokenStore string

const (
	TokenInFile     TokenStore = "file"     // the config file, mode 0600
	TokenInKeychain TokenStore = "keychain" // the OS keychain
)

// TokenPolicy is where zt may keep the user token. ZENTRI_TOKEN_STORE sets
// it (ADR-0016).
type TokenPolicy string

const (
	// PolicyAuto keeps the token in the OS keychain when one answers, else
	// in the config file. It is the default.
	PolicyAuto TokenPolicy = "auto"
	// PolicyFile keeps the token in the config file, and zt never touches
	// the keychain.
	PolicyFile TokenPolicy = "file"
	// PolicyKeychain keeps the token only in the OS keychain, and fails
	// when none answers.
	PolicyKeychain TokenPolicy = "keychain"
)

// ParseTokenPolicy reads the value of ZENTRI_TOKEN_STORE. Empty is
// PolicyAuto. The error leaves the value out, in case it is a token pasted
// into the wrong variable.
func ParseTokenPolicy(s string) (TokenPolicy, error) {
	switch p := TokenPolicy(strings.ToLower(strings.TrimSpace(s))); p {
	case "":
		return PolicyAuto, nil
	case PolicyAuto, PolicyFile, PolicyKeychain:
		return p, nil
	}
	return "", errors.New("ZENTRI_TOKEN_STORE must be auto, file or keychain")
}

// KeychainService is the service of zt's entries in the OS keychain.
const KeychainService = "zentri"

// KeychainAccount is the account of the keychain entry that holds the token
// of handle at server. Each coordinator and user has its own entry.
func KeychainAccount(server, handle string) string {
	return handle + "@" + server
}

// errFileOnly is what a token in the keychain gives under PolicyFile.
var errFileOnly = errors.New("your token is in the OS keychain, and ZENTRI_TOKEN_STORE=file keeps zt out of it; unset ZENTRI_TOKEN_STORE, or run zt login again")

// Tokens keeps the user token where its policy says.
type Tokens struct {
	Policy TokenPolicy
	// Keyring is the OS keychain; nil means this machine has none.
	Keyring keyring.Keyring
}

// Login is a config with its token, as Tokens loads or saves it.
type Login struct {
	Config
	// KeychainErr says why the token is in the config file although the
	// policy prefers the keychain. It is nil otherwise.
	KeychainErr error
}

// Ready fails when the policy is keychain and no keychain answers, so zt
// login can stop before it spends an invite.
func (t Tokens) Ready() error {
	if t.Policy != PolicyKeychain {
		return nil
	}
	_, err := t.get(KeychainAccount("probe", "zt"))
	if err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return fmt.Errorf("ZENTRI_TOKEN_STORE=keychain, but %w", err)
	}
	return nil
}

// Load reads the config and its token. A token in the file moves to the
// keychain when the policy allows it, and the file loses it only once the
// keychain gives it back intact. Under PolicyAuto a keychain that fails
// leaves the token in the file, and Login.KeychainErr says why.
func (t Tokens) Load(path string) (Login, error) {
	c, err := LoadConfig(path)
	if err != nil {
		return Login{}, err
	}
	if c.TokenStore == TokenInKeychain {
		if t.Policy == PolicyFile {
			return Login{}, errFileOnly
		}
		acct := KeychainAccount(c.Server, c.Handle)
		tok, err := t.get(acct)
		switch {
		case errors.Is(err, keyring.ErrNotFound):
			return Login{}, fmt.Errorf("the OS keychain holds no token for %s: %w", acct, ErrNotLoggedIn)
		case err != nil:
			return Login{}, fmt.Errorf("read your token from the OS keychain: %w", err)
		}
		c.Token = tok
		return Login{Config: c}, nil
	}
	if t.Policy == PolicyFile {
		return Login{Config: c}, nil
	}
	if err := t.put(c); err != nil {
		if t.Policy == PolicyKeychain {
			return Login{}, fmt.Errorf("ZENTRI_TOKEN_STORE=keychain, but zt could not move your token there from %s: %w", path, err)
		}
		return Login{Config: c, KeychainErr: err}, nil
	}
	moved := c
	moved.TokenStore = TokenInKeychain
	if err := SaveConfig(path, moved); err != nil {
		// The keychain holds a copy, and the file still holds the token.
		if t.Policy == PolicyKeychain {
			return Login{}, fmt.Errorf("drop the token from %s: %w", path, err)
		}
		return Login{Config: c, KeychainErr: fmt.Errorf("drop the token from %s: %w", path, err)}, nil
	}
	return Login{Config: moved}, nil
}

// Save writes a new login: the token to the keychain or the config file, as
// the policy says, and then the config. Under PolicyAuto a keychain that
// fails leaves the token in the file, and Login.KeychainErr says why. The
// keychain entry of the login this one replaces goes.
func (t Tokens) Save(path string, c Config) (Login, error) {
	prev, _ := ReadConfig(path)
	var kerr error
	c.TokenStore = TokenInFile
	if t.Policy != PolicyFile {
		if kerr = t.put(c); kerr == nil {
			c.TokenStore = TokenInKeychain
		} else if t.Policy == PolicyKeychain {
			return Login{}, fmt.Errorf("ZENTRI_TOKEN_STORE=keychain, but %w", kerr)
		}
	}
	if err := SaveConfig(path, c); err != nil {
		return Login{}, err
	}
	if t.Policy != PolicyFile && prev.TokenStore == TokenInKeychain && prev.Server != "" && prev.Handle != "" {
		if old := KeychainAccount(prev.Server, prev.Handle); old != KeychainAccount(c.Server, c.Handle) {
			// The entry is the replaced login's token. A keychain that fails
			// here keeps it, as the old config file kept the old token.
			_ = t.del(old)
		}
	}
	return Login{Config: c, KeychainErr: kerr}, nil
}

// Removed says where Tokens.Remove found a token to remove.
type Removed struct {
	Keychain bool   // the keychain entry, under Account
	Account  string // the keychain account, when the config names one
	File     bool   // the config file
}

// Remove forgets the token. It deletes the keychain entry unless the policy
// is file, then rewrites the config without the token and keeps the other
// settings. Removing a token that is already gone is no error.
func (t Tokens) Remove(path string) (Removed, error) {
	c, err := ReadConfig(path)
	if errors.Is(err, ErrNotLoggedIn) {
		return Removed{}, nil
	}
	if err != nil {
		return Removed{}, err
	}
	var r Removed
	inKeychain := c.Token == "" && c.TokenStore == TokenInKeychain
	if c.Server != "" && c.Handle != "" {
		r.Account = KeychainAccount(c.Server, c.Handle)
	}
	switch {
	case inKeychain && t.Policy == PolicyFile:
		return Removed{}, errFileOnly
	case r.Account != "" && t.Policy != PolicyFile:
		err := t.del(r.Account)
		switch {
		case err == nil:
			r.Keychain = true
		case inKeychain && !errors.Is(err, keyring.ErrNotFound):
			// The keychain holds the only copy, so keep the config that
			// finds it until the entry is gone.
			return Removed{}, fmt.Errorf("remove your token from the OS keychain: %w", err)
		}
		// A token in the file was never in the keychain, unless a move was
		// cut short; the keychain failing then only keeps that copy.
	}
	if c.Token == "" && c.TokenStore == "" {
		return r, nil
	}
	r.File = c.Token != ""
	c.Token, c.TokenStore = "", ""
	if err := SaveConfig(path, c); err != nil {
		return r, err
	}
	return r, nil
}

// put writes c's token to the keychain and reads it back.
func (t Tokens) put(c Config) error {
	if c.Handle == "" {
		return errors.New("the config names no handle to file the token under; run zt login again")
	}
	acct := KeychainAccount(c.Server, c.Handle)
	if t.Keyring == nil {
		return keyring.ErrUnavailable
	}
	if err := t.Keyring.Set(KeychainService, acct, c.Token); err != nil {
		return err
	}
	got, err := t.get(acct)
	if err != nil {
		return fmt.Errorf("read the token back: %w", err)
	}
	if got != c.Token {
		return errors.New("the OS keychain gave back a different token")
	}
	return nil
}

func (t Tokens) get(acct string) (string, error) {
	if t.Keyring == nil {
		return "", keyring.ErrUnavailable
	}
	return t.Keyring.Get(KeychainService, acct)
}

func (t Tokens) del(acct string) error {
	if t.Keyring == nil {
		return keyring.ErrUnavailable
	}
	return t.Keyring.Delete(KeychainService, acct)
}
