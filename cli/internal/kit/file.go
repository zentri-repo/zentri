// SPDX-License-Identifier: Apache-2.0

// Package kit prepares a worktree for the agent that zt start launches in
// it: the .zentri directory with the session info, the git hooks and the
// agent's Zentri kit, plus the environment and arguments that make the agent
// load them (ADR-0007 sections 8 and 9). Kit files carry no secret.
package kit

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
)

// writeFile replaces path with data and mode, atomically. A file that
// already holds data with mode is left alone, so rewriting is a no-op.
func writeFile(path string, data []byte, mode os.FileMode) (err error) {
	if old, rerr := os.ReadFile(path); rerr == nil && bytes.Equal(old, data) { //nolint:gosec // G304: a kit path this package chose.
		if fi, serr := os.Stat(path); serr == nil && fi.Mode().Perm() == mode {
			return nil
		}
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("kit: %w", err)
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("kit: %w", err)
	}
	defer func() {
		if err != nil {
			_ = os.Remove(tmp.Name())
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("kit: %w", err)
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("kit: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("kit: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("kit: %w", err)
	}
	return nil
}
