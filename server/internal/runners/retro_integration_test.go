// SPDX-License-Identifier: Apache-2.0

//go:build integration

package runners_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"zentri.dev/zentri/server/internal/auth"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/runners"
	"zentri.dev/zentri/server/internal/testdb"
)

func (f fixture) setRetro(t *testing.T, on bool) {
	t.Helper()
	res := f.w.Do(t, "PATCH", "/v1/projects/"+f.project.ID.String()+"/dispatch", f.lead.Token, map[string]any{"retro": on})
	var s struct {
		Retro bool `json:"retro"`
	}
	res.JSON(t, &s)
	if res.Status != http.StatusOK || s.Retro != on {
		t.Fatalf("retro %v: %d %s", on, res.Status, res.Body)
	}
}

// runIntent dispatches and leases the intent, asks one question from the
// run when ask is set, and finishes it with outcome.
func (f fixture) runIntent(t *testing.T, id uuid.UUID, outcome string, ask bool, push ...bool) *runners.Lease {
	t.Helper()
	f.dispatch(t, id)
	l := f.lease(t, f.tok)
	if l == nil || l.IntentID != id {
		t.Fatalf("lease %+v", l)
	}
	f.heartbeat(t, l.SessionID)
	if ask {
		res := f.w.Do(t, "POST", "/v1/sessions/"+l.SessionID.String()+"/questions", l.Token,
			map[string]any{"text": "Which table holds the invoices?", "kind": "technical"})
		if res.Status != http.StatusCreated {
			t.Fatalf("ask: %d %s", res.Status, res.Body)
		}
	}
	body := map[string]any{"outcome": outcome}
	if len(push) > 0 && push[0] {
		body["branch"] = "zentri/run-" + l.SessionID.String()[28:]
	}
	if res := f.finish(t, l.SessionID, body); res.Status != http.StatusOK {
		t.Fatalf("finish: %d %s", res.Status, res.Body)
	}
	return l
}

