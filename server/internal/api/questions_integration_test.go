// SPDX-License-Identifier: Apache-2.0

//go:build integration

package api_test

import (
	"net/http"
	"testing"

	"zentri.dev/zentri/server/internal/decisions"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/intents"
	"zentri.dev/zentri/server/internal/prd"
	"zentri.dev/zentri/server/internal/questions"
	"zentri.dev/zentri/server/internal/stats"
	"zentri.dev/zentri/server/internal/testdb"
)

func wantStatus(t *testing.T, res testdb.Response, status int, code string) {
	t.Helper()
	if res.Status != status || (code != "" && res.ErrorCode() != code) {
		t.Fatalf("got %d %s, want %d %s", res.Status, res.Body, status, code)
	}
}

// An agent asks over REST and gets a pending handle at once. Only a person
// at the floor answers, once. The agent reads the answer back.
func TestQuestionsOverREST(t *testing.T) {
	w := testdb.NewWorld(t)
	p := w.Project(t, "web")
	ben := w.User(t, "ben", domain.RoleEngineer)
	vic := w.User(t, "vic", domain.RoleViewer)
	s, agent := w.Session(t, ben, p.ID)
	_, otherAgent := w.Session(t, ben, p.ID)

	res := w.Do(t, "POST", "/v1/sessions/"+s.ID.String()+"/questions", agent.Token,
		map[string]any{"text": "Should the cache key include the locale?", "kind": "technical", "options": []string{"Yes", "No"}})
	wantStatus(t, res, http.StatusCreated, "")
	var asked struct {
		questions.AskResult
		Digest string `json:"digest"`
	}
	res.JSON(t, &asked)
	q := asked.Question
	if asked.Status != questions.AskPending || q.Recipient.Handle != "ben" || q.AnswerFloor != domain.RoleEngineer {
		t.Fatalf("ask = %s", res.Body)
	}
	qPath := "/v1/questions/" + q.ID.String()

	// Another session's token, a person's token on the ask route, and another
	// org are refused.
	wantStatus(t, w.Do(t, "GET", qPath, otherAgent.Token, nil), http.StatusForbidden, "forbidden")
	wantStatus(t, w.Do(t, "POST", "/v1/sessions/"+s.ID.String()+"/questions", ben.Token,
		map[string]any{"text": "x?", "kind": "technical"}), http.StatusForbidden, "forbidden")
	wantStatus(t, w.Do(t, "GET", qPath, w.ForeignAdmin(t).Token, nil), http.StatusNotFound, "not_found")

	list := w.Do(t, "GET", "/v1/projects/"+p.ID.String()+"/questions?answerable=true&mine=true", ben.Token, nil)
	wantStatus(t, list, http.StatusOK, "")
	var listed struct {
		Questions []questions.Question `json:"questions"`
	}
	list.JSON(t, &listed)
	if len(listed.Questions) != 1 || listed.Questions[0].ID != q.ID {
		t.Fatalf("list = %s", list.Body)
	}
	wantStatus(t, w.Do(t, "GET", "/v1/projects/"+p.ID.String()+"/questions?mine=maybe", ben.Token, nil),
		http.StatusBadRequest, "invalid_request")
	wantStatus(t, w.Do(t, "GET", "/v1/projects/"+p.ID.String()+"/questions", agent.Token, nil), http.StatusForbidden, "forbidden")

	// A viewer is below a technical question's floor, and an agent never
	// answers.
	wantStatus(t, w.Do(t, "POST", qPath+"/answer", vic.Token, map[string]any{"option": 1}), http.StatusForbidden, "forbidden")
	wantStatus(t, w.Do(t, "POST", qPath+"/answer", agent.Token, map[string]any{"option": 1}), http.StatusForbidden, "forbidden")
	ans := w.Do(t, "POST", qPath+"/answer", ben.Token, map[string]any{"option": 1})
	wantStatus(t, ans, http.StatusOK, "")
	wantStatus(t, w.Do(t, "POST", qPath+"/answer", ben.Token, map[string]any{"option": 2}), http.StatusConflict, "question_closed")

	got := w.Do(t, "GET", qPath, agent.Token, nil)
	wantStatus(t, got, http.StatusOK, "")
	var read questions.Question
	got.JSON(t, &read)
	if read.Status != domain.QuestionAnswered || read.Answer == nil || read.Answer.Text != "Yes" {
		t.Fatalf("read = %s", got.Body)
	}
}

