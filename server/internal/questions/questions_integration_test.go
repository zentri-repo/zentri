// SPDX-License-Identifier: Apache-2.0

//go:build integration

package questions_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/audit"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/notify"
	"zentri.dev/zentri/server/internal/projects"
	"zentri.dev/zentri/server/internal/questions"
	"zentri.dev/zentri/server/internal/testdb"
)

type fixture struct {
	w       *testdb.World
	svc     *questions.Service
	project projects.Project
	eng     testdb.Caller
	sess    uuid.UUID
	agent   testdb.Caller
	ch      *recorder
	n       *notify.Notifier
}

type recorder struct {
	mu  sync.Mutex
	got []notify.Message
}

func (r *recorder) Name() string { return "recorder" }

func (r *recorder) Send(_ context.Context, m notify.Message) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got = append(r.got, m)
	return nil
}

func (r *recorder) kinds() []domain.NoticeKind {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []domain.NoticeKind
	for _, m := range r.got {
		out = append(out, m.Kind)
	}
	return out
}

func setup(t *testing.T, phraser questions.Phraser) *fixture {
	t.Helper()
	w := testdb.NewWorld(t)
	f := &fixture{w: w, project: w.Project(t, "web"), eng: w.User(t, "ben", domain.RoleEngineer), ch: &recorder{}}
	f.n = notify.New(nil, f.ch)
	f.svc = questions.NewService(w.App, w.Clock, questions.Config{Intents: w.Intents, Phraser: phraser, Notifier: f.n}, nil)
	s, agent := w.Session(t, f.eng, f.project.ID)
	f.sess, f.agent = s.ID, agent
	return f
}

