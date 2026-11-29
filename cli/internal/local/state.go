// SPDX-License-Identifier: Apache-2.0

package local

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// SessionState is <state dir>/sessions/<session>.state, next to the token
// file: what a hook decides security questions with. The agent writes its
// worktree, so this lives outside it, and only zt start writes it.
type SessionState struct {
	SessionID string `json:"session_id"`
	// EditsFailOpen lets an edit through while the coordinator cannot be
	// reached. It is the project's setting when the session started.
	EditsFailOpen bool `json:"edits_fail_open"`
}

// StatePath is the state file that goes with a token file. It never ends
// in .json, which Store.List reads as session records.
func StatePath(tokenFile string) string {
	return strings.TrimSuffix(tokenFile, ".token") + ".state"
}

// WriteState writes a session's state file 0600 next to its token file and
// returns its path.
func (s Store) WriteState(st SessionState) (string, error) {
	b, err := json.Marshal(st)
	if err != nil {
		return "", err
	}
	p := StatePath(s.TokenPath(st.SessionID))
	return p, writePrivate(p, append(b, '\n'))
}

// ReadState reads the state file that goes with tokenFile and checks that
// it belongs to sessionID. It refuses a file its group or others have any
// permission on, since another user could have changed it.
func ReadState(tokenFile, sessionID string) (SessionState, error) {
	if tokenFile == "" {
		return SessionState{}, errors.New("ZENTRI_SESSION_TOKEN_FILE is not set, so the session state file cannot be found")
	}
	p := StatePath(tokenFile)
	b, err := readOwnerOnly(p, "so other users may have changed it; zt start writes it 0600")
	if err != nil {
		return SessionState{}, err
	}
	var st SessionState
	if err := json.Unmarshal(b, &st); err != nil {
		return SessionState{}, fmt.Errorf("%s: %w", p, err)
	}
	if sessionID == "" || st.SessionID != sessionID {
		return SessionState{}, fmt.Errorf("%s belongs to another session", p)
	}
	return st, nil
}