// A high-risk decision waits. Its proposer and every agent are refused.
// Another lead approves, once.
func TestDecisionsOverREST(t *testing.T) {
	w := testdb.NewWorld(t)
	p := w.Project(t, "web")
	lena := w.User(t, "lena", domain.RoleLead)
	omar := w.User(t, "omar", domain.RoleLead)
	vic := w.User(t, "vic", domain.RoleViewer)
	s, agent := w.Session(t, lena, p.ID)

	res := w.Do(t, "POST", "/v1/sessions/"+s.ID.String()+"/decisions", agent.Token, map[string]any{
		"title": "Store session tokens hashed with SHA-256", "context": "Tokens sit in the database.",
		"decision": "Hash them.", "consequences": "A lost token cannot be shown again."})
	wantStatus(t, res, http.StatusCreated, "")
	var proposed struct {
		Decision decisions.Decision `json:"decision"`
	}
	res.JSON(t, &proposed)
	d := proposed.Decision
	if d.Status != domain.DecisionProposed || d.Risk != domain.RiskHigh || d.RiskStated != domain.RiskLow || d.RiskReason == "" {
		t.Fatalf("proposed = %s", res.Body)
	}
	dPath := "/v1/decisions/" + d.ID.String()

	wantStatus(t, w.Do(t, "POST", dPath+"/review", lena.Token, map[string]any{"verdict": "approved"}), http.StatusForbidden, "forbidden")
	wantStatus(t, w.Do(t, "POST", dPath+"/review", agent.Token, map[string]any{"verdict": "approved"}), http.StatusForbidden, "forbidden")
	wantStatus(t, w.Do(t, "POST", dPath+"/review", vic.Token, map[string]any{"verdict": "approved"}), http.StatusForbidden, "forbidden")
	wantStatus(t, w.Do(t, "POST", dPath+"/review", omar.Token, map[string]any{"verdict": "maybe"}), http.StatusUnprocessableEntity, "")
	approved := w.Do(t, "POST", dPath+"/review", omar.Token, map[string]any{"verdict": "approved", "comment": "Fine."})
	wantStatus(t, approved, http.StatusOK, "")
	var out decisions.Decision
	approved.JSON(t, &out)
	if out.Status != domain.DecisionAccepted || out.Review == nil || out.Review.Reviewer.Handle != "omar" {
		t.Fatalf("approved = %s", approved.Body)
	}
	wantStatus(t, w.Do(t, "POST", dPath+"/review", w.Admin.Token, map[string]any{"verdict": "rejected"}), http.StatusConflict,
		"decision_not_proposed")

	// The agent searches its project's decisions and reads one.
	search := w.Do(t, "GET", "/v1/projects/"+p.ID.String()+"/decisions?q=hash+session+tokens&limit=5", agent.Token, nil)
	wantStatus(t, search, http.StatusOK, "")
	var found struct {
		Decisions []decisions.Decision `json:"decisions"`
	}
	search.JSON(t, &found)
	if len(found.Decisions) != 1 || found.Decisions[0].ID != d.ID || found.Decisions[0].Score == nil {
		t.Fatalf("search = %s", search.Body)
	}
	wantStatus(t, w.Do(t, "GET", dPath, agent.Token, nil), http.StatusOK, "")
	wantStatus(t, w.Do(t, "GET", "/v1/projects/"+p.ID.String()+"/decisions?limit=0", vic.Token, nil), http.StatusBadRequest, "")
	wantStatus(t, w.Do(t, "GET", "/v1/projects/"+p.ID.String()+"/decisions?limit=51", vic.Token, nil), http.StatusBadRequest, "")
}

// The PRD takes revisions from its own session and reads back by intent.
func TestPRDOverREST(t *testing.T) {
	w := testdb.NewWorld(t)
	p := w.Project(t, "web")
	ben := w.User(t, "ben", domain.RoleEngineer)
	r, err := w.Intents.Register(testdb.Ctx(t), ben.P, p, intents.RegisterInput{Input: intents.Input{Prompt: "Add CSV export to reports"}})
	if err != nil || r.Session == nil {
		t.Fatalf("register: %v %+v", err, r)
	}
	agent := w.Caller(t, r.Token)
	path := "/v1/sessions/" + r.Session.ID.String() + "/prd"
	body := map[string]any{"title": "CSV export", "body": "# Goal\nExport reports.", "base_revision": 0}

	res := w.Do(t, "POST", path, agent.Token, body)
	wantStatus(t, res, http.StatusCreated, "")
	var stored struct {
		PRD prd.PRD `json:"prd"`
	}
	res.JSON(t, &stored)
	if stored.PRD.Revision != 1 || stored.PRD.IntentID != r.Intent.ID {
		t.Fatalf("stored = %s", res.Body)
	}
	wantStatus(t, w.Do(t, "POST", path, agent.Token, body), http.StatusConflict, "stale_revision")
	wantStatus(t, w.Do(t, "POST", path, ben.Token, body), http.StatusForbidden, "forbidden")

	intentPath := "/v1/intents/" + r.Intent.ID.String() + "/prd"
	got := w.Do(t, "GET", intentPath, ben.Token, nil)
	wantStatus(t, got, http.StatusOK, "")
	wantStatus(t, w.Do(t, "GET", intentPath+"?revision=1", agent.Token, nil), http.StatusOK, "")
	wantStatus(t, w.Do(t, "GET", intentPath+"?revision=2", ben.Token, nil), http.StatusNotFound, "not_found")
	wantStatus(t, w.Do(t, "GET", intentPath+"?revision=0", ben.Token, nil), http.StatusBadRequest, "invalid_request")
}

// Stats are for people, over 1 to 365 days.
func TestStatsOverREST(t *testing.T) {
	w := testdb.NewWorld(t)
	p := w.Project(t, "web")
	vic := w.User(t, "vic", domain.RoleViewer)
	_, agent := w.Session(t, vic, p.ID)
	path := "/v1/projects/" + p.ID.String() + "/stats"

	res := w.Do(t, "GET", path+"?days=7", vic.Token, nil)
	wantStatus(t, res, http.StatusOK, "")
	var st stats.Stats
	res.JSON(t, &st)
	if st.Days != 7 || st.ProjectID != p.ID || st.TimeToAnswer.MedianSeconds != nil {
		t.Fatalf("stats = %s", res.Body)
	}
	wantStatus(t, w.Do(t, "GET", path, agent.Token, nil), http.StatusForbidden, "forbidden")
	for _, days := range []string{"0", "366", "x"} {
		wantStatus(t, w.Do(t, "GET", path+"?days="+days, vic.Token, nil), http.StatusBadRequest, "invalid_request")
	}
}
