// SPDX-License-Identifier: Apache-2.0

//go:build integration

package kb_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/decisions"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/intents"
	"zentri.dev/zentri/server/internal/kb"
	"zentri.dev/zentri/server/internal/prd"
	"zentri.dev/zentri/server/internal/projects"
	"zentri.dev/zentri/server/internal/questions"
	"zentri.dev/zentri/server/internal/testdb"
)

// recEmbedder is the hash embedder. It keeps every text it was sent, and
// fails while down is set. Searches may call it at once.
type recEmbedder struct {
	intents.Hash
	down atomic.Bool
	mu   sync.Mutex
	sent []string
}

func (e *recEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if e.down.Load() {
		return nil, errors.New("embedder down")
	}
	e.mu.Lock()
	e.sent = append(e.sent, texts...)
	e.mu.Unlock()
	return e.Hash.Embed(ctx, texts)
}

// texts is a copy of what the embedder was sent.
func (e *recEmbedder) texts() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.sent...)
}

type fixture struct {
	w       *testdb.World
	emb     *recEmbedder
	svc     *kb.Service
	project projects.Project
	eng     testdb.Caller
	lead    testdb.Caller
}

func setup(t *testing.T) *fixture {
	t.Helper()
	w := testdb.NewWorld(t)
	emb := &recEmbedder{Hash: intents.NewHash()}
	w.UseModels(t, intents.Config{Embedder: emb})
	return &fixture{w: w, emb: emb, svc: w.Context, project: w.Project(t, "web"),
		eng: w.User(t, "ben", domain.RoleEngineer), lead: w.User(t, "lea", domain.RoleLead)}
}

func (f *fixture) add(t *testing.T, c testdb.Caller, p projects.Project, title, body string) kb.Document {
	t.Helper()
	d, err := f.svc.Add(testdb.Ctx(t), c.P, p.OrgID, p.ID, kb.Input{Title: title, Body: body})
	if err != nil {
		t.Fatalf("add %q: %v", title, err)
	}
	return d
}

