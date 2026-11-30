// SPDX-License-Identifier: Apache-2.0

//go:build integration

package api_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/intents"
	"zentri.dev/zentri/server/internal/questions"
	"zentri.dev/zentri/server/internal/testdb"
)

// refused runs a tool that must fail and returns its error text.
func (a agent) refused(tool string, args map[string]any) string {
	a.t.Helper()
	res, err := a.cs.CallTool(testdb.Ctx(a.t), &sdk.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		a.t.Fatalf("%s: %v", tool, err)
	}
	text := res.Content[0].(*sdk.TextContent).Text
	if !res.IsError {
		a.t.Fatalf("%s succeeded: %s", tool, text)
	}
	return text
}

type askReply struct {
	Status     string            `json:"status"`
	QuestionID uuid.UUID         `json:"question_id"`
	Recipient  string            `json:"recipient"`
	Answer     *questions.Answer `json:"answer"`
	Next       string            `json:"next"`
}

// An agent asks over MCP and gets a pending handle at once. A person answers
// over REST. The agent reads the answer, and a second agent's same question
// is answered from reuse.
func TestAskOverMCP(t *testing.T) {
	w := testdb.NewWorld(t)
	srv := w.Server(t)
	project := w.Project(t, "core").ID
	ben := w.User(t, "ben", domain.RoleEngineer)
	maria := w.User(t, "maria", domain.RoleEngineer)
	_, aTok := w.Session(t, ben, project)
	_, bTok := w.Session(t, maria, project)
	agentA, agentB := connectAgent(t, srv.URL, aTok.Token), connectAgent(t, srv.URL, bTok.Token)
	const question = "Should the cache key include the locale?"

	text, _ := agentA.call("zentri_ask", map[string]any{"text": question, "kind": "technical",
		"options": []string{"Yes", "No"}, "blocking": true})
	first := decode[askReply](t, text)
	if first.Status != "pending" || first.Recipient != "ben" || first.Answer != nil || !strings.Contains(first.Next, "question_id") {
		t.Fatalf("ask = %s", text)
	}
	if text, _ = agentA.call("zentri_ask", map[string]any{"question_id": first.QuestionID}); decode[askReply](t, text).Status != "pending" {
		t.Fatalf("check = %s", text)
	}
	// Another session cannot read A's question, and a question_id travels
	// alone.
	if msg := agentB.refused("zentri_ask", map[string]any{"question_id": first.QuestionID}); !strings.HasPrefix(msg, "forbidden") {
		t.Errorf("B reads A's question: %s", msg)
	}
	if msg := agentA.refused("zentri_ask", map[string]any{"question_id": first.QuestionID, "text": "x?"}); !strings.HasPrefix(msg, "invalid_request") {
		t.Errorf("question_id with text: %s", msg)
	}
	if msg := agentA.refused("zentri_ask", map[string]any{"question_id": uuid.New()}); !strings.HasPrefix(msg, "not_found") {
		t.Errorf("unknown question: %s", msg)
	}

	res := w.Do(t, "POST", "/v1/questions/"+first.QuestionID.String()+"/answer", ben.Token, map[string]any{"option": 1})
	if res.Status != http.StatusOK {
		t.Fatalf("answer: %d %s", res.Status, res.Body)
	}
	text, digest := agentA.call("zentri_ask", map[string]any{"question_id": first.QuestionID})
	got := decode[askReply](t, text)
	if got.Status != "answered" || got.Answer == nil || got.Answer.Text != "Yes" || got.Next != "A person answered. Follow the answer." {
		t.Fatalf("answered check = %s", text)
	}
	if !strings.Contains(digest, "@ben answered question") {
		t.Errorf("A's digest = %q", digest)
	}

	text, _ = agentB.call("zentri_ask", map[string]any{"text": question, "kind": "technical", "options": []string{"Yes", "No"}})
	reused := decode[askReply](t, text)
	if reused.Status != "answered" || reused.Answer == nil || reused.Answer.Source != domain.AnswerReuse ||
		reused.Answer.ReusedFrom == nil || reused.Answer.ReusedFrom.QuestionID != first.QuestionID ||
		reused.Answer.Text != "Yes" || !strings.Contains(reused.Next, "fresh: true") {
		t.Fatalf("reuse = %s", text)
	}
	text, _ = agentB.call("zentri_ask", map[string]any{"text": question, "kind": "technical", "fresh": true})
	if fresh := decode[askReply](t, text); fresh.Status != "pending" || fresh.Recipient != "maria" {
		t.Errorf("fresh ask = %s", text)
	}
}

