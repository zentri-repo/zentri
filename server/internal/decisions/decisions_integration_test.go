// SPDX-License-Identifier: Apache-2.0

//go:build integration

package decisions_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/audit"
	"zentri.dev/zentri/server/internal/decisions"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/intents"
	"zentri.dev/zentri/server/internal/projects"
	"zentri.dev/zentri/server/internal/testdb"
)

type fixture struct {
	w       *testdb.World
	svc     *decisions.Service
	project projects.Project
	eng     testdb.Caller
	lead    testdb.Caller
	sess    uuid.UUID
	agent   testdb.Caller
}

func setup(t *testing.T) *fixture {
	t.Helper()
	w := testdb.NewWorld(t)
	f := &fixture{w: w, project: w.Project(t, "web"), eng: w.User(t, "ben", domain.RoleEngineer),
		lead: w.User(t, "lea", domain.RoleLead)}
	f.svc = decisions.NewService(w.App, w.Clock, decisions.Config{Intents: w.Intents}, nil)
	s, agent := w.Session(t, f.eng, f.project.ID)
	f.sess, f.agent = s.ID, agent
	return f
}

func input(title, decision string) decisions.Input {
	return decisions.Input{Title: title, Context: "Context for " + title, Decision: decision, Consequences: "Some."}
}

func (f *fixture) propose(t *testing.T, in decisions.Input) decisions.Decision {
	t.Helper()
	d, err := f.svc.Propose(testdb.Ctx(t), f.agent.P, f.sess, in)
	if err != nil {
		t.Fatalf("propose %q: %v", in.Title, err)
	}
	return d
}

