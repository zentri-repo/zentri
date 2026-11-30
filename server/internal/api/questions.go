// SPDX-License-Identifier: Apache-2.0

package api

import (
	"net/http"
	"strconv"
	"strings"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/auth"
	"zentri.dev/zentri/server/internal/decisions"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/prd"
	"zentri.dev/zentri/server/internal/questions"
)

// Questions, decisions, PRDs, and stats (ADR-0009). Agents write through
// their own session. People read, answer, and review.

type askResponse struct {
	questions.AskResult
	Digest string `json:"digest,omitempty"`
}

func askQuestion(c *call) (int, any, error) {
	s, _, err := c.session()
	if err != nil {
		return 0, nil, err
	}
	var in questions.Input
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	out, err := c.s.d.Questions.Ask(c.r.Context(), c.p, s.ID, in)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, askResponse{AskResult: out, Digest: c.digest(s.ID)}, nil
}

// question loads the {question_id} question and authorizes the route on it.
// The resource carries the asking session and the answer floor.
func (c *call) question() (questions.Question, error) {
	id, err := c.pathID("question_id")
	if err != nil {
		return questions.Question{}, err
	}
	q, err := c.s.d.Questions.Get(c.r.Context(), id)
	if err != nil {
		return questions.Question{}, err
	}
	_, err = c.authorize(auth.Resource{OrgID: q.OrgID, ProjectID: q.ProjectID, SessionID: q.SessionID, Floor: q.AnswerFloor})
	return q, err
}

func getQuestion(c *call) (int, any, error) {
	q, err := c.question()
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, q, nil
}

func answerQuestion(c *call) (int, any, error) {
	q, err := c.question()
	if err != nil {
		return 0, nil, err
	}
	var in questions.AnswerInput
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	out, err := c.s.d.Questions.Answer(c.r.Context(), c.p, q.ID, in)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, out, nil
}

func listQuestions(c *call) (int, any, error) {
	id, _, err := c.project()
	if err != nil {
		return 0, nil, err
	}
	q := c.r.URL.Query()
	var lq questions.ListQuery
	for _, v := range splitList(q.Get("status")) {
		lq.Statuses = append(lq.Statuses, domain.QuestionStatus(v))
	}
	answerable, err := queryBool(q.Get("answerable"), "answerable")
	if err != nil {
		return 0, nil, err
	}
	mine, err := queryBool(q.Get("mine"), "mine")
	if err != nil {
		return 0, nil, err
	}
	if answerable {
		lq.AnswerableBy = c.p.Role
	}
	if mine {
		lq.RecipientID = c.p.UserID
	}
	if lq.Limit, err = queryInt(q.Get("limit"), "limit"); err != nil {
		return 0, nil, err
	}
	list, err := c.s.d.Questions.List(c.r.Context(), id, lq)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, map[string]any{"questions": list}, nil
}

type proposeResponse struct {
	Decision decisions.Decision `json:"decision"`
	Digest   string             `json:"digest,omitempty"`
}

func proposeDecision(c *call) (int, any, error) {
	s, _, err := c.session()
	if err != nil {
		return 0, nil, err
	}
	var in decisions.Input
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	d, err := c.s.d.Decisions.Propose(c.r.Context(), c.p, s.ID, in)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, proposeResponse{Decision: d, Digest: c.digest(s.ID)}, nil
}

func listDecisions(c *call) (int, any, error) {
	id, _, err := c.project()
	if err != nil {
		return 0, nil, err
	}
	q := c.r.URL.Query()
	sq := decisions.SearchQuery{Q: q.Get("q")}
	for _, v := range splitList(q.Get("status")) {
		sq.Statuses = append(sq.Statuses, domain.DecisionStatus(v))
	}
	if sq.Limit, err = queryInt(q.Get("limit"), "limit"); err != nil {
		return 0, nil, err
	}
	list, err := c.s.d.Decisions.Search(c.r.Context(), id, sq)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, map[string]any{"decisions": list}, nil
}

// decision loads the {decision_id} decision and authorizes the route on it.
// The resource's owner is the proposer, so review rules can refuse them.
func (c *call) decision() (decisions.Decision, error) {
	id, err := c.pathID("decision_id")
	if err != nil {
		return decisions.Decision{}, err
	}
	d, err := c.s.d.Decisions.Get(c.r.Context(), id)
	if err != nil {
		return decisions.Decision{}, err
	}
	_, err = c.authorize(auth.Resource{OrgID: d.OrgID, ProjectID: d.ProjectID, SessionID: d.SessionID,
		OwnerUserID: d.ProposedBy.ID})
	return d, err
}

func getDecision(c *call) (int, any, error) {
	d, err := c.decision()
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, d, nil
}

func reviewDecision(c *call) (int, any, error) {
	d, err := c.decision()
	if err != nil {
		return 0, nil, err
	}
	var in decisions.ReviewInput
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	// The service checks the proposer again inside its update, so a stale
	// read here cannot let the proposer through.
	out, err := c.s.d.Decisions.Review(c.r.Context(), c.p, d.ID, in)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, out, nil
}

type prdResponse struct {
	PRD    prd.PRD `json:"prd"`
	Digest string  `json:"digest,omitempty"`
}

func updatePRD(c *call) (int, any, error) {
	s, _, err := c.session()
	if err != nil {
		return 0, nil, err
	}
	var in prd.Input
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	out, err := c.s.d.PRD.Update(c.r.Context(), c.p, s.ID, in)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, prdResponse{PRD: out, Digest: c.digest(s.ID)}, nil
}

func getPRD(c *call) (int, any, error) {
	i, _, err := c.intent()
	if err != nil {
		return 0, nil, err
	}
	rev := 0
	if v := c.r.URL.Query().Get("revision"); v != "" {
		if rev, err = strconv.Atoi(v); err != nil || rev < 1 {
			return 0, nil, apperr.Invalid("revision must be a positive integer")
		}
	}
	out, err := c.s.d.PRD.Get(c.r.Context(), i.ID, rev)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, out, nil
}

func getProjectStats(c *call) (int, any, error) {
	id, _, err := c.project()
	if err != nil {
		return 0, nil, err
	}
	days, err := queryInt(c.r.URL.Query().Get("days"), "days")
	if err != nil {
		return 0, nil, err
	}
	out, err := c.s.d.Stats.Project(c.r.Context(), id, days)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, out, nil
}

// splitList splits a comma-separated query value, dropping empty items.
func splitList(v string) []string {
	var out []string
	for item := range strings.SplitSeq(v, ",") {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}
	return out
}

// queryBool parses an optional boolean query value.
func queryBool(v, name string) (bool, error) {
	switch v {
	case "", "false", "0":
		return false, nil
	case "true", "1":
		return true, nil
	}
	return false, apperr.Invalid(name + " must be true or false")
}

// queryInt parses an optional integer query value. Absent is zero, which
// the services read as their default. The services check the range.
func queryInt(v, name string) (int, error) {
	if v == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return 0, apperr.Invalid(name + " must be a positive integer")
	}
	return n, nil
}