// An agent proposes a high-risk decision, finds it by search, and writes
// its intent's PRD over MCP.
func TestDecisionsAndPRDOverMCP(t *testing.T) {
	w := testdb.NewWorld(t)
	srv := w.Server(t)
	p := w.Project(t, "core")
	ben := w.User(t, "ben", domain.RoleEngineer)
	r, err := w.Intents.Register(testdb.Ctx(t), ben.P, p, intents.RegisterInput{Input: intents.Input{Prompt: "Hash session tokens at rest"}})
	if err != nil || r.Session == nil {
		t.Fatalf("register: %v %+v", err, r)
	}
	agent := connectAgent(t, srv.URL, r.Token)

	text, _ := agent.call("zentri_propose_decision", map[string]any{"title": "Store session tokens hashed",
		"context": "Tokens sit in the database.", "decision": "Hash them with SHA-256 before storage.",
		"consequences": "A lost token cannot be shown again.", "risk": "low"})
	proposed := decode[struct {
		DecisionID uuid.UUID             `json:"decision_id"`
		Status     domain.DecisionStatus `json:"status"`
		Risk       domain.Risk           `json:"risk"`
		RiskStated domain.Risk           `json:"risk_stated"`
		RiskReason string                `json:"risk_reason"`
		Next       string                `json:"next"`
	}](t, text)
	if proposed.Status != domain.DecisionProposed || proposed.Risk != domain.RiskHigh || proposed.RiskStated != domain.RiskLow ||
		proposed.RiskReason == "" || !strings.Contains(proposed.Next, "must approve") {
		t.Fatalf("propose = %s", text)
	}

	text, _ = agent.call("zentri_search_decisions", map[string]any{"query": "hash session tokens", "limit": 5})
	found := decode[struct {
		Decisions []struct {
			ID     uuid.UUID             `json:"id"`
			Status domain.DecisionStatus `json:"status"`
			Score  *float64              `json:"score"`
		} `json:"decisions"`
		More bool `json:"more"`
	}](t, text)
	if len(found.Decisions) != 1 || found.Decisions[0].ID != proposed.DecisionID || found.Decisions[0].Score == nil || found.More {
		t.Fatalf("search = %s", text)
	}
	if text, _ = agent.call("zentri_search_decisions", map[string]any{"status": []string{"rejected"}}); !strings.Contains(text, `"decisions":[]`) {
		t.Errorf("rejected search = %s", text)
	}

	prd := map[string]any{"title": "Hashed tokens", "body": "# Goal\nNo token in plain text.", "base_revision": 0}
	text, _ = agent.call("zentri_update_prd", prd)
	if !strings.Contains(text, `"revision":1`) || !strings.Contains(text, "base_revision 1") {
		t.Fatalf("prd = %s", text)
	}
	if msg := agent.refused("zentri_update_prd", prd); !strings.HasPrefix(msg, "stale_revision") {
		t.Errorf("stale prd: %s", msg)
	}

	// A session with no intent has no PRD to write.
	_, plain := w.Session(t, ben, p.ID)
	if msg := connectAgent(t, srv.URL, plain.Token).refused("zentri_update_prd", prd); !strings.Contains(msg, "no intent") {
		t.Errorf("prd without an intent: %s", msg)
	}
}
