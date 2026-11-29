// SPDX-License-Identifier: Apache-2.0

package local

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// SessionInfo is .zentri/session.json in a session's worktree: what the
// hooks need to know about the session that is not in their environment. It
// never holds the token, and the agent can write it, so it holds nothing a
// hook trusts for a security decision; that is SessionState.
type SessionInfo struct {
	SessionID  string `json:"session_id"`
	ProjectID  string `json:"project_id"`
	Server     string `json:"server"`
	Agent      string `json:"agent"` // claude, codex, opencode, or another program's name
	BaseCommit string `json:"base_commit"`
	// HooksPath is the repository's core.hooksPath as configured before
	// Zentri pointed git at its own hooks; empty when it was unset.
	HooksPath string `json:"hooks_path"`
}

// SessionInfoPath is where a worktree keeps its session info.
func SessionInfoPath(worktree string) string {
	return filepath.Join(worktree, ".zentri", "session.json")
}

// WriteSessionInfo writes a worktree's session info, 0600.
func WriteSessionInfo(worktree string, info SessionInfo) error {
	b, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		return err
	}
	return writePrivate(SessionInfoPath(worktree), append(b, '\n'))
}

// ReadSessionInfo reads a worktree's session info.
func ReadSessionInfo(worktree string) (SessionInfo, error) {
	var info SessionInfo
	b, err := os.ReadFile(SessionInfoPath(worktree)) //nolint:gosec // G304: a file zt start wrote into the session's worktree.
	if err != nil {
		return info, err
	}
	if err := json.Unmarshal(b, &info); err != nil {
		return info, fmt.Errorf("%s: %w", SessionInfoPath(worktree), err)
	}
	return info, nil
}
