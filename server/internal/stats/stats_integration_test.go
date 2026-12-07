// SPDX-License-Identifier: Apache-2.0

//go:build integration

package stats_test

import (
	"math"
	"reflect"
	"testing"
	"time"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/claims"
	"zentri.dev/zentri/server/internal/decisions"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/intents"
	"zentri.dev/zentri/server/internal/projects"
	"zentri.dev/zentri/server/internal/questions"
	"zentri.dev/zentri/server/internal/stats"
	"zentri.dev/zentri/server/internal/testdb"
)

func register(t *testing.T, w *testdb.World, who testdb.Caller, p projects.Project, prompt string, res domain.Resolution) intents.RegisterResult {
	t.Helper()
	r, err := w.Intents.Register(testdb.Ctx(t), who.P, p, intents.RegisterInput{Input: intents.Input{Prompt: prompt}, Resolution: res})
	if err != nil || !r.Registered {
		t.Fatalf("register %q: %v %+v", res, err, r)
	}
	return r
}

// Every metric counts its own events in the window, in this project only.
func TestProjectStats(t *testing.T) {
	w := testdb.NewWorld(t)
	ctx := testdb.Ctx(t)
	p, other := w.Project(t, "web"), w.Project(t, "api")
	ben := w.User(t, "ben", domain.RoleEngineer)
	maria := w.User(t, "maria", domain.RoleEngineer)
	lena := w.User(t, "lena", domain.RoleLead)
	qs := questions.NewService(w.App, w.Clock, questions.Config{Intents: w.Intents}, nil)
	ds := decisions.NewService(w.App, w.Clock, decisions.Config{Intents: w.Intents}, nil)
	svc := stats.NewService(w.App, w.Clock)

	// Duplicates: joining as a watcher counts, a new intent does not.
	const csv = "Add CSV export to the monthly reports page"
	r1 := register(t, w, ben, p, csv, domain.ResolutionNone)
	if r := register(t, w, maria, p, csv, domain.ResolutionJoinAsWatcher); r.Intent.Class != domain.ClassActiveDuplicate {
		t.Fatalf("watcher class %q", r.Intent.Class)
	}
	// maria's and lena's sessions ran one skill version; ben's recorded none.
	const version = "abcdef012345678901234567"
	v := version
	r3, err := w.Intents.Register(ctx, maria.P, p, intents.RegisterInput{Input: intents.Input{Prompt: "Rename the billing settings tab"},
		Resolution: domain.ResolutionNone, SkillsVersion: &v})
	if err != nil || !r3.Registered || r3.Session == nil {
		t.Fatalf("register with a skills version: %v %+v", err, r3)
	}
	if r := register(t, w, lena, p, "Translate the onboarding emails into German", domain.ResolutionNone); r.Session == nil {
		t.Fatalf("lena's intent started no session: %+v", r)
	} else if _, err := w.App.Exec(ctx, `UPDATE sessions SET skills_version = $2 WHERE id = $1`, r.Session.ID, version); err != nil {
		t.Fatal(err)
	}
	if r1.Intent.Class != domain.ClassNew || r3.Intent.Class != domain.ClassNew {
		t.Fatalf("new intent classes %q %q", r1.Intent.Class, r3.Intent.Class)
	}
	benAgent, mariaAgent := w.Caller(t, r1.Token), w.Caller(t, r3.Token)

	// Conflicts: maria's session is refused a.go twice. The repeat folds into
	// one notice and still counts. The holder's notice does not count.
	if _, err := w.Claims.Request(ctx, benAgent.P.Actor(), r1.Session.ID, []string{"a.go"}, claims.Options{}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		res, err := w.Claims.Request(ctx, mariaAgent.P.Actor(), r3.Session.ID, []string{"a.go"}, claims.Options{})
		if err != nil || len(res.Denied) != 1 {
			t.Fatalf("conflicting claim = %+v %v", res, err)
		}
	}

	// Questions: two answered by a person after 10 and 30 minutes, one
	// reused, one expired, one open.
	ask := func(agent testdb.Caller, in questions.Input) questions.AskResult {
		t.Helper()
		r, err := qs.Ask(ctx, agent.P, agent.P.SessionID, in)
		if err != nil {
			t.Fatalf("ask %q: %v", in.Text, err)
		}
		return r
	}
	answer := func(r questions.AskResult, text string) {
		t.Helper()
		if _, err := qs.Answer(ctx, ben.P, r.Question.ID, questions.AnswerInput{Text: text}); err != nil {
			t.Fatalf("answer: %v", err)
		}
	}
	expiring := ask(benAgent, questions.Input{Text: "May the export drop the totals row?", Kind: domain.QuestionProduct, Blocking: true})
	currency := ask(benAgent, questions.Input{Text: "Which currency should invoices use by default?", Kind: domain.QuestionProduct})
	w.Clock.Advance(10 * time.Minute)
	answer(currency, "EUR")
	archived := ask(benAgent, questions.Input{Text: "Should exports include archived reports?", Kind: domain.QuestionProduct})
	w.Clock.Advance(30 * time.Minute)
	answer(archived, "No")
	if r := ask(mariaAgent, questions.Input{Text: "Which currency should the invoices use by default?",
		Kind: domain.QuestionProduct}); r.Question.Answer == nil || r.Question.Answer.Source != domain.AnswerReuse {
		t.Fatalf("second currency ask was not reused: %+v", r)
	}
	w.Clock.Advance(25 * time.Hour)
	if sw, err := qs.Sweep(ctx); err != nil || sw.Expired != 1 {
		t.Fatalf("sweep = %+v %v", sw, err)
	}
	if got, _ := qs.Get(ctx, expiring.Question.ID); got.Status != domain.QuestionExpired {
		t.Fatalf("expiring question is %q", got.Status)
	}
	ask(benAgent, questions.Input{Text: "Should the file name carry the month?", Kind: domain.QuestionProduct})

	// Decisions: one low accepted at once, one approved, one rejected, one
	// waiting. Another project's decision does not count.
	propose := func(agent testdb.Caller, title string, risk domain.Risk) decisions.Decision {
		t.Helper()
		d, err := ds.Propose(ctx, agent.P, agent.P.SessionID, decisions.Input{Title: title, Context: "c", Decision: "d",
			Consequences: "e", Risk: risk})
		if err != nil {
			t.Fatalf("propose %q: %v", title, err)
		}
		return d
	}
	propose(benAgent, "Stream rows instead of buffering", domain.RiskLow)
	for title, verdict := range map[string]domain.Verdict{"Sign export links": domain.VerdictApproved,
		"Cache exports for a day": domain.VerdictRejected} {
		d := propose(benAgent, title, domain.RiskHigh)
		if _, err := ds.Review(ctx, lena.P, d.ID, decisions.ReviewInput{Verdict: verdict}); err != nil {
			t.Fatal(err)
		}
	}
	propose(benAgent, "Let viewers export", domain.RiskHigh)
	_, otherAgent := w.Session(t, maria, other.ID)
	propose(otherAgent, "Use one worker", domain.RiskLow)

	st, err := svc.Project(ctx, p.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if st.Days != stats.DefaultDays || !st.Until.Equal(w.Clock.Now()) || st.Until.Sub(st.Since) != 30*24*time.Hour ||
		st.ProjectID != p.ID {
		t.Errorf("window = %d days [%v, %v) for %v", st.Days, st.Since, st.Until, st.ProjectID)
	}
	if st.DuplicatesPrevented != 1 || st.ConflictsAvoided != 2 || st.AnswersReused != 1 {
		t.Errorf("duplicates %d, conflicts %d, reused %d, want 1, 2, 1", st.DuplicatesPrevented, st.ConflictsAvoided, st.AnswersReused)
	}
	tta := st.TimeToAnswer
	if tta.Count != 2 || tta.MedianSeconds == nil || tta.P90Seconds == nil ||
		math.Abs(*tta.MedianSeconds-1200) > 0.001 || math.Abs(*tta.P90Seconds-1680) > 0.001 {
		t.Errorf("time to answer = %d %v %v, want 2 1200 1680", tta.Count, deref(tta.MedianSeconds), deref(tta.P90Seconds))
	}
	if st.Questions != (stats.Questions{Open: 1, Answered: 3, Expired: 1}) {
		t.Errorf("questions = %+v", st.Questions)
	}
	if st.Decisions != (stats.Decisions{Pending: 1, Approved: 1, Rejected: 1, AutoAccepted: 1}) {
		t.Errorf("decisions = %+v", st.Decisions)
	}
	// Skills: maria's session asked the reused question and was refused
	// a.go twice. The other project's session does not count.
	if want := []stats.SkillStats{
		{Version: version, Sessions: 2, RepeatQuestions: 1, RefusedClaims: 2},
		{Version: stats.UnknownSkills, Sessions: 1},
	}; !reflect.DeepEqual(st.Skills, want) {
		t.Errorf("skills = %+v, want %+v", st.Skills, want)
	}

	// A month later the window holds nothing, and the timings are absent.
	w.Clock.Advance(31 * 24 * time.Hour)
	st, err = svc.Project(ctx, p.ID, 30)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(st, stats.Stats{ProjectID: p.ID, Days: 30, Since: st.Since, Until: st.Until, Skills: []stats.SkillStats{}}) {
		t.Errorf("stats a month later = %+v", st)
	}

	for _, days := range []int{-1, 366} {
		if _, err := svc.Project(ctx, p.ID, days); err == nil {
			t.Errorf("days %d accepted", days)
		} else if ae, ok := apperr.As(err); !ok || ae.Status != 400 {
			t.Errorf("days %d: %v, want 400", days, err)
		}
	}
}

func deref(f *float64) any {
	if f == nil {
		return nil
	}
	return *f
}
