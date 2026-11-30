// SPDX-License-Identifier: Apache-2.0

package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/auth"
	"zentri.dev/zentri/server/internal/decisions"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/oneline"
	"zentri.dev/zentri/server/internal/prd"
	"zentri.dev/zentri/server/internal/questions"
)

// The tools of ADR-0009. An agent asks a person, proposes and searches
// decisions, and writes its intent's PRD. Nothing here waits for a person:
// an ask returns a pending handle at once, and the agent checks it again.

// askInput either asks a new question or, with only QuestionID, checks an
// earlier one.
type askInput struct {
	QuestionID *uuid.UUID `json:"question_id,omitempty"`
	questions.Input
}

// askReply is what an agent reads about its question. It leaves out the
// phrasing meant for the person.
type askReply struct {
	// Status is pending, answered, or expired.
	Status     string            `json:"status"`
	QuestionID uuid.UUID         `json:"question_id"`
	Recipient  string            `json:"recipient"`
	ExpireAt   time.Time         `json:"expire_at"`
	Answer     *questions.Answer `json:"answer,omitempty"`
	// Next says what the agent does now.
	Next string `json:"next"`
}

const (
	nextPending = "A person was asked. The answer arrives as a question_answered notice. " +
		"Call zentri_ask with only question_id to check sooner."
	nextReused = "This answer was reused from an earlier question. If it does not fit, ask again with fresh: true."
	nextAnswer = "A person answered. Follow the answer."
	nextExpire = "Nobody answered in time. Go on with your best judgement and say so."
)

func replyFor(q questions.Question) askReply {
	r := askReply{QuestionID: q.ID, Recipient: q.Recipient.Handle, ExpireAt: q.ExpireAt, Answer: q.Answer}
	switch q.Status {
	case domain.QuestionAnswered:
		r.Status, r.Next = questions.AskAnswered, nextAnswer
		if q.Answer != nil && q.Answer.Source == domain.AnswerReuse {
			r.Next = nextReused
		}
	case domain.QuestionExpired:
		r.Status, r.Next = string(domain.QuestionExpired), nextExpire
	default:
		r.Status, r.Next = questions.AskPending, nextPending
	}
	return r
}

func ask(ctx context.Context, c *call, in askInput) (string, error) {
	if in.QuestionID != nil {
		if in.Text != "" || in.Kind != "" || in.Context != "" || len(in.Options) > 0 || in.Blocking || in.Fresh {
			return "", apperr.Invalid("question_id checks an earlier question, so send it alone")
		}
		return checkQuestion(ctx, c, *in.QuestionID)
	}
	s, err := c.session(ctx, auth.QuestionsCreate)
	if err != nil {
		return "", err
	}
	res, err := c.d.Questions.Ask(ctx, c.p, s.ID, in.Input)
	if err != nil {
		return "", err
	}
	return jsonText(replyFor(res.Question))
}

func checkQuestion(ctx context.Context, c *call, id uuid.UUID) (string, error) {
	q, err := c.d.Questions.Get(ctx, id)
	if err != nil {
		return "", err
	}
	r := auth.Resource{OrgID: q.OrgID, ProjectID: q.ProjectID, SessionID: q.SessionID, Floor: q.AnswerFloor}
	if _, err := c.authorize(auth.QuestionsRead, r); err != nil {
		// As over REST, a question in another org does not exist.
		if q.OrgID != c.p.OrgID {
			return "", apperr.NotFound("question")
		}
		return "", err
	}
	return jsonText(replyFor(q))
}

type searchInput struct {
	Query  string                  `json:"query,omitempty"`
	Status []domain.DecisionStatus `json:"status,omitempty"`
	Limit  int                     `json:"limit,omitempty"`
}

// maxSearchResults bounds zentri_search_decisions, so every result fits.
const maxSearchResults = 20

// decisionText bounds the decision text each search result shows, in runes.
const decisionText = 600

// decisionBrief is one search result: enough to know whether a decision
// applies, with its text cut to decisionText.
type decisionBrief struct {
	ID         uuid.UUID             `json:"id"`
	Title      string                `json:"title"`
	Status     domain.DecisionStatus `json:"status"`
	Risk       domain.Risk           `json:"risk"`
	Decision   string                `json:"decision"`
	Supersedes *uuid.UUID            `json:"supersedes,omitempty"`
	Score      *float64              `json:"score,omitempty"`
	CreatedAt  time.Time             `json:"created_at"`
}