func (f fixture) count(t *testing.T, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := f.w.Owner.QueryRow(testdb.Ctx(t), sql, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func (f fixture) drain(t *testing.T) int {
	t.Helper()
	n, err := f.w.Runners.DrainRetros(testdb.Ctx(t))
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// With retro on, a run with a signal queues exactly one retro intent as its
// owner; the retro's own run queues none (ADR-0023, E2; T93).
func TestRetroQueuesOnce(t *testing.T) {
	f := newFixture(t)
	f.mapOwn(t, "rita-key")
	f.setRetro(t, true)

	l := f.runIntent(t, f.queued(t, 0).ID, "needs_human", true)
	if n := f.count(t, `SELECT count(*) FROM retro_queue WHERE session_id = $1 AND status = 'pending' AND questions = 1`, l.SessionID); n != 1 {
		t.Fatalf("pending retro rows = %d", n)
	}
	if n := f.count(t, `SELECT count(*) FROM audit_log WHERE action = 'retro.queue' AND target_id = $1`, l.SessionID.String()); n != 1 {
		t.Fatalf("retro.queue audits = %d", n)
	}
	if n := f.drain(t); n != 1 {
		t.Fatalf("drained %d, want 1", n)
	}
	if n := f.drain(t); n != 0 {
		t.Fatalf("second drain registered %d", n)
	}
	var retroID, owner uuid.UUID
	var status string
	if err := f.w.Owner.QueryRow(testdb.Ctx(t), `SELECT id, user_id, status FROM intents WHERE retro_of_session_id = $1`,
		l.SessionID).Scan(&retroID, &owner, &status); err != nil {
		t.Fatal(err)
	}
	if owner != f.req.P.UserID || status != string(domain.IntentQueued) {
		t.Fatalf("retro intent owner %s status %s", owner, status)
	}
	if n := f.count(t, `SELECT count(*) FROM retro_queue WHERE session_id = $1 AND status = 'queued' AND intent_id = $2`,
		l.SessionID, retroID); n != 1 {
		t.Fatal("the retro row is not settled queued")
	}

	// The retro run leases marked, and its own signals queue nothing.
	rl := f.runIntent(t, retroID, "done", true, true)
	if !rl.Retro {
		t.Fatal("the retro's lease is not marked retro")
	}
	// Its pull request is a draft whose body names IDs and counts only,
	// never the session's text (T95).
	prs := f.leasePRs(t, f.appToken(t, auth.ScopeRunsPR), 5)
	if len(prs) != 1 || prs[0].SessionID != rl.SessionID || !prs[0].Draft || prs[0].RetroOfSessionID == nil ||
		*prs[0].RetroOfSessionID != l.SessionID || !strings.Contains(prs[0].Body, l.SessionID.String()) ||
		strings.Contains(prs[0].Body, "invoices") || strings.Contains(prs[0].Title, "invoices") {
		t.Fatalf("retro pull request %+v", prs)
	}
	if n := f.count(t, `SELECT count(*) FROM retro_queue`); n != 1 {
		t.Fatalf("retro rows = %d after the retro ran", n)
	}
	if n := f.count(t, `SELECT count(*) FROM intents WHERE retro_of_session_id IS NOT NULL`); n != 1 {
		t.Fatalf("retro intents = %d", n)
	}
	verifyChain(t, f.w)
}

// No retro is queued with retro off, without a signal, or after a failed
// run; the sixth in a day is skipped and audited (T93).
func TestRetroNotQueued(t *testing.T) {
	f := newFixture(t)
	f.mapOwn(t, "rita-key")

	f.runIntent(t, f.queued(t, 0).ID, "done", true)
	if n := f.count(t, `SELECT count(*) FROM retro_queue`); n != 0 {
		t.Fatalf("retro off queued %d", n)
	}
	f.setRetro(t, true)
	f.runIntent(t, f.queued(t, 1).ID, "done", false)
	f.runIntent(t, f.queued(t, 2).ID, "failed", true)
	if n := f.count(t, `SELECT count(*) FROM retro_queue`); n != 0 {
		t.Fatalf("no signal or failed queued %d", n)
	}

	for i := range runners.RetrosPerDay {
		f.runIntent(t, f.queued(t, 3+i).ID, "done", true)
	}
	over := f.runIntent(t, f.queued(t, 3+runners.RetrosPerDay).ID, "done", true)
	if n := f.count(t, `SELECT count(*) FROM retro_queue`); n != runners.RetrosPerDay {
		t.Fatalf("retro rows = %d, want the cap %d", n, runners.RetrosPerDay)
	}
	if n := f.count(t, `SELECT count(*) FROM audit_log WHERE action = 'retro.skip' AND target_id = $1
		AND detail->>'reason' = $2`, over.SessionID.String(), runners.RetroReasonDailyCap); n != 1 {
		t.Fatalf("daily cap skip audits = %d", n)
	}
	verifyChain(t, f.w)
}

// The digest is the session owner's or a lead's to read (T95).
func TestRetroDigestAuth(t *testing.T) {
	f := newFixture(t)
	f.mapOwn(t, "rita-key")
	l := f.runIntent(t, f.queued(t, 0).ID, "done", true)
	path := "/v1/sessions/" + l.SessionID.String() + "/retro"
	for name, tok := range map[string]string{"owner": f.req.Token, "lead": f.lead.Token} {
		res := f.w.Do(t, "GET", path, tok, nil)
		var d struct {
			SessionID uuid.UUID       `json:"session_id"`
			Signals   map[string]int  `json:"signals"`
			Items     json.RawMessage `json:"items"`
		}
		res.JSON(t, &d)
		if res.Status != http.StatusOK || d.SessionID != l.SessionID || d.Signals["questions"] != 1 {
			t.Fatalf("%s: %d %s", name, res.Status, res.Body)
		}
	}
	eve := f.w.User(t, "eve", domain.RoleEngineer)
	if res := f.w.Do(t, "GET", path, eve.Token, nil); res.Status != http.StatusForbidden {
		t.Fatalf("another engineer: %d %s", res.Status, res.Body)
	}
}