func (f *fixture) ask(t *testing.T, sess uuid.UUID, agent testdb.Caller, in questions.Input) questions.AskResult {
	t.Helper()
	r, err := f.svc.Ask(testdb.Ctx(t), agent.P, sess, in)
	if err != nil {
		t.Fatalf("ask %q: %v", in.Text, err)
	}
	return r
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

func sessionNotices(t *testing.T, w *testdb.World, sess uuid.UUID, kind domain.NoticeKind) int {
	t.Helper()
	return count(t, w, `SELECT count(*) FROM notices WHERE session_id = $1 AND kind = $2`, sess, string(kind))
}

// An ask returns pending at once and tells the recipient. A person's answer
// closes it and tells the session. A second answer is refused.
func TestAskAnswerAndOneAnswerOnly(t *testing.T) {
	f := setup(t, nil)
	ctx := testdb.Ctx(t)
	r := f.ask(t, f.sess, f.agent, questions.Input{Text: "Should the invoice total include tax?", Kind: domain.QuestionTechnical,
		Options: []string{"yes", "no"}, Blocking: true})
	q := r.Question
	if r.Status != questions.AskPending || q.Status != domain.QuestionOpen || q.Recipient.ID != f.eng.P.UserID ||
		q.AnswerFloor != domain.RoleEngineer || q.PhrasedFor != domain.SkillTechnical || q.PhrasedBy != domain.PhrasedByTemplate {
		t.Fatalf("ask = %+v", r)
	}
	if !q.RemindAt.Equal(testdb.Start.Add(15*time.Minute)) || !q.ExpireAt.Equal(testdb.Start.Add(24*time.Hour)) {
		t.Errorf("deadlines = %v %v", q.RemindAt, q.ExpireAt)
	}
	asked := userNotices(t, f.w, f.eng.P.UserID, domain.NoticeQuestionAsked)
	if len(asked) != 1 || asked[0]["question"] != "Should the invoice total include tax?" || asked[0]["by"] != "ben" {
		t.Fatalf("question_asked notices = %v", asked)
	}

	two := 2
	got, err := f.svc.Answer(ctx, f.eng.P, q.ID, questions.AnswerInput{Option: &two})
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != domain.QuestionAnswered || got.Answer == nil || got.Answer.Text != "no" || *got.Answer.Option != 2 ||
		got.Answer.Source != domain.AnswerHuman || got.Answer.AnsweredBy.Handle != "ben" || got.ClosedAt == nil {
		t.Fatalf("answered = %+v answer %+v", got, got.Answer)
	}
	if n := sessionNotices(t, f.w, f.sess, domain.NoticeQuestionAnswered); n != 1 {
		t.Errorf("question_answered notices = %d, want 1", n)
	}
	_, err = f.svc.Answer(ctx, f.eng.P, q.ID, questions.AnswerInput{Text: "yes after all"})
	wantCode(t, err, 409, "question_closed")
	_, err = f.svc.Answer(ctx, f.eng.P, uuid.New(), questions.AnswerInput{Text: "x"})
	wantCode(t, err, 404, "not_found")

	// A bad answer leaves the question open.
	r2 := f.ask(t, f.sess, f.agent, questions.Input{Text: "Which port?", Kind: domain.QuestionTechnical, Options: []string{"80"}})
	nine := 9
	_, err = f.svc.Answer(ctx, f.eng.P, r2.Question.ID, questions.AnswerInput{Option: &nine})
	wantCode(t, err, 422, "invalid_request")
	if q, _ := f.svc.Get(ctx, r2.Question.ID); q.Status != domain.QuestionOpen {
		t.Errorf("after a bad answer status = %s", q.Status)
	}

	// The channel got what the notices table got, after each commit.
	f.n.Wait()
	if got := f.ch.kinds(); !slices.Equal(got, []domain.NoticeKind{domain.NoticeQuestionAsked, domain.NoticeQuestionAnswered,
		domain.NoticeQuestionAsked}) {
		t.Errorf("channel kinds = %v", got)
	}
	verifyChain(t, f.w)
	if n := count(t, f.w, `SELECT count(*) FROM audit_log WHERE action IN ('question.ask', 'question.answer')`); n != 3 {
		t.Errorf("audit rows = %d, want 3", n)
	}
	// The audit row names the option, never the answer's words.
	if n := count(t, f.w, `SELECT count(*) FROM audit_log WHERE action = 'question.answer' AND detail ? 'text'`); n != 0 {
		t.Error("answer text in the audit log")
	}
}

// A second session's close question in the same project gets the first
// person's answer back at once, with the match it came from. A different
// kind, another project, or fresh asks a person.
func TestSimilarQuestionReusesAnAnswer(t *testing.T) {
	f := setup(t, nil)
	ctx := testdb.Ctx(t)
	first := f.ask(t, f.sess, f.agent, questions.Input{Text: "Which currency should invoices use by default?",
		Kind: domain.QuestionProduct})
	if _, err := f.svc.Answer(ctx, f.eng.P, first.Question.ID, questions.AnswerInput{Text: "EUR"}); err != nil {
		t.Fatal(err)
	}

	maria := f.w.User(t, "maria", domain.RoleEngineer)
	s2, agent2 := f.w.Session(t, maria, f.project.ID)
	r := f.ask(t, s2.ID, agent2, questions.Input{Text: "Which currency should the invoices use by default?",
		Kind: domain.QuestionProduct})
	a := r.Question.Answer
	if r.Status != questions.AskAnswered || r.Question.Status != domain.QuestionAnswered || a == nil ||
		a.Source != domain.AnswerReuse || a.Text != "EUR" || a.AnsweredBy != nil || a.ReusedFrom == nil ||
		a.ReusedFrom.QuestionID != first.Question.ID || a.ReusedFrom.Similarity < 0.79 {
		t.Fatalf("reuse = %+v answer %+v", r, a)
	}
	// Reuse tells no one: the agent already has its answer.
	if n := len(userNotices(t, f.w, maria.P.UserID, domain.NoticeQuestionAsked)); n != 0 {
		t.Errorf("question_asked to maria = %d, want 0", n)
	}
	// A reused answer is never reused again: only a person's answer is.
	r3 := f.ask(t, s2.ID, agent2, questions.Input{Text: "Which currency should the invoices use by default?",
		Kind: domain.QuestionProduct})
	if r3.Question.Answer.ReusedFrom.AnswerID != a.ReusedFrom.AnswerID {
		t.Errorf("third ask reused %v, want the person's answer %v", r3.Question.Answer.ReusedFrom.AnswerID, a.ReusedFrom.AnswerID)
	}

	for name, in := range map[string]questions.Input{
		"other kind": {Text: "Which currency should the invoices use by default?", Kind: domain.QuestionTechnical},
		"fresh":      {Text: "Which currency should the invoices use by default?", Kind: domain.QuestionProduct, Fresh: true},
		"unrelated":  {Text: "How long should a password reset link stay valid?", Kind: domain.QuestionProduct},
	} {
		if r := f.ask(t, s2.ID, agent2, in); r.Status != questions.AskPending {
			t.Errorf("%s: status = %s, want pending", name, r.Status)
		}
	}
	other := f.w.Project(t, "api")
	s3, agent3 := f.w.Session(t, maria, other.ID)
	if r := f.ask(t, s3.ID, agent3, questions.Input{Text: "Which currency should invoices use by default?",
		Kind: domain.QuestionProduct}); r.Status != questions.AskPending {
		t.Errorf("other project: status = %s, want pending", r.Status)
	}
	verifyChain(t, f.w)
}

// The sweep reminds the recipient once, then escalates to the leads, never
// the recipient, then expires and tells the session. A late answer is
// refused. Running a step twice moves nothing twice.
func TestSweepRemindsEscalatesAndExpires(t *testing.T) {
	f := setup(t, nil)
	ctx := testdb.Ctx(t)
	lead := f.w.User(t, "lena", domain.RoleLead)
	r := f.ask(t, f.sess, f.agent, questions.Input{Text: "May I drop the legacy column?", Kind: domain.QuestionTechnical,
		Blocking: true})
	id := r.Question.ID

	sweep := func(want questions.SweepResult) {
		t.Helper()
		got, err := f.svc.Sweep(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("sweep = %+v, want %+v", got, want)
		}
	}
	sweep(questions.SweepResult{})
	f.w.Clock.Advance(15 * time.Minute)
	sweep(questions.SweepResult{Reminded: 1})
	sweep(questions.SweepResult{})
	asked := userNotices(t, f.w, f.eng.P.UserID, domain.NoticeQuestionAsked)
	if len(asked) != 2 || asked[1]["reminder"] != true {
		t.Fatalf("question_asked = %v, want the ask and one reminder", asked)
	}

	f.w.Clock.Advance(45 * time.Minute)
	sweep(questions.SweepResult{Escalated: 1})
	sweep(questions.SweepResult{})
	esc := userNotices(t, f.w, lead.P.UserID, domain.NoticeQuestionEscalated)
	if len(esc) != 1 || esc[0]["to"] != "ben" || esc[0]["question_id"] != id.String() {
		t.Fatalf("question_escalated to the lead = %v", esc)
	}
	if n := len(userNotices(t, f.w, f.eng.P.UserID, domain.NoticeQuestionEscalated)); n != 0 {
		t.Errorf("escalation told the recipient %d times", n)
	}
	// The admin hears nothing while a lead exists.
	if n := len(userNotices(t, f.w, f.w.Admin.P.UserID, domain.NoticeQuestionEscalated)); n != 0 {
		t.Errorf("escalation told the admin %d times", n)
	}

	// The lead could answer now. Nobody does.
	f.w.Clock.Advance(23 * time.Hour)
	sweep(questions.SweepResult{Expired: 1})
	sweep(questions.SweepResult{})
	if n := sessionNotices(t, f.w, f.sess, domain.NoticeQuestionExpired); n != 1 {
		t.Errorf("question_expired notices = %d, want 1", n)
	}
	q, err := f.svc.Get(ctx, id)
	if err != nil || q.Status != domain.QuestionExpired || q.ClosedAt == nil {
		t.Fatalf("after expiry = %+v, %v", q, err)
	}
	_, err = f.svc.Answer(ctx, lead.P, id, questions.AnswerInput{Text: "yes"})
	wantCode(t, err, 409, "question_closed")
}

// A question skipped by a whole sweep window is expired, not reminded or
// escalated on the way: expiry runs first and closes it.
func TestSweepAfterALongGapOnlyExpires(t *testing.T) {
	f := setup(t, nil)
	f.ask(t, f.sess, f.agent, questions.Input{Text: "Ok?", Kind: domain.QuestionTechnical})
	f.w.Clock.Advance(8 * 24 * time.Hour)
	got, err := f.svc.Sweep(testdb.Ctx(t))
	if err != nil || got != (questions.SweepResult{Expired: 1}) {
		t.Fatalf("sweep = %+v, %v", got, err)
	}
}

// A session holds at most ten open questions. A reused answer does not
// count, and an ended session asks nothing.
func TestAskLimitsAndEndedSession(t *testing.T) {
	f := setup(t, nil)
	ctx := testdb.Ctx(t)
	for i := range questions.MaxOpenPerSession {
		f.ask(t, f.sess, f.agent, questions.Input{Text: fmt.Sprintf("Question number %d about topic %c?", i, 'a'+i),
			Kind: domain.QuestionTechnical, Fresh: true})
	}
	_, err := f.svc.Ask(ctx, f.agent.P, f.sess, questions.Input{Text: "One more?", Kind: domain.QuestionTechnical})
	wantCode(t, err, 409, "too_many_open_questions")

	for _, to := range []domain.SessionStatus{domain.SessionRunning, domain.SessionDone} {
		if _, err := f.w.Sessions.Transition(ctx, f.agent.P.Actor(), f.sess, to); err != nil {
			t.Fatal(err)
		}
	}
	_, err = f.svc.Ask(ctx, f.agent.P, f.sess, questions.Input{Text: "Still there?", Kind: domain.QuestionTechnical})
	wantCode(t, err, 409, "session_ended")
	_, err = f.svc.Ask(ctx, f.agent.P, uuid.New(), questions.Input{Text: "Anyone?", Kind: domain.QuestionTechnical})
	wantCode(t, err, 404, "not_found")
}

// Secrets in the question never reach the table, the notice, or the model.
func TestAskRedactsSecrets(t *testing.T) {
	ph := &fakePhraser{out: "Can the app use this access key?"}
	f := setup(t, ph)
	requester := f.w.User(t, "rita", domain.RoleRequester)
	s, agent := f.w.Session(t, requester, f.project.ID)
	key := "AKIA" + "IOSFODNN7EXAMPLE"
	r := f.ask(t, s.ID, agent, questions.Input{Text: "Can I use " + key + " here?", Kind: domain.QuestionProduct,
		Context: "found " + key})
	if !r.Question.Redacted || strings.Contains(r.Question.Text, key) || strings.Contains(r.Question.Context, key) ||
		strings.Contains(ph.got, key) {
		t.Fatalf("question = %+v, phraser saw %q", r.Question, ph.got)
	}
	if n := count(t, f.w, `SELECT count(*) FROM notices WHERE payload::text LIKE '%' || $1 || '%'`, key); n != 0 {
		t.Errorf("%d notices hold the key", n)
	}
	if n := count(t, f.w, `SELECT count(*) FROM questions WHERE text LIKE '%' || $1 || '%' OR phrased_text LIKE '%' || $1 || '%'`, key); n != 0 {
		t.Errorf("%d questions hold the key", n)
	}
}

// A plain reader gets the model's rewrite when it is safe, with the agent's
// options under it. A technical reader never calls the model.
func TestPhrasingByReader(t *testing.T) {
	ph := &fakePhraser{out: "Should the price people see include tax?"}
	f := setup(t, ph)
	requester := f.w.User(t, "rita", domain.RoleRequester)
	s, agent := f.w.Session(t, requester, f.project.ID)
	r := f.ask(t, s.ID, agent, questions.Input{Text: "Should the display price be gross?", Kind: domain.QuestionProduct,
		Options: []string{"gross", "net"}})
	q := r.Question
	if q.PhrasedFor != domain.SkillPlain || q.PhrasedBy != domain.PhrasedByLLM ||
		!strings.HasPrefix(q.PhrasedText, "Should the price people see include tax?") ||
		!strings.Contains(q.PhrasedText, "1. gross\n2. net") || q.Text != "Should the display price be gross?" {
		t.Fatalf("plain question = %+v", q)
	}
	calls := ph.calls
	f.ask(t, f.sess, f.agent, questions.Input{Text: "Gross or net in the API?", Kind: domain.QuestionTechnical})
	if ph.calls != calls {
		t.Error("the model phrased a question for a technical reader")
	}
}

type fakePhraser struct {
	mu    sync.Mutex
	out   string
	calls int
	got   string
}

func (p *fakePhraser) Phrase(_ context.Context, question, background string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	p.got = question + "\n" + background
	return p.out, nil
}

// List keeps open questions by default, newest first, and filters by the
// floor a role meets.
func TestList(t *testing.T) {
	f := setup(t, nil)
	ctx := testdb.Ctx(t)
	p := f.ask(t, f.sess, f.agent, questions.Input{Text: "Product thing?", Kind: domain.QuestionProduct})
	f.w.Clock.Advance(time.Second)
	tq := f.ask(t, f.sess, f.agent, questions.Input{Text: "Technical thing?", Kind: domain.QuestionTechnical})

	all, err := f.svc.List(ctx, f.project.ID, questions.ListQuery{})
	if err != nil || len(all) != 2 || all[0].ID != tq.Question.ID {
		t.Fatalf("list = %v, %v", all, err)
	}
	req, err := f.svc.List(ctx, f.project.ID, questions.ListQuery{AnswerableBy: domain.RoleRequester})
	if err != nil || len(req) != 1 || req[0].ID != p.Question.ID {
		t.Fatalf("answerable by a requester = %v, %v", req, err)
	}
	if _, err := f.svc.List(ctx, f.project.ID, questions.ListQuery{Limit: 500}); err == nil {
		t.Error("limit 500 accepted")
	}
	closed, err := f.svc.List(ctx, f.project.ID, questions.ListQuery{Statuses: []domain.QuestionStatus{domain.QuestionAnswered}})
	if err != nil || len(closed) != 0 {
		t.Fatalf("answered = %v, %v", closed, err)
	}
}

// Fifteen asks at once on one session: the per-session lock lets exactly
// ten open.
func TestConcurrentAsksHoldTheLimit(t *testing.T) {
	f := setup(t, nil)
	ctx := testdb.Ctx(t)
	var wg sync.WaitGroup
	errs := make([]error, 15)
	for i := range errs {
		wg.Go(func() {
			_, errs[i] = f.svc.Ask(ctx, f.agent.P, f.sess, questions.Input{
				Text: fmt.Sprintf("Concurrent question %d?", i), Kind: domain.QuestionTechnical, Fresh: true})
		})
	}
	wg.Wait()
	ok, limited := 0, 0
	for _, err := range errs {
		if err == nil {
			ok++
		} else if ae, is := apperr.As(err); is && ae.Code == "too_many_open_questions" {
			limited++
		} else {
			t.Errorf("ask: %v", err)
		}
	}
	if ok != questions.MaxOpenPerSession || limited != 5 {
		t.Fatalf("ok %d, limited %d, want %d and 5", ok, limited, questions.MaxOpenPerSession)
	}
	if n := count(t, f.w, `SELECT count(*) FROM questions WHERE session_id = $1`, f.sess); n != questions.MaxOpenPerSession {
		t.Errorf("rows = %d", n)
	}
}
