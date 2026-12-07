// SPDX-License-Identifier: Apache-2.0

//go:build integration

package prd_test

import (
	"strings"
	"sync"
	"testing"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/audit"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/intents"
	"zentri.dev/zentri/server/internal/prd"
	"zentri.dev/zentri/server/internal/testdb"
)

func wantCode(t *testing.T, err error, status int, code string) {
	t.Helper()
	ae, ok := apperr.As(err)
	if !ok || ae.Status != status || ae.Code != code {
		t.Fatalf("err = %v, want %d %s", err, status, code)
	}
}

// Revisions count up from 1. A stale base is refused with the latest
// revision named. Reads return the latest or the one asked for.
func TestRevisions(t *testing.T) {
	w := testdb.NewWorld(t)
	ctx := testdb.Ctx(t)
	p := w.Project(t, "web")
	ben := w.User(t, "ben", domain.RoleEngineer)
	r, err := w.Intents.Register(ctx, ben.P, p, intents.RegisterInput{Input: intents.Input{Prompt: "Add CSV export to reports"}})
	if err != nil || r.Session == nil {
		t.Fatalf("register: %v %+v", err, r)
	}
	agent := w.Caller(t, r.Token)
	svc := prd.NewService(w.App, w.Clock, w.Intents, nil)

	first, err := svc.Update(ctx, agent.P, r.Session.ID, prd.Input{Title: "CSV export", Body: "# Goal\nExport reports."})
	if err != nil {
		t.Fatal(err)
	}
	if first.Revision != 1 || first.IntentID != r.Intent.ID || first.Author.Handle != "ben" || first.SessionID != r.Session.ID {
		t.Fatalf("first = %+v", first)
	}
	second, err := svc.Update(ctx, agent.P, r.Session.ID, prd.Input{Title: "CSV export", Body: "# Goal\nExport reports as CSV.",
		BaseRevision: 1})
	if err != nil || second.Revision != 2 {
		t.Fatalf("second = %+v %v", second, err)
	}
	_, err = svc.Update(ctx, agent.P, r.Session.ID, prd.Input{Title: "CSV export", Body: "stale", BaseRevision: 1})
	wantCode(t, err, 409, "stale_revision")
	if ae, _ := apperr.As(err); !strings.Contains(ae.Message, "revision 2") {
		t.Errorf("stale message %q does not name the latest revision", ae.Message)
	}

	latest, err := svc.Get(ctx, r.Intent.ID, 0)
	if err != nil || latest.Revision != 2 || latest.Body != "# Goal\nExport reports as CSV." {
		t.Fatalf("latest = %+v %v", latest, err)
	}
	if one, err := svc.Get(ctx, r.Intent.ID, 1); err != nil || one.ID != first.ID {
		t.Fatalf("revision 1 = %+v %v", one, err)
	}
	_, err = svc.Get(ctx, r.Intent.ID, 3)
	wantCode(t, err, 404, "not_found")

	// Credentials never reach the table.
	red, err := svc.Update(ctx, agent.P, r.Session.ID, prd.Input{Title: "CSV export",
		Body: "Use token ghp_" + strings.Repeat("b", 36), BaseRevision: 2})
	if err != nil || !red.Redacted || strings.Contains(red.Body, "ghp_") {
		t.Fatalf("redacted = %+v %v", red, err)
	}
	for _, in := range []prd.Input{{Title: "", Body: "b"}, {Title: "a\nb", Body: "b"}, {Title: "t", Body: ""},
		{Title: "t", Body: strings.Repeat("x", prd.MaxBodyBytes+1)}, {Title: "t", Body: "b", BaseRevision: -1}} {
		_, err := svc.Update(ctx, agent.P, r.Session.ID, in)
		wantCode(t, err, 422, "invalid_request")
	}

	// A session with no intent has no PRD to write.
	s2, agent2 := w.Session(t, ben, p.ID)
	_, err = svc.Update(ctx, agent2.P, s2.ID, prd.Input{Title: "t", Body: "b"})
	wantCode(t, err, 422, "invalid_request")

	rep, err := audit.Verify(ctx, w.App)
	if err != nil || !rep.OK() {
		t.Fatalf("audit: %v %+v", err, rep)
	}
}

// Two writers on the same base: one wins, the other is told it is stale.
func TestConcurrentWritersOneWins(t *testing.T) {
	w := testdb.NewWorld(t)
	ctx := testdb.Ctx(t)
	p := w.Project(t, "web")
	ben := w.User(t, "ben", domain.RoleEngineer)
	r, err := w.Intents.Register(ctx, ben.P, p, intents.RegisterInput{Input: intents.Input{Prompt: "Add CSV export to reports"}})
	if err != nil || r.Session == nil {
		t.Fatalf("register: %v %+v", err, r)
	}
	agent := w.Caller(t, r.Token)
	svc := prd.NewService(w.App, w.Clock, w.Intents, nil)
	const writers = 8
	errs := make([]error, writers)
	var wg sync.WaitGroup
	for i := range writers {
		wg.Go(func() {
			_, errs[i] = svc.Update(ctx, agent.P, r.Session.ID, prd.Input{Title: "t", Body: "b"})
		})
	}
	wg.Wait()
	ok := 0
	for _, err := range errs {
		if err == nil {
			ok++
			continue
		}
		wantCode(t, err, 409, "stale_revision")
	}
	if ok != 1 {
		t.Fatalf("%d writers won, want 1", ok)
	}
}
