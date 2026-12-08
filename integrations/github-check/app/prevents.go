// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"
)

// RunPREvent is what the App reports to the coordinator about a run pull
// request (ADR-0025). It carries exactly one of State and Review, and only
// numbers, times and kinds: no login, title, body or other text from GitHub.
type RunPREvent struct {
	ProjectID string       `json:"project_id"`
	Branch    string       `json:"branch"`
	Number    int          `json:"number"`
	State     *RunPRState  `json:"state,omitempty"`
	Review    *RunPRReview `json:"review,omitempty"`
}

// runPRDelivery is a parsed event with the repository it came from, which
// picks the project.
type runPRDelivery struct {
	Event  RunPREvent
	Repo   Repo
	Action string
}

// RunPRState is a pull request's state after one pull_request webhook. At
// is GitHub's updated_at, which orders the events.
type RunPRState struct {
	At        time.Time  `json:"at"`
	ReadyAt   *time.Time `json:"ready_at,omitempty"`
	ClosedAt  *time.Time `json:"closed_at,omitempty"`
	MergedAt  *time.Time `json:"merged_at,omitempty"`
	MergedBy  string     `json:"merged_by,omitempty"`
	AutoMerge bool       `json:"auto_merge"`
}

// RunPRReview is one review a person submitted or had dismissed.
type RunPRReview struct {
	ID          int64     `json:"id"`
	State       string    `json:"state"`
	SubmittedAt time.Time `json:"submitted_at"`
}

// PREvents takes run pull request events. The coordinator answers 404 for a
// pull request it did not queue.
type PREvents interface {
	RecordPullRequestEvent(ctx context.Context, ev RunPREvent) error
}

// RecordPullRequestEvent implements PREvents. The client's token needs
// runs:pr.
func (c *CoordinatorClient) RecordPullRequestEvent(ctx context.Context, ev RunPREvent) error {
	var out struct {
		Applied bool `json:"applied"`
	}
	return c.post(ctx, c.base.JoinPath("v1", "integrations", "github", "pull-requests", "events"), ev, &out)
}

// prFacts are the pull_request fields the App reports. Everything else in
// the payload is dropped at decode.
type prFacts struct {
	Number int64 `json:"number"`
	Draft  bool  `json:"draft"`
	Head   struct {
		Ref  string  `json:"ref"`
		Repo *repoID `json:"repo"`
	} `json:"head"`
	CreatedAt *time.Time `json:"created_at"`
	UpdatedAt *time.Time `json:"updated_at"`
	ClosedAt  *time.Time `json:"closed_at"`
	MergedAt  *time.Time `json:"merged_at"`
	MergedBy  *struct {
		Type string `json:"type"`
	} `json:"merged_by"`
	AutoMerge *struct{} `json:"auto_merge"`
}

type prEventPayload struct {
	Action      string  `json:"action"`
	PullRequest prFacts `json:"pull_request"`
	Review      *struct {
		ID          int64      `json:"id"`
		State       string     `json:"state"`
		SubmittedAt *time.Time `json:"submitted_at"`
		User        *struct {
			Type string `json:"type"`
		} `json:"user"`
	} `json:"review"`
	Repository struct {
		ID       int64  `json:"id"`
		FullName string `json:"full_name"`
	} `json:"repository"`
}

// reviewStates maps GitHub's review states to the coordinator's. A pending
// review is not yet submitted and is not reported.
var reviewStates = map[string]string{
	"approved":          "approved",
	"changes_requested": "changes_requested",
	"commented":         "commented",
	"dismissed":         "dismissed",
}

// parseRunPREvent decodes a pull_request or pull_request_review event for a
// run pull request. It reports ok false, with no error, for any event the
// coordinator does not track: a head that is not a run branch, a head from
// a fork, a review by a bot, or an action that changes nothing it keeps.
// The repository is not yet checked against the map.
func parseRunPREvent(event string, body []byte) (d runPRDelivery, ok bool, err error) {
	var p prEventPayload
	if err := json.Unmarshal(body, &p); err != nil {
		return runPRDelivery{}, false, fmt.Errorf("payload is not a %s event", event)
	}
	pr := p.PullRequest
	if !runBranch.MatchString(pr.Head.Ref) || pr.Head.Repo == nil || pr.Head.Repo.ID != p.Repository.ID {
		return runPRDelivery{}, false, nil
	}
	repo, err := ParseRepo(p.Repository.FullName)
	if err != nil {
		return runPRDelivery{}, false, fmt.Errorf("repository.full_name: %w", err)
	}
	if p.Repository.ID <= 0 {
		return runPRDelivery{}, false, errors.New("repository.id is not a positive integer")
	}
	if pr.Number <= 0 || pr.Number > math.MaxInt32 {
		return runPRDelivery{}, false, errors.New("pull_request.number is not a pull request number")
	}
	d = runPRDelivery{Event: RunPREvent{Branch: pr.Head.Ref, Number: int(pr.Number)}, Repo: repo, Action: p.Action}
	if event == "pull_request_review" {
		rv := p.Review
		if p.Action != "submitted" && p.Action != "dismissed" || rv == nil || rv.User == nil || rv.User.Type != "User" {
			return runPRDelivery{}, false, nil
		}
		state, known := reviewStates[rv.State]
		if !known {
			return runPRDelivery{}, false, nil
		}
		if rv.ID <= 0 || rv.SubmittedAt == nil {
			return runPRDelivery{}, false, errors.New("review has no id or submitted_at")
		}
		d.Event.Review = &RunPRReview{ID: rv.ID, State: state, SubmittedAt: rv.SubmittedAt.UTC()}
		return d, true, nil
	}
	if pr.UpdatedAt == nil || pr.CreatedAt == nil {
		return runPRDelivery{}, false, errors.New("pull_request has no created_at or updated_at")
	}
	st := &RunPRState{At: pr.UpdatedAt.UTC(), ClosedAt: utc(pr.ClosedAt), MergedAt: utc(pr.MergedAt), AutoMerge: pr.AutoMerge != nil}
	switch {
	case p.Action == "opened" && !pr.Draft:
		st.ReadyAt = utc(pr.CreatedAt)
	case p.Action == "ready_for_review":
		st.ReadyAt = utc(pr.UpdatedAt)
	}
	if st.MergedAt != nil {
		if st.ClosedAt == nil {
			st.ClosedAt = st.MergedAt
		}
		// A merger that is not a person's account counts as a bot.
		st.MergedBy = "bot"
		if pr.MergedBy != nil && pr.MergedBy.Type == "User" {
			st.MergedBy = "user"
		}
	}
	d.Event.State = st
	return d, true, nil
}

func utc(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}
