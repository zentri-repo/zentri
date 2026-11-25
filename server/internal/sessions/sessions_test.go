// SPDX-License-Identifier: Apache-2.0

package sessions

import (
	"testing"

	"zentri.dev/zentri/server/internal/domain"
)

// TestStateMachine pins every pair of states. Each row lists the states its
// source may move to.
func TestStateMachine(t *testing.T) {
	const (
		st = domain.SessionStarting
		ru = domain.SessionRunning
		wh = domain.SessionWaitingHuman
		id = domain.SessionIdle
		do = domain.SessionDone
		fa = domain.SessionFailed
		ab = domain.SessionAbandoned
	)
	allowed := map[domain.SessionStatus][]domain.SessionStatus{
		st: {ru, fa, ab},
		ru: {wh, id, do, fa, ab},
		wh: {ru, do, fa, ab},
		id: {ru, do, fa, ab},
		do: {},
		fa: {},
		ab: {},
	}
	if len(allowed) != len(domain.SessionStatuses) {
		t.Fatalf("test covers %d states, domain has %d", len(allowed), len(domain.SessionStatuses))
	}
	for _, from := range domain.SessionStatuses {
		for _, to := range domain.SessionStatuses {
			want := false
			for _, a := range allowed[from] {
				want = want || a == to
			}
			if got := CanTransition(from, to); got != want {
				t.Errorf("CanTransition(%s, %s) = %v, want %v", from, to, got, want)
			}
		}
	}
}

func TestTerminalStatesHaveNoExit(t *testing.T) {
	for _, s := range domain.SessionStatuses {
		if s.Terminal() && len(transitions[s]) != 0 {
			t.Errorf("terminal state %s has transitions %v", s, transitions[s])
		}
		if !s.Terminal() && !CanTransition(s, domain.SessionAbandoned) {
			t.Errorf("live state %s cannot be abandoned, so the sweeper could not end it", s)
		}
	}
}