func count(t *testing.T, w *testdb.World, q string, args ...any) int {
	t.Helper()
	var n int
	if err := w.Owner.QueryRow(testdb.Ctx(t), q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func wantCode(t *testing.T, err error, status int, code string) {
	t.Helper()
	ae, ok := apperr.As(err)
	if !ok || ae.Status != status || ae.Code != code {
		t.Fatalf("err = %v, want %d %s", err, status, code)
	}
}

func userNotices(t *testing.T, w *testdb.World, user uuid.UUID, kind domain.NoticeKind) []map[string]any {
	t.Helper()
	rows, err := w.Owner.Query(testdb.Ctx(t), `SELECT payload FROM notices WHERE user_id = $1 AND kind = $2 ORDER BY created_at, id`,
		user, string(kind))
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var b []byte
		if err := rows.Scan(&b); err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		out = append(out, m)
	}
	return out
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

// A low decision is accepted at once and tells no one. A low one that
// supersedes it marks it superseded.
func TestLowRiskIsAcceptedAtOnce(t *testing.T) {
	f := setup(t)
	d := f.propose(t, input("Use Postgres for the job queue", "Store jobs in a Postgres table."))
	if d.Status != domain.DecisionAccepted || d.Risk != domain.RiskLow || d.DecidedAt == nil || d.Review != nil ||
		d.ProposedBy.Handle != "ben" || d.SessionID != f.sess {
		t.Fatalf("decision = %+v", d)
	}
	if n := len(userNotices(t, f.w, f.lead.P.UserID, domain.NoticeDecisionPending)); n != 0 {
		t.Errorf("decision_pending to the lead = %d, want 0", n)
	}
	in := input("Use Postgres for the job queue, partitioned", "Partition the jobs table by day.")
	in.Supersedes = &d.ID
	d2 := f.propose(t, in)
	if d2.Status != domain.DecisionAccepted || *d2.Supersedes != d.ID {
		t.Fatalf("superseding decision = %+v", d2)
	}
	if old, _ := f.svc.Get(testdb.Ctx(t), d.ID); old.Status != domain.DecisionSuperseded {
		t.Errorf("superseded decision status = %s", old.Status)
	}
	// A superseded decision cannot be superseded again.
	in.Title = "Third try"
	_, err := f.svc.Propose(testdb.Ctx(t), f.agent.P, f.sess, in)
	wantCode(t, err, 422, "invalid_request")
	verifyChain(t, f.w)
}

// A decision that names a risky area waits for a lead. The proposer cannot
// review it, whatever their role, and the table refuses it too. Another lead
// approves it once, and the session and the proposer hear about it.
func TestHighRiskWaitsForAnotherPerson(t *testing.T) {
	f := setup(t)
	ctx := testdb.Ctx(t)
	d := f.propose(t, input("Store API keys in the vault", "Move every API key into the vault."))
	if d.Status != domain.DecisionProposed || d.Risk != domain.RiskHigh || d.RiskStated != domain.RiskLow ||
		!strings.Contains(d.RiskReason, "secrets") || d.DecidedAt != nil {
		t.Fatalf("decision = %+v", d)
	}
	pending := userNotices(t, f.w, f.lead.P.UserID, domain.NoticeDecisionPending)
	if len(pending) != 1 || pending[0]["decision_id"] != d.ID.String() || pending[0]["by"] != "ben" {
		t.Fatalf("decision_pending = %v", pending)
	}
	if n := len(userNotices(t, f.w, f.eng.P.UserID, domain.NoticeDecisionPending)); n != 0 {
		t.Errorf("proposer told to review their own decision")
	}

	// The proposer, the proposer's own agent, and a raw insert all fail.
	approve := decisions.ReviewInput{Verdict: domain.VerdictApproved, Comment: "ok"}
	_, err := f.svc.Review(ctx, f.eng.P, d.ID, approve)
	wantCode(t, err, 403, "forbidden")
	_, err = f.svc.Review(ctx, f.agent.P, d.ID, approve)
	wantCode(t, err, 403, "forbidden")
	if _, err := f.w.App.Exec(ctx, `
		INSERT INTO decision_reviews (id, decision_id, proposed_by, reviewer_id, verdict, redacted, created_at)
		VALUES ($1, $2, $3, $3, 'approved', false, $4)`, uuid.New(), d.ID, f.eng.P.UserID, testdb.Start); err == nil {
		t.Fatal("the table took a review by the proposer")
	}
	if got, _ := f.svc.Get(ctx, d.ID); got.Status != domain.DecisionProposed {
		t.Fatalf("after refused reviews status = %s", got.Status)
	}

	f.w.Clock.Advance(time.Minute)
	got, err := f.svc.Review(ctx, f.lead.P, d.ID, approve)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != domain.DecisionAccepted || got.Review == nil || got.Review.Reviewer.Handle != "lea" ||
		got.Review.Verdict != domain.VerdictApproved || got.Review.Comment != "ok" || got.DecidedAt == nil {
		t.Fatalf("reviewed = %+v review %+v", got, got.Review)
	}
	if n := count(t, f.w, `SELECT count(*) FROM notices WHERE session_id = $1 AND kind = 'decision_decided'`, f.sess); n != 1 {
		t.Errorf("session decision_decided = %d, want 1", n)
	}
	if n := len(userNotices(t, f.w, f.eng.P.UserID, domain.NoticeDecisionDecided)); n != 1 {
		t.Errorf("proposer decision_decided = %d, want 1", n)
	}
	_, err = f.svc.Review(ctx, f.w.Admin.P, d.ID, decisions.ReviewInput{Verdict: domain.VerdictRejected})
	wantCode(t, err, 409, "decision_not_proposed")
	_, err = f.svc.Review(ctx, f.lead.P, uuid.New(), approve)
	wantCode(t, err, 404, "not_found")

	verifyChain(t, f.w)
	if n := count(t, f.w, `SELECT count(*) FROM audit_log WHERE action = 'decision.review' AND target_id = $1`, d.ID.String()); n != 1 {
		t.Errorf("decision.review audit rows = %d, want 1", n)
	}
	// The audit row carries the verdict, never the comment.
	if n := count(t, f.w, `SELECT count(*) FROM audit_log WHERE action LIKE 'decision.%' AND (detail ? 'comment' OR detail ? 'title')`); n != 0 {
		t.Error("decision words in the audit log")
	}
}

// A decision superseding a high one is high. Approving it supersedes the
// older one. A rejected decision can be superseded and stays rejected. A
// superseded one cannot be superseded again.
func TestSupersedeAndReject(t *testing.T) {
	f := setup(t)
	ctx := testdb.Ctx(t)
	high := input("Pick a font", "Use Inter everywhere.")
	high.Risk = domain.RiskHigh
	d := f.propose(t, high)
	if _, err := f.svc.Review(ctx, f.lead.P, d.ID, decisions.ReviewInput{Verdict: domain.VerdictApproved}); err != nil {
		t.Fatal(err)
	}
	next := input("Pick a rounder font", "Use Nunito everywhere.")
	next.Supersedes = &d.ID
	d2 := f.propose(t, next)
	if d2.Status != domain.DecisionProposed || d2.Risk != domain.RiskHigh || !strings.Contains(d2.RiskReason, "supersedes") {
		t.Fatalf("superseding a high decision = %+v", d2)
	}
	if old, _ := f.svc.Get(ctx, d.ID); old.Status != domain.DecisionAccepted {
		t.Fatalf("older decision moved before the review: %s", old.Status)
	}
	if _, err := f.svc.Review(ctx, f.lead.P, d2.ID, decisions.ReviewInput{Verdict: domain.VerdictApproved}); err != nil {
		t.Fatal(err)
	}
	if old, _ := f.svc.Get(ctx, d.ID); old.Status != domain.DecisionSuperseded {
		t.Errorf("older decision after approval = %s", old.Status)
	}

	bad := input("Drop the users table", "Drop table users.")
	d3 := f.propose(t, bad)
	got, err := f.svc.Review(ctx, f.lead.P, d3.ID, decisions.ReviewInput{Verdict: domain.VerdictRejected, Comment: "no"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != domain.DecisionRejected || got.DecidedAt == nil {
		t.Fatalf("rejected = %+v", got)
	}
	again := input("Archive old users instead", "Move users idle for a year to an archive table.")
	again.Supersedes = &d3.ID
	d4 := f.propose(t, again)
	if d4.Status != domain.DecisionProposed || d4.Risk != domain.RiskHigh {
		t.Fatalf("superseding a rejected decision = %+v", d4)
	}
	if _, err := f.svc.Review(ctx, f.lead.P, d4.ID, decisions.ReviewInput{Verdict: domain.VerdictApproved}); err != nil {
		t.Fatal(err)
	}
	if old, _ := f.svc.Get(ctx, d3.ID); old.Status != domain.DecisionRejected {
		t.Errorf("rejected decision after its successor's approval = %s", old.Status)
	}
	stale := input("Pick a third font", "Use Lato everywhere.")
	stale.Supersedes = &d.ID
	_, err = f.svc.Propose(ctx, f.agent.P, f.sess, stale)
	wantCode(t, err, 422, "invalid_request")

	// A decision in another project is not there for this session.
	other := f.w.Project(t, "api")
	s2, agent2 := f.w.Session(t, f.eng, other.ID)
	in := input("Elsewhere", "Something else.")
	in.Supersedes = &d2.ID
	_, err = f.svc.Propose(ctx, agent2.P, s2.ID, in)
	wantCode(t, err, 404, "not_found")
}

// Search ranks by meaning with a query, newest first without one, and
// filters by status.
func TestSearch(t *testing.T) {
	f := setup(t)
	ctx := testdb.Ctx(t)
	queue := f.propose(t, input("Use Postgres for the job queue", "Store background jobs in a Postgres table."))
	f.w.Clock.Advance(time.Second)
	font := f.propose(t, input("Use Inter as the UI font", "Every screen uses Inter."))
	f.w.Clock.Advance(time.Second)
	keys := f.propose(t, input("Keep API keys in the vault", "Every API key lives in the vault."))

	all, err := f.svc.Search(ctx, f.project.ID, decisions.SearchQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 || all[0].ID != keys.ID || all[2].ID != queue.ID || all[0].Score != nil {
		t.Fatalf("newest first = %v", ids(all))
	}
	hits, err := f.svc.Search(ctx, f.project.ID, decisions.SearchQuery{Q: "Use Postgres for the job queue"})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 3 || hits[0].ID != queue.ID || hits[0].Score == nil || *hits[0].Score < *hits[1].Score {
		t.Fatalf("ranked = %v", ids(hits))
	}
	accepted, err := f.svc.Search(ctx, f.project.ID, decisions.SearchQuery{Statuses: []domain.DecisionStatus{domain.DecisionAccepted}})
	if err != nil {
		t.Fatal(err)
	}
	if len(accepted) != 2 || accepted[0].ID != font.ID {
		t.Fatalf("accepted = %v", ids(accepted))
	}
	// Rows embedded by another model rank by trigrams instead.
	if _, err := f.w.Owner.Exec(ctx, `UPDATE decisions SET embedding_model = 'other' WHERE id = $1`, font.ID); err != nil {
		t.Fatal(err)
	}
	hits, err = f.svc.Search(ctx, f.project.ID, decisions.SearchQuery{Q: "Inter font", Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 {
		t.Fatalf("limit 1 = %v", ids(hits))
	}
	for _, sq := range []decisions.SearchQuery{{Limit: 51}, {Limit: -1}, {Statuses: []domain.DecisionStatus{"open"}},
		{Q: strings.Repeat("q", decisions.MaxQueryBytes+1)}} {
		_, err := f.svc.Search(ctx, f.project.ID, sq)
		wantCode(t, err, 400, "invalid_request")
	}
	none, err := f.svc.Search(ctx, f.w.Project(t, "empty").ID, decisions.SearchQuery{Q: "anything"})
	if err != nil || none == nil || len(none) != 0 {
		t.Fatalf("empty project = %v %v", none, err)
	}
}

// sentEmbedder is the hash embedder, and it keeps every text it was sent.
type sentEmbedder struct {
	intents.Hash
	sent []string
}

func (e *sentEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	e.sent = append(e.sent, texts...)
	return e.Hash.Embed(ctx, texts)
}

// A search query may reach a hosted embedder, so a credential in it is
// redacted first, as it is in every stored field.
func TestSearchQueryIsScannedBeforeEmbedding(t *testing.T) {
	f := setup(t)
	ctx := testdb.Ctx(t)
	emb := &sentEmbedder{Hash: intents.NewHash()}
	f.svc = decisions.NewService(f.w.App, f.w.Clock, decisions.Config{Intents: f.w.IntentsWith(t, intents.Config{Embedder: emb})}, nil)
	queue := f.propose(t, input("Use Postgres for the job queue", "Store background jobs in a Postgres table."))
	token := "ghp_" + strings.Repeat("a", 36)
	hits, err := f.svc.Search(ctx, f.project.ID, decisions.SearchQuery{Q: "job queue " + token})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].ID != queue.ID {
		t.Fatalf("hits = %v", ids(hits))
	}
	if len(emb.sent) == 0 {
		t.Fatal("the query was never embedded")
	}
	for _, s := range emb.sent {
		if strings.Contains(s, token) {
			t.Fatalf("the embedder was sent the credential: %q", s)
		}
	}
}

// One reminder per pending decision, after a day, to the leads.
func TestSweepRemindsOnce(t *testing.T) {
	f := setup(t)
	ctx := testdb.Ctx(t)
	d := f.propose(t, input("Encrypt backups", "Encrypt every backup."))
	f.w.Clock.Advance(decisions.RemindAfter - time.Minute)
	if n, err := f.svc.Sweep(ctx); err != nil || n != 0 {
		t.Fatalf("early sweep = %d %v", n, err)
	}
	f.w.Clock.Advance(2 * time.Minute)
	if n, err := f.svc.Sweep(ctx); err != nil || n != 1 {
		t.Fatalf("sweep = %d %v", n, err)
	}
	if n, err := f.svc.Sweep(ctx); err != nil || n != 0 {
		t.Fatalf("second sweep = %d %v", n, err)
	}
	pending := userNotices(t, f.w, f.lead.P.UserID, domain.NoticeDecisionPending)
	if len(pending) != 2 || pending[1]["reminder"] != true || pending[1]["decision_id"] != d.ID.String() {
		t.Fatalf("decision_pending = %v", pending)
	}
}

// A session holds at most MaxPendingPerSession decisions waiting for review.
// Low decisions do not count. An ended session proposes nothing.
func TestPendingLimitAndEndedSession(t *testing.T) {
	f := setup(t)
	ctx := testdb.Ctx(t)
	for i := range decisions.MaxPendingPerSession {
		f.propose(t, input(fmt.Sprintf("Security change %d", i), "Tighten it."))
	}
	_, err := f.svc.Propose(ctx, f.agent.P, f.sess, input("Security change 11", "Tighten it more."))
	wantCode(t, err, 409, "too_many_pending_decisions")
	f.propose(t, input("Pick a font", "Use Inter."))

	actor := f.eng.P.Actor()
	if _, err := f.w.Sessions.Transition(ctx, actor, f.sess, domain.SessionRunning); err != nil {
		t.Fatal(err)
	}
	if _, err := f.w.Sessions.Transition(ctx, actor, f.sess, domain.SessionDone); err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.Propose(ctx, f.agent.P, f.sess, input("Another font", "Use Inter."))
	wantCode(t, err, 409, "session_ended")
}

func ids(ds []decisions.Decision) []string {
	out := make([]string, len(ds))
	for i, d := range ds {
		out[i] = d.Title
	}
	return out
}