// searchBudget is the room for results in a zentri_search_decisions result.
// The rest is for the digest and the JSON around the results.
const searchBudget = MaxResultBytes - 4<<10

func searchDecisions(ctx context.Context, c *call, in searchInput) (string, error) {
	s, err := c.session(ctx)
	if err != nil {
		return "", err
	}
	sr := s.Resource()
	if _, err := c.authorize(auth.DecisionsList, auth.Resource{OrgID: sr.OrgID, ProjectID: sr.ProjectID}); err != nil {
		return "", err
	}
	list, err := c.d.Decisions.Search(ctx, s.ProjectID, decisions.SearchQuery{Q: in.Query, Statuses: in.Status, Limit: in.Limit})
	if err != nil {
		return "", err
	}
	out := []decisionBrief{}
	used := 0
	for _, d := range list {
		b := decisionBrief{ID: d.ID, Title: d.Title, Status: d.Status, Risk: d.Risk,
			Decision: oneline.Truncate(d.Decision, decisionText), Supersedes: d.Supersedes, Score: d.Score, CreatedAt: d.CreatedAt}
		raw, err := json.Marshal(b)
		if err != nil {
			return "", fmt.Errorf("mcp: encode decision: %w", err)
		}
		if used+len(raw) > searchBudget {
			break
		}
		out = append(out, b)
		used += len(raw) + 1
	}
	return jsonText(struct {
		Decisions []decisionBrief `json:"decisions"`
		// More says the search found more than fit.
		More bool `json:"more"`
	}{out, len(list) > len(out)})
}

// proposeReply is what an agent reads about its proposal. It knows the text,
// so the reply carries only what the coordinator decided.
type proposeReply struct {
	DecisionID uuid.UUID             `json:"decision_id"`
	Status     domain.DecisionStatus `json:"status"`
	Risk       domain.Risk           `json:"risk"`
	RiskStated domain.Risk           `json:"risk_stated"`
	RiskReason string                `json:"risk_reason,omitempty"`
	Redacted   bool                  `json:"redacted"`
	Next       string                `json:"next"`
}

const (
	nextAccepted = "Accepted. The decision is on record."
	nextProposed = "High risk. A lead other than your session's owner must approve it before this branch merges. " +
		"The verdict arrives as a decision_decided notice."
)

func proposeDecision(ctx context.Context, c *call, in decisions.Input) (string, error) {
	s, err := c.session(ctx, auth.DecisionsPropose)
	if err != nil {
		return "", err
	}
	d, err := c.d.Decisions.Propose(ctx, c.p, s.ID, in)
	if err != nil {
		return "", err
	}
	next := nextAccepted
	if d.Status == domain.DecisionProposed {
		next = nextProposed
	}
	return jsonText(proposeReply{DecisionID: d.ID, Status: d.Status, Risk: d.Risk, RiskStated: d.RiskStated,
		RiskReason: d.RiskReason, Redacted: d.Redacted, Next: next})
}

// prdReply is the stored revision without its body, which the agent sent.
type prdReply struct {
	IntentID  uuid.UUID `json:"intent_id"`
	Revision  int       `json:"revision"`
	Title     string    `json:"title"`
	Redacted  bool      `json:"redacted"`
	CreatedAt time.Time `json:"created_at"`
	Next      string    `json:"next"`
}

func updatePRD(ctx context.Context, c *call, in prd.Input) (string, error) {
	s, err := c.session(ctx, auth.PRDUpdate)
	if err != nil {
		return "", err
	}
	p, err := c.d.PRD.Update(ctx, c.p, s.ID, in)
	if err != nil {
		return "", err
	}
	return jsonText(prdReply{IntentID: p.IntentID, Revision: p.Revision, Title: p.Title, Redacted: p.Redacted,
		CreatedAt: p.CreatedAt, Next: fmt.Sprintf("Send base_revision %d with the next revision.", p.Revision)})
}
