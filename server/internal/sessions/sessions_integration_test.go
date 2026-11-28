// SPDX-License-Identifier: Apache-2.0

//go:build integration

package sessions_test

import (
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/audit"
	"zentri.dev/zentri/server/internal/claims"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/sessions"
	"zentri.dev/zentri/server/internal/testdb"
)

func activeClaims(t *testing.T, w *testdb.World, session uuid.UUID) int {
	t.Helper()
	var n int
	if err := w.Owner.QueryRow(testdb.Ctx(t),
		`SELECT count(*) FROM file_claims WHERE session_id = $1 AND released_at IS NULL`, session).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func releaseReasons(t *testing.T, w *testdb.World, session uuid.UUID) []string {
	t.Helper()
	rows, err := w.Owner.Query(testdb.Ctx(t),
		`SELECT DISTINCT release_reason FROM file_claims WHERE session_id = $1 AND released_at IS NOT NULL`, session)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var r string
		if err := rows.Scan(&r); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

func mustUnauthenticated(t *testing.T, w *testdb.World, token string) {
	t.Helper()
	_, err := w.Auth.Authenticate(testdb.Ctx(t), token)
	if ae, ok := apperr.As(err); !ok || ae.Status != 401 {
		t.Fatalf("authenticate = %v, want 401", err)
	}
}

func verifyChain(t *testing.T, w *testdb.World) {
	t.Helper()
	rep, err := audit.Verify(testdb.Ctx(t), w.App)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.OK() {
		t.Fatalf("audit chain broken at seq %d: %s", rep.BrokenSeq, rep.Reason)
	}
}

func TestSweeperAbandonsSilentSessions(t *testing.T) {
	w := testdb.NewWorld(t)
	ctx := testdb.Ctx(t)
	eng := w.User(t, "eng", domain.RoleEngineer)
	proj := w.Project(t, "core")
	quiet, quietTok := w.Session(t, eng, proj.ID)
	alive, aliveTok := w.Session(t, eng, proj.ID)
	for _, s := range []struct {
		id  uuid.UUID
		tok testdb.Caller
	}{{quiet.ID, quietTok}, {alive.ID, aliveTok}} {
		if _, err := w.Claims.Request(ctx, s.tok.P.Actor(), s.id, []string{"shared/" + s.id.String()}, claims.Options{}); err != nil {
			t.Fatal(err)
		}
	}

	w.Clock.Advance(9 * time.Minute)
	if _, _, err := w.Sessions.Heartbeat(ctx, alive.ID, nil); err != nil {
		t.Fatal(err)
	}
	res, err := w.Sessions.SweepOnce(ctx)
	if err != nil || res.Abandoned != 0 {
		t.Fatalf("sweep at 9 minutes = %+v, %v, want nothing abandoned", res, err)
	}

	w.Clock.Advance(2 * time.Minute) // quiet: 11 minutes silent. alive: 2.
	res, err = w.Sessions.SweepOnce(ctx)
	if err != nil || res.Abandoned != 1 {
		t.Fatalf("sweep at 11 minutes = %+v, %v, want one abandoned", res, err)
	}

	got, err := w.Sessions.Get(ctx, quiet.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != domain.SessionAbandoned || got.EndedAt == nil {
		t.Fatalf("quiet session = %s, ended %v, want abandoned", got.Status, got.EndedAt)
	}
	if n := activeClaims(t, w, quiet.ID); n != 0 {
		t.Errorf("abandoned session still holds %d claims", n)
	}
	if r := releaseReasons(t, w, quiet.ID); len(r) != 1 || r[0] != string(domain.ReleaseSessionEnd) {
		t.Errorf("release reasons = %v, want [session_end]", r)
	}
	mustUnauthenticated(t, w, quietTok.Token)

	if got, err := w.Sessions.Get(ctx, alive.ID); err != nil || got.Status.Terminal() {
		t.Fatalf("alive session = %+v, %v, want still live", got, err)
	}
	if n := activeClaims(t, w, alive.ID); n != 1 {
		t.Errorf("alive session holds %d claims, want 1", n)
	}

	// An abandoned session stays abandoned. Another sweep changes nothing.
	if res, err := w.Sessions.SweepOnce(ctx); err != nil || res.Abandoned != 0 {
		t.Fatalf("second sweep = %+v, %v", res, err)
	}
	verifyChain(t, w)
}

// A coordinator that was down could not receive heartbeats, so a restart
// counts every session's silence from the restart.
func TestSweeperCountsSilenceFromRestart(t *testing.T) {
	w := testdb.NewWorld(t)
	ctx := testdb.Ctx(t)
	eng := w.User(t, "eng", domain.RoleEngineer)
	s, tok := w.Session(t, eng, w.Project(t, "core").ID)

	// Thirty silent minutes, then the coordinator restarts.
	w.Clock.Advance(30 * time.Minute)
	restarted := sessions.NewService(w.App, w.Clock, w.Claims, w.Metrics, slog.New(slog.DiscardHandler))
	sweep := func(when string, want int) {
		t.Helper()
		res, err := restarted.SweepOnce(ctx)
		if err != nil || res.Abandoned != want {
			t.Fatalf("sweep %s = %+v, %v, want %d abandoned", when, res, err, want)
		}
	}
	sweep("right after the restart", 0)
	w.Clock.Advance(sessions.AbandonAfter - time.Second)
	sweep("just inside AbandonAfter of the restart", 0)
	if got, err := w.Sessions.Get(ctx, s.ID); err != nil || got.Status.Terminal() {
		t.Fatalf("session before AbandonAfter = %+v, %v, want live", got, err)
	}

	w.Clock.Advance(2 * time.Second)
	sweep("AbandonAfter past the restart", 1)
	if got, err := w.Sessions.Get(ctx, s.ID); err != nil || got.Status != domain.SessionAbandoned {
		t.Fatalf("session after AbandonAfter = %+v, %v, want abandoned", got, err)
	}
	mustUnauthenticated(t, w, tok.Token)
}

func TestStateMachine(t *testing.T) {
	w := testdb.NewWorld(t)
	ctx := testdb.Ctx(t)
	eng := w.User(t, "eng", domain.RoleEngineer)
	proj := w.Project(t, "core")

	t.Run("waiting for a human releases claims but keeps the token", func(t *testing.T) {
		s, tok := w.Session(t, eng, proj.ID)
		actor := tok.P.Actor()
		if _, err := w.Sessions.Transition(ctx, actor, s.ID, domain.SessionRunning); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Claims.Request(ctx, actor, s.ID, []string{"a.go", "b.go"}, claims.Options{}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Sessions.Transition(ctx, actor, s.ID, domain.SessionWaitingHuman); err != nil {
			t.Fatal(err)
		}
		if n := activeClaims(t, w, s.ID); n != 0 {
			t.Errorf("waiting_human session holds %d claims", n)
		}
		if r := releaseReasons(t, w, s.ID); len(r) != 1 || r[0] != string(domain.ReleaseWaitingHuman) {
			t.Errorf("release reasons = %v, want [waiting_human]", r)
		}
		if _, err := w.Auth.Authenticate(ctx, tok.Token); err != nil {
			t.Fatalf("token after waiting_human: %v", err)
		}
		if _, err := w.Sessions.Transition(ctx, actor, s.ID, domain.SessionRunning); err != nil {
			t.Fatalf("back to running: %v", err)
		}
	})

	for _, end := range []domain.SessionStatus{domain.SessionDone, domain.SessionFailed, domain.SessionAbandoned} {
		t.Run("ending as "+string(end)+" releases claims and revokes the token", func(t *testing.T) {
			s, tok := w.Session(t, eng, proj.ID)
			if _, err := w.Claims.Request(ctx, tok.P.Actor(), s.ID, []string{"end/" + string(end)}, claims.Options{}); err != nil {
				t.Fatal(err)
			}
			from := domain.SessionRunning
			if end == domain.SessionFailed {
				from = domain.SessionStarting // starting may fail directly
			}
			if from != domain.SessionStarting {
				if _, err := w.Sessions.Transition(ctx, eng.P.Actor(), s.ID, from); err != nil {
					t.Fatal(err)
				}
			}
			got, err := w.Sessions.Transition(ctx, eng.P.Actor(), s.ID, end)
			if err != nil {
				t.Fatal(err)
			}
			if got.Status != end || got.EndedAt == nil {
				t.Fatalf("session = %s, ended %v", got.Status, got.EndedAt)
			}
			if n := activeClaims(t, w, s.ID); n != 0 {
				t.Errorf("ended session holds %d claims", n)
			}
			mustUnauthenticated(t, w, tok.Token)

			// Terminal states have no way out, not even to themselves.
			for _, to := range []domain.SessionStatus{domain.SessionRunning, end} {
				_, err := w.Sessions.Transition(ctx, eng.P.Actor(), s.ID, to)
				if ae, ok := apperr.As(err); !ok || ae.Code != "invalid_transition" {
					t.Errorf("%s -> %s: err = %v, want invalid_transition", end, to, err)
				}
			}
			_, _, err = w.Sessions.Heartbeat(ctx, s.ID, nil)
			if ae, ok := apperr.As(err); !ok || ae.Code != "session_ended" {
				t.Errorf("heartbeat after end: err = %v, want session_ended", err)
			}
		})
	}

	t.Run("illegal transitions are refused", func(t *testing.T) {
		s, _ := w.Session(t, eng, proj.ID)
		for _, to := range []domain.SessionStatus{domain.SessionIdle, domain.SessionWaitingHuman} {
			if sessions.CanTransition(domain.SessionStarting, to) {
				t.Fatalf("test assumes starting -> %s is illegal", to)
			}
			_, err := w.Sessions.Transition(ctx, eng.P.Actor(), s.ID, to)
			if ae, ok := apperr.As(err); !ok || ae.Code != "invalid_transition" {
				t.Errorf("starting -> %s: err = %v, want invalid_transition", to, err)
			}
		}
		// Moving to the current live state changes nothing.
		if got, err := w.Sessions.Transition(ctx, eng.P.Actor(), s.ID, domain.SessionStarting); err != nil || got.Status != domain.SessionStarting {
			t.Errorf("starting -> starting = %s, %v, want a no-op", got.Status, err)
		}
		_, err := w.Sessions.Transition(ctx, eng.P.Actor(), s.ID, "paused")
		if ae, ok := apperr.As(err); !ok || ae.Status != 400 {
			t.Errorf("unknown status: err = %v, want 400", err)
		}
		_, err = w.Sessions.Transition(ctx, eng.P.Actor(), uuid.Must(uuid.NewV7()), domain.SessionRunning)
		if ae, ok := apperr.As(err); !ok || ae.Status != 404 {
			t.Errorf("unknown session: err = %v, want 404", err)
		}
	})
	verifyChain(t, w)
}

func TestClaimWaitsForTransitionLock(t *testing.T) {
	// Ending a session and claiming on it race. Whichever runs second must
	// see the other's result: no live claim may survive on an ended session.
	w := testdb.NewWorld(t)
	ctx := testdb.Ctx(t)
	eng := w.User(t, "eng", domain.RoleEngineer)
	proj := w.Project(t, "core")
	for i := range 20 {
		s, tok := w.Session(t, eng, proj.ID)
		gate := make(chan struct{})
		errc := make(chan error, 1)
		go func() {
			<-gate
			_, err := w.Claims.Request(ctx, tok.P.Actor(), s.ID, []string{"race.go"}, claims.Options{})
			errc <- err
		}()
		close(gate)
		if _, err := w.Sessions.Transition(ctx, eng.P.Actor(), s.ID, domain.SessionFailed); err != nil {
			t.Fatal(err)
		}
		if err := <-errc; err != nil {
			var ae *apperr.Error
			if !errors.As(err, &ae) || ae.Status >= 500 {
				t.Fatalf("round %d: claim err = %v", i, err)
			}
		}
		if n := activeClaims(t, w, s.ID); n != 0 {
			t.Fatalf("round %d: ended session holds %d claims", i, n)
		}
	}
	verifyChain(t, w)
}