func (f *fixture) count(t *testing.T, q string, args ...any) int {
	t.Helper()
	var n int
	if err := f.w.Owner.QueryRow(testdb.Ctx(t), q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func wantStatus(t *testing.T, err error, status int) {
	t.Helper()
	if ae, ok := apperr.As(err); !ok || ae.Status != status {
		t.Fatalf("err = %v, want %d", err, status)
	}
}

// A credential in a document never reaches the table, the audit trail, or
// the embedder.
func TestAddRedactsBeforeStoringAndEmbedding(t *testing.T) {
	f := setup(t)
	ctx := testdb.Ctx(t)
	token := "ghp_" + strings.Repeat("a", 36)
	d := f.add(t, f.eng, f.project, "Deploy with "+token, "Push with "+token+" then run make deploy.")
	if !d.Redacted || !d.Embedded || d.Author.Handle != "ben" || strings.Contains(d.Title+d.Body, token) {
		t.Fatalf("added = %+v", d)
	}
	if n := f.count(t, `SELECT count(*) FROM context_documents WHERE title LIKE '%'||$1||'%' OR body LIKE '%'||$1||'%'`, token); n != 0 {
		t.Fatalf("%d rows hold the credential", n)
	}
	if n := f.count(t, `SELECT count(*) FROM audit_log WHERE action = 'context.add' AND target_id = $1
		AND detail::text NOT LIKE '%'||$2||'%' AND detail::text NOT LIKE '%make deploy%'`, d.ID.String(), token); n != 1 {
		t.Fatalf("%d clean context.add audit rows, want 1", n)
	}
	for _, s := range f.emb.texts() {
		if strings.Contains(s, token) {
			t.Fatalf("the embedder was sent the credential: %q", s)
		}
	}

	if _, err := f.svc.Search(ctx, f.project.ID, kb.SearchQuery{Q: "deploy " + token}); err != nil {
		t.Fatal(err)
	}
	for _, s := range f.emb.texts() {
		if strings.Contains(s, token) {
			t.Fatalf("the embedder was sent the query's credential: %q", s)
		}
	}
}

// Search ranks the four sources of one project, and only that project's.
func TestSearchRanksEverySourceOfOneProject(t *testing.T) {
	f := setup(t)
	ctx := testdb.Ctx(t)
	w := f.w
	s, agent := w.Session(t, f.eng, f.project.ID)

	accepted, err := w.Decisions.Propose(ctx, agent.P, s.ID, decisions.Input{Title: "Store jobs in Postgres",
		Context: "We need a queue.", Decision: "Background jobs live in a Postgres table.", Consequences: "One database."})
	if err != nil || accepted.Status != domain.DecisionAccepted {
		t.Fatalf("propose: %+v %v", accepted, err)
	}
	proposed, err := w.Decisions.Propose(ctx, agent.P, s.ID, decisions.Input{Title: "Store jobs in Redis",
		Context: "We need a queue.", Decision: "Background jobs live in Redis.", Consequences: "Two stores.", Risk: domain.RiskHigh})
	if err != nil || proposed.Status != domain.DecisionProposed {
		t.Fatalf("propose high: %+v %v", proposed, err)
	}
	asked, err := w.Questions.Ask(ctx, agent.P, s.ID, questions.Input{Text: "Which port does the job worker listen on?",
		Kind: domain.QuestionTechnical})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Questions.Answer(ctx, f.eng.P, asked.Question.ID, questions.AnswerInput{Text: "Port 9090, behind the proxy."}); err != nil {
		t.Fatal(err)
	}
	open, err := w.Questions.Ask(ctx, agent.P, s.ID, questions.Input{Text: "Which job retry policy do we use?",
		Kind: domain.QuestionTechnical, Fresh: true})
	if err != nil {
		t.Fatal(err)
	}
	reg, err := w.Intents.Register(ctx, f.eng.P, f.project, intents.RegisterInput{Input: intents.Input{Prompt: "add a job dashboard"}})
	if err != nil || !reg.Registered {
		t.Fatalf("register: %+v %v", reg, err)
	}
	ses := w.Caller(t, reg.Token)
	if _, err := w.PRD.Update(ctx, ses.P, reg.Session.ID, prd.Input{Title: "Job dashboard v1", Body: "# Goal\nShow queued jobs."}); err != nil {
		t.Fatal(err)
	}
	latest, err := w.PRD.Update(ctx, ses.P, reg.Session.ID, prd.Input{Title: "Job dashboard", Body: "# Goal\nShow queued and failed jobs.", BaseRevision: 1})
	if err != nil {
		t.Fatal(err)
	}
	if n := f.count(t, `SELECT count(*) FROM prd_revisions WHERE intent_id = $1 AND embedding IS NOT NULL AND embedding_model = $2`,
		reg.Intent.ID, intents.HashModel); n != 2 {
		t.Fatalf("%d embedded PRD revisions, want 2", n)
	}
	doc := f.add(t, f.eng, f.project, "Job runbook", "Restart the job worker with make restart-worker.")
	other := w.Project(t, "api")
	f.add(t, f.eng, other, "Job runbook for api", "The api's job worker restarts itself.")

	all, err := f.svc.Search(ctx, f.project.ID, kb.SearchQuery{Q: "job", Limit: kb.MaxSearchLimit})
	if err != nil {
		t.Fatal(err)
	}
	got := map[uuid.UUID]kb.Result{}
	for _, r := range all {
		got[r.ID] = r
	}
	if len(all) != 4 {
		t.Fatalf("results = %+v, want the four live sources", all)
	}
	for id, kind := range map[uuid.UUID]kb.Kind{accepted.ID: kb.KindDecision, asked.Question.ID: kb.KindQuestion,
		latest.ID: kb.KindPRD, doc.ID: kb.KindDocument} {
		if r, ok := got[id]; !ok || r.Kind != kind {
			t.Errorf("%s %s missing from %+v", kind, id, all)
		}
	}
	if r := got[asked.Question.ID]; r.Snippet != "Port 9090, behind the proxy." || r.Author != nil {
		t.Errorf("question = %+v, want its human answer as the snippet", r)
	}
	if r := got[latest.ID]; r.Title != "Job dashboard" {
		t.Errorf("prd = %+v, want the latest revision", r)
	}
	if r := got[doc.ID]; r.Author == nil || r.Author.Handle != "ben" {
		t.Errorf("document = %+v, want its author", r)
	}
	for _, id := range []uuid.UUID{proposed.ID, open.Question.ID} {
		if _, ok := got[id]; ok {
			t.Errorf("%s is not accepted or answered, but was found", id)
		}
	}

	top, err := f.svc.Search(ctx, f.project.ID, kb.SearchQuery{Q: "Restart the job worker with make restart-worker", Limit: 1})
	if err != nil || len(top) != 1 || top[0].ID != doc.ID {
		t.Fatalf("top = %+v %v", top, err)
	}
	only, err := f.svc.Search(ctx, f.project.ID, kb.SearchQuery{Q: "job", Kinds: []kb.Kind{kb.KindQuestion, kb.KindQuestion}})
	if err != nil || len(only) != 1 || only[0].Kind != kb.KindQuestion {
		t.Fatalf("questions only = %+v %v", only, err)
	}
	for _, sq := range []kb.SearchQuery{{}, {Q: " "}, {Q: "q", Limit: kb.MaxSearchLimit + 1}, {Q: "q", Limit: -1},
		{Q: "q", Kinds: []kb.Kind{"chat"}}, {Q: strings.Repeat("q", kb.MaxQueryBytes+1)}} {
		_, err := f.svc.Search(ctx, f.project.ID, sq)
		wantStatus(t, err, 400)
	}
}

// An embedder failure stores the document without a vector, and search
// still finds it by its words.
func TestEmbedderDownDegradesToTrigrams(t *testing.T) {
	f := setup(t)
	ctx := testdb.Ctx(t)
	f.emb.down.Store(true)
	d := f.add(t, f.eng, f.project, "Release checklist", "Tag the release, then publish the notes.")
	if d.Embedded {
		t.Fatalf("added = %+v, want no embedding", d)
	}
	hits, err := f.svc.Search(ctx, f.project.ID, kb.SearchQuery{Q: "release checklist"})
	if err != nil || len(hits) != 1 || hits[0].ID != d.ID || hits[0].Score <= 0 {
		t.Fatalf("trigram hits = %+v %v", hits, err)
	}
	f.emb.down.Store(false)
	hits, err = f.svc.Search(ctx, f.project.ID, kb.SearchQuery{Q: "release checklist"})
	if err != nil || len(hits) != 1 || hits[0].ID != d.ID {
		t.Fatalf("hits with the embedder back = %+v %v", hits, err)
	}
}

// Remove keeps the title and author for the audit trail and drops the text
// from every read.
func TestRemove(t *testing.T) {
	f := setup(t)
	ctx := testdb.Ctx(t)
	d := f.add(t, f.eng, f.project, "Old runbook", "Restart by hand.")
	if err := f.svc.Remove(ctx, f.lead.P, d); err != nil {
		t.Fatal(err)
	}
	if n := f.count(t, `SELECT count(*) FROM context_documents WHERE id = $1 AND body = '' AND embedding IS NULL
		AND title = 'Old runbook' AND author_id = $2 AND removed_by = $3`, d.ID, f.eng.P.UserID, f.lead.P.UserID); n != 1 {
		t.Fatal("the removed row lost its title or author, or kept its text")
	}
	if n := f.count(t, `SELECT count(*) FROM audit_log WHERE action = 'context.remove' AND target_id = $1`, d.ID.String()); n != 1 {
		t.Fatalf("%d context.remove audit rows, want 1", n)
	}
	_, err := f.svc.Get(ctx, f.project.ID, d.ID)
	wantStatus(t, err, 404)
	wantStatus(t, f.svc.Remove(ctx, f.lead.P, d), 404)
	list, err := f.svc.List(ctx, f.project.ID)
	if err != nil || len(list) != 0 {
		t.Fatalf("list = %+v %v", list, err)
	}
	hits, err := f.svc.Search(ctx, f.project.ID, kb.SearchQuery{Q: "old runbook"})
	if err != nil || len(hits) != 0 {
		t.Fatalf("hits = %+v %v", hits, err)
	}
}

// Get names the project, so an ID from another project reads as missing.
func TestGetIsScopedToTheProject(t *testing.T) {
	f := setup(t)
	d := f.add(t, f.eng, f.project, "Runbook", "Text.")
	_, err := f.svc.Get(testdb.Ctx(t), f.w.Project(t, "api").ID, d.ID)
	wantStatus(t, err, 404)
	got, err := f.svc.Get(testdb.Ctx(t), f.project.ID, d.ID)
	if err != nil || got.Body != "Text." || got.Bytes != 5 {
		t.Fatalf("get = %+v %v", got, err)
	}
}

// A project holds at most MaxDocuments live documents.
func TestDocumentCap(t *testing.T) {
	f := setup(t)
	ctx := testdb.Ctx(t)
	if _, err := f.w.Owner.Exec(ctx, `
		INSERT INTO context_documents (id, org_id, project_id, author_id, title, body, redacted, created_at)
		SELECT gen_random_uuid(), $1, $2, $3, 'filler ' || i, 'text', false, now()
		FROM generate_series(1, $4::int) i`, f.project.OrgID, f.project.ID, f.eng.P.UserID, kb.MaxDocuments); err != nil {
		t.Fatal(err)
	}
	_, err := f.svc.Add(ctx, f.eng.P, f.project.OrgID, f.project.ID, kb.Input{Title: "One more", Body: "text"})
	if ae, ok := apperr.As(err); !ok || ae.Status != 409 || ae.Code != "too_many_documents" {
		t.Fatalf("err = %v, want 409 too_many_documents", err)
	}
	f.add(t, f.eng, f.w.Project(t, "api"), "Another project", "has room")
}
