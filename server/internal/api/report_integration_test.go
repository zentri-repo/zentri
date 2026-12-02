// SPDX-License-Identifier: Apache-2.0

//go:build integration

package api_test

import (
	"net/http"
	"strings"
	"testing"

	"zentri.dev/zentri/pkg/symbols"
	"zentri.dev/zentri/server/internal/claims"
	"zentri.dev/zentri/server/internal/decisions"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/plans"
	"zentri.dev/zentri/server/internal/questions"
	"zentri.dev/zentri/server/internal/report"
	"zentri.dev/zentri/server/internal/sessions"
	"zentri.dev/zentri/server/internal/testdb"
)

func readReport(t *testing.T, w *testdb.World, s sessions.Session, token string) report.Report {
	t.Helper()
	res := w.Do(t, "GET", sessionPath(s, "report"), token, nil)
	if res.Status != http.StatusOK {
		t.Fatalf("report: %d %s", res.Status, res.Body)
	}
	var r report.Report
	res.JSON(t, &r)
	return r
}

// A session's report gathers its plan, snapshot, claims, decisions,
// questions, and overlaps from Postgres, and its owner reads it after the
// session ends, when only a user token is left (ADR-0020).
func TestSessionReport(t *testing.T) {
	w := testdb.NewWorld(t)
	ana := w.User(t, "ana", domain.RoleEngineer)
	ben := w.User(t, "ben", domain.RoleEngineer)
	p := w.Project(t, "shop")
	s, tok := w.Session(t, ana, p.ID)
	peer, peerTok := w.Session(t, ben, p.ID)
	ctx := testdb.Ctx(t)

	empty := readReport(t, w, s, ana.Token)
	if empty.Risk != domain.RiskLow || empty.Plan != nil || len(empty.Files) != 0 ||
		!strings.Contains(empty.Markdown, "The session submitted no plan.") {
		t.Fatalf("empty report: %+v", empty)
	}

	submit(t, w, s, tok, plans.PlanInput{
		Summary: "Add a CSV export", Steps: []string{"Add the handler", "Store the token=abcdefgh12345678 for now"},
		Files: []string{"web/export.go"}, Symbols: []plans.PlanSymbol{}})
	snapshot(t, w, s, tok, plans.SnapshotInput{
		BaseCommit: baseCommit,
		Numstat:    []plans.NumstatEntry{{Path: "web/export.go", Added: 12, Deleted: 1}},
		Symbols: []symbols.Symbol{{Kind: symbols.Func, Name: "ExportCSV", Path: "web/export.go", Lang: "go",
			Signature: "func ExportCSV(w io.Writer) error"}},
		Patch: "diff --git a/web/export.go b/web/export.go\n"})
	if _, err := w.Claims.Request(ctx, tok.P.Actor(), s.ID, []string{"web/export.go"}, claims.Options{}); err != nil {
		t.Fatalf("claim: %v", err)
	}
	// ben asks for the same file, so ana's session gets a claim_conflict.
	if _, err := w.Claims.Request(ctx, peerTok.P.Actor(), peer.ID, []string{"web/export.go"}, claims.Options{}); err != nil {
		t.Fatalf("peer claim: %v", err)
	}
	d, err := w.Decisions.Propose(ctx, tok.P, s.ID, decisions.Input{
		Title: "Stream rows", Context: "Exports are big.", Decision: "Stream the rows instead of buffering.",
		Consequences: "Less memory.", Risk: domain.RiskHigh})
	if err != nil {
		t.Fatalf("propose: %v", err)
	}
	asked, err := w.Questions.Ask(ctx, tok.P, s.ID, questions.Input{Text: "Comma or semicolon?", Kind: domain.QuestionProduct})
	if err != nil {
		t.Fatalf("ask: %v", err)
	}
	if _, err := w.Questions.Answer(ctx, ana.P, asked.Question.ID, questions.AnswerInput{Text: "Comma."}); err != nil {
		t.Fatalf("answer: %v", err)
	}

	// The session previews its own report. A peer session may not read it.
	r := readReport(t, w, s, tok.Token)
	if res := w.Do(t, "GET", sessionPath(s, "report"), peerTok.Token, nil); res.Status != http.StatusForbidden {
		t.Fatalf("peer session read the report: %d", res.Status)
	}

	if r.Risk != domain.RiskHigh || len(r.RiskReasons) != 1 || !strings.Contains(r.RiskReasons[0], "Stream rows") {
		t.Errorf("risk %s %q", r.Risk, r.RiskReasons)
	}
	if len(r.Attention) != 2 || !strings.Contains(r.Attention[0], "the session is still starting") || !strings.Contains(r.Attention[1], "waits for review") {
		t.Errorf("attention %q", r.Attention)
	}
	if r.Plan == nil || r.Plan.Summary != "Add a CSV export" || len(r.Plan.Steps) != 2 || strings.Contains(r.Plan.Steps[1], "abcdefgh12345678") {
		t.Errorf("plan %+v", r.Plan)
	}
	if len(r.Files) != 1 || r.Files[0].Added != 12 || len(r.Symbols) != 1 || r.Symbols[0].Name != "ExportCSV" {
		t.Errorf("files %+v symbols %+v", r.Files, r.Symbols)
	}
	if len(r.Claimed) != 1 || r.Claimed[0] != "web/export.go" {
		t.Errorf("claimed %q", r.Claimed)
	}
	if len(r.Decisions) != 1 || r.Decisions[0].ID != d.ID || r.Decisions[0].Status != domain.DecisionProposed {
		t.Errorf("decisions %+v", r.Decisions)
	}
	if len(r.Questions) != 1 || r.Questions[0].Status != domain.QuestionAnswered || r.Questions[0].Answer != "Comma." {
		t.Errorf("questions %+v", r.Questions)
	}
	if len(r.Overlaps) != 1 || r.Overlaps[0].Kind != domain.NoticeClaimConflict || !strings.Contains(r.Overlaps[0].Text, "ben") {
		t.Errorf("overlaps %+v", r.Overlaps)
	}
	for _, want := range []string{"risk=high -->", "## Decisions", "Comma or semicolon?", "- Answered: Comma.", "## Overlaps"} {
		if !strings.Contains(r.Markdown, want) {
			t.Errorf("markdown lacks %q:\n%s", want, r.Markdown)
		}
	}

	// The session ends, which revokes its token. Its owner still reads the
	// report, and the attention list loses the running session.
	for _, to := range []domain.SessionStatus{domain.SessionRunning, domain.SessionDone} {
		if _, err := w.Sessions.Transition(ctx, ana.P.Actor(), s.ID, to); err != nil {
			t.Fatalf("session to %s: %v", to, err)
		}
	}
	after := readReport(t, w, s, ana.Token)
	if after.Status != domain.SessionDone || len(after.Attention) != 1 || len(after.Claimed) != 1 {
		t.Errorf("after done: status %s attention %q claimed %q", after.Status, after.Attention, after.Claimed)
	}
}
