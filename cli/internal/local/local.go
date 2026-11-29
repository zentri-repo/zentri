// SPDX-License-Identifier: Apache-2.0

// Package local keeps the CLI's files on this machine: the config with the
// user token, and per-session records and session-token files. Every file is
// written 0600 through a temp file and a rename, in a 0700 directory, and a
// secret file that others can read is refused, not trusted.
package local

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"zentri.dev/zentri/pkg/launcher"
)

// ErrNotLoggedIn means there is no config file yet.
var ErrNotLoggedIn = errors.New("not logged in; run zt login --server URL --invite CODE")

// Config is the CLI's config file.
type Config struct {
	Server  string `json:"server"`
	Token   string `json:"token"` // the user token; secret
	Handle  string `json:"handle,omitempty"`
	Project string `json:"project,omitempty"` // default project name or ID
	Agent   string `json:"agent,omitempty"`   // default agent command line
	// Launcher is the default launcher, "local-dev" or "openshell".
	Launcher string `json:"launcher,omitempty"`
}

// ConfigPath returns $ZENTRI_CONFIG, else $XDG_CONFIG_HOME/zentri/config.json
// when XDG_CONFIG_HOME is absolute, else the OS config dir.
func ConfigPath(getenv func(string) string) (string, error) {
	if p := getenv("ZENTRI_CONFIG"); p != "" {
		return filepath.Abs(p)
	}
	// The XDG spec says to ignore a relative XDG_CONFIG_HOME.
	if dir := getenv("XDG_CONFIG_HOME"); filepath.IsAbs(dir) {
		return filepath.Join(dir, "zentri", "config.json"), nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("config dir: %w; set ZENTRI_CONFIG", err)
	}
	return filepath.Join(dir, "zentri", "config.json"), nil
}

// LoadConfig reads the config. It returns ErrNotLoggedIn when the file is
// missing and refuses one that others can read.
func LoadConfig(path string) (Config, error) {
	b, err := readPrivate(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Config{}, ErrNotLoggedIn
	}
	if err != nil {
		return Config{}, err
	}
	var c Config
	if err := json.Unmarshal(b, &c); err != nil {
		return Config{}, fmt.Errorf("config %s: %w", path, err)
	}
	if c.Server == "" || c.Token == "" {
		return Config{}, fmt.Errorf("config %s holds no server or token: %w", path, ErrNotLoggedIn)
	}
	return c, nil
}

// SaveConfig writes the config atomically, 0600 in a 0700 directory.
func SaveConfig(path string, c Config) error {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return writePrivate(path, append(b, '\n'))
}

// StateDir returns $XDG_STATE_HOME/zentri when XDG_STATE_HOME is absolute,
// else ~/.local/state/zentri.
func StateDir(getenv func(string) string) (string, error) {
	if dir := getenv("XDG_STATE_HOME"); filepath.IsAbs(dir) {
		return filepath.Join(dir, "zentri"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("state dir: %w; set XDG_STATE_HOME", err)
	}
	return filepath.Join(home, ".local", "state", "zentri"), nil
}

// Local session states.
const (
	StateLive = "live"
	StateDone = "done"
)

// Record is what this machine remembers about a session it launched. It
// holds no secret: the token lives in TokenFile.
type Record struct {
	SessionID string          `json:"session_id"`
	IntentID  string          `json:"intent_id"`
	ProjectID string          `json:"project_id"`
	Server    string          `json:"server"`
	Handle    string          `json:"handle"`
	Summary   string          `json:"summary"`
	TokenFile string          `json:"token_file"`
	Launcher  launcher.Handle `json:"launcher"`
	State     string          `json:"state"`
	CreatedAt time.Time       `json:"created_at"`
	EndedAt   *time.Time      `json:"ended_at,omitempty"`
}

// Store keeps session records and token files under one directory.
type Store struct {
	Dir string // <state dir>/sessions
}

// NewStore returns the store under the state dir.
func NewStore(getenv func(string) string) (Store, error) {
	dir, err := StateDir(getenv)
	if err != nil {
		return Store{}, err
	}
	return Store{Dir: filepath.Join(dir, "sessions")}, nil
}

// TokenPath is where a session's token lives.
func (s Store) TokenPath(sessionID string) string {
	return filepath.Join(s.Dir, sessionID+".token")
}

func (s Store) recordPath(sessionID string) string {
	return filepath.Join(s.Dir, sessionID+".json")
}

// WriteToken stores a session token 0600 and returns its path.
func (s Store) WriteToken(sessionID, token string) (string, error) {
	p := s.TokenPath(sessionID)
	return p, writePrivate(p, []byte(token+"\n"))
}

// RemoveSessionFiles deletes a session's token file and the state file
// next to it. A missing file is fine.
func (s Store) RemoveSessionFiles(sessionID string) error {
	tok := s.TokenPath(sessionID)
	var errs []error
	for _, p := range []string{tok, StatePath(tok)} {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// ReadToken reads a token file, refusing one that others can read.
func ReadToken(path string) (string, error) {
	b, err := readPrivate(path)
	if err != nil {
		return "", err
	}
	tok := strings.TrimSpace(string(b))
	if tok == "" {
		return "", fmt.Errorf("token file %s is empty", path)
	}
	return tok, nil
}

// Save writes a record.
func (s Store) Save(r Record) error {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return writePrivate(s.recordPath(r.SessionID), append(b, '\n'))
}

// List returns every record, oldest first. A missing directory is an empty
// list.
func (s Store) List() ([]Record, error) {
	paths, err := filepath.Glob(filepath.Join(s.Dir, "*.json"))
	if err != nil {
		return nil, err
	}
	recs := make([]Record, 0, len(paths))
	for _, p := range paths {
		b, err := os.ReadFile(p) //nolint:gosec // G304: a path the store itself wrote.
		if err != nil {
			return nil, err
		}
		var r Record
		if err := json.Unmarshal(b, &r); err != nil {
			return nil, fmt.Errorf("session record %s: %w", p, err)
		}
		recs = append(recs, r)
	}
	slices.SortFunc(recs, func(a, b Record) int { return a.CreatedAt.Compare(b.CreatedAt) })
	return recs, nil
}

// readPrivate reads a secret file and refuses it when its group or others
// have any permission, because the secret may already have leaked.
func readPrivate(path string) ([]byte, error) {
	return readOwnerOnly(path, fmt.Sprintf("so other users may read the token in it; run chmod 600 %s, and revoke the token if others could read it", path))
}

// readOwnerOnly reads path and refuses it when its group or others have any
// permission. why says what such a mode exposes.
func readOwnerOnly(path, why string) ([]byte, error) {
	f, err := os.Open(path) //nolint:gosec // G304: the user's own config or state path.
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("%s has mode %04o, %s", path, fi.Mode().Perm(), why)
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return b, nil
}

// writePrivate writes data to path atomically: a 0600 temp file in the same
// directory, then a rename. It creates the directory 0700 and leaves the mode
// of an existing directory alone.
func writePrivate(path string, data []byte) (err error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(tmp.Name())
		}
	}()
	// CreateTemp makes the file 0600 already; the Chmod keeps that true
	// whatever the platform does.
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
