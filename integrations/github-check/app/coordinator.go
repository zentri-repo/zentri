// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

const (
	coordinatorTimeout   = 30 * time.Second
	maxCoordinatorReply  = 8 << 20
	maxCoordinatorErrors = 64 << 10
)

// Errors the coordinator client returns. Branch on them with errors.Is.
var (
	// ErrCoordinatorUnavailable means the coordinator did not answer, or
	// answered 429 or 5xx. A retry may succeed.
	ErrCoordinatorUnavailable = errors.New("coordinator is unavailable")
	// ErrCoordinatorRefused means the coordinator answered 4xx. The error
	// carries its code and message.
	ErrCoordinatorRefused = errors.New("coordinator refused the request")
	// ErrCoordinatorBadResponse means a 200 reply was not what the call
	// returns.
	ErrCoordinatorBadResponse = errors.New("coordinator reply is not valid")
)

// MergeCheckRequest is the merge check's body (ADR-0008, 4.2).
type MergeCheckRequest struct {
	HeadRef     string   `json:"head_ref"`
	HeadSHA     string   `json:"head_sha"`
	BaseRef     string   `json:"base_ref"`
	PullRequest int      `json:"pull_request"`
	Files       []string `json:"files"`
}

// MergeCheckResult is the merge check's verdict (ADR-0008, 4.5).
type MergeCheckResult struct {
	Conclusion Conclusion `json:"conclusion"`
	Summary    string     `json:"summary"`
	SessionID  string     `json:"session_id"`
	Findings   []Finding  `json:"findings"`
}

// Finding is one broken rule on one path, or on one decision.
type Finding struct {
	Rule      string `json:"rule"`
	Path      string `json:"path"`
	SessionID string `json:"session_id"`
	IntentID  string `json:"intent_id"`
	// DecisionID is set for the decision rule (ADR-0009, section 4).
	DecisionID string `json:"decision_id"`
}

// AutomergeResult is the auto-merge eligibility verdict (ADR-0022). The App
// renders it from these fields and never posts the coordinator's Markdown.
type AutomergeResult struct {
	Conclusion     Conclusion        `json:"conclusion"`
	SessionID      *string           `json:"session_id"`
	MergeCheck     Conclusion        `json:"merge_check"`
	Risk           string            `json:"risk"`
	Reasons        []AutomergeReason `json:"reasons"`
	ReasonsOmitted int               `json:"reasons_omitted"`
	Budgets        []BudgetResult    `json:"budgets"`
}

// AutomergeReason is one rule the pull request failed.
type AutomergeReason struct {
	Rule   string  `json:"rule"`
	Detail string  `json:"detail"`
	Path   *string `json:"path"`
	Metric string  `json:"metric"`
}

// BudgetResult is one budget with the worst value CI reported for the head
// commit. Value is nil when none was reported.
type BudgetResult struct {
	Metric string   `json:"metric"`
	Max    *float64 `json:"max"`
	Min    *float64 `json:"min"`
	Value  *float64 `json:"value"`
	Pass   bool     `json:"pass"`
}

// Coordinator runs the merge check and the auto-merge eligibility check.
type Coordinator interface {
	MergeCheck(ctx context.Context, projectID string, req MergeCheckRequest) (MergeCheckResult, error)
	AutomergeCheck(ctx context.Context, projectID string, req MergeCheckRequest) (AutomergeResult, error)
}

// CoordinatorClient is the coordinator over HTTP. It authenticates with an
// integration token that has checks:read.
type CoordinatorClient struct {
	base  *url.URL
	token Secret
	http  *http.Client
	// RetryDelays are the waits before each retry of an unavailable
	// coordinator. Set it before the first call.
	RetryDelays []time.Duration
}

// NewCoordinatorClient returns a client for the coordinator at base.
func NewCoordinatorClient(base *url.URL, token Secret) *CoordinatorClient {
	return &CoordinatorClient{
		base:        base,
		token:       token,
		http:        newHTTPClient(coordinatorTimeout),
		RetryDelays: []time.Duration{time.Second, 3 * time.Second},
	}
}

// MergeCheck implements Coordinator. It retries only when the coordinator
// is unavailable.
func (c *CoordinatorClient) MergeCheck(ctx context.Context, projectID string, req MergeCheckRequest) (MergeCheckResult, error) {
	if req.Files == nil {
		req.Files = []string{}
	}
	var res MergeCheckResult
	if err := c.post(ctx, c.base.JoinPath("v1", "projects", projectID, "merge-check"), req, &res); err != nil {
		return MergeCheckResult{}, err
	}
	if res.Conclusion != Success && res.Conclusion != Failure {
		return MergeCheckResult{}, fmt.Errorf("%w: conclusion is not success or failure", ErrCoordinatorBadResponse)
	}
	return res, nil
}

// AutomergeCheck implements Coordinator. It takes the merge check's request
// and retries only when the coordinator is unavailable.
func (c *CoordinatorClient) AutomergeCheck(ctx context.Context, projectID string, req MergeCheckRequest) (AutomergeResult, error) {
	if req.Files == nil {
		req.Files = []string{}
	}
	var res AutomergeResult
	if err := c.post(ctx, c.base.JoinPath("v1", "projects", projectID, "automerge-check"), req, &res); err != nil {
		return AutomergeResult{}, err
	}
	if res.Conclusion != Success && res.Conclusion != Failure {
		return AutomergeResult{}, fmt.Errorf("%w: conclusion is not success or failure", ErrCoordinatorBadResponse)
	}
	// A pass that names a failed rule is not a pass.
	if res.Conclusion == Success && (len(res.Reasons) > 0 || res.ReasonsOmitted > 0) {
		return AutomergeResult{}, fmt.Errorf("%w: a passing verdict lists reasons", ErrCoordinatorBadResponse)
	}
	return res, nil
}

// post sends in as JSON and decodes a 200 reply into out, retrying only
// while the coordinator is unavailable.
func (c *CoordinatorClient) post(ctx context.Context, u *url.URL, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	for attempt := 0; ; attempt++ {
		err := c.postOnce(ctx, u, body, out)
		if !errors.Is(err, ErrCoordinatorUnavailable) || attempt >= len(c.RetryDelays) {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w: %w", ErrCoordinatorUnavailable, ctx.Err())
		case <-time.After(c.RetryDelays[attempt]):
		}
	}
}

func (c *CoordinatorClient) postOnce(ctx context.Context, u *url.URL, body []byte, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token.Reveal())
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)
	resp, err := c.http.Do(req)
	if err != nil {
		// The error names the URL, which holds no secret.
		return fmt.Errorf("%w: %w", ErrCoordinatorUnavailable, err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusOK:
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxCoordinatorErrors))
		return fmt.Errorf("%w: status %d", ErrCoordinatorUnavailable, resp.StatusCode)
	default:
		var e struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, maxCoordinatorErrors)).Decode(&e)
		return &RefusedError{Status: resp.StatusCode, Code: cleanLine(e.Error.Code, 64), Message: cleanLine(e.Error.Message, 512)}
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxCoordinatorReply)).Decode(out); err != nil {
		return fmt.Errorf("%w: %w", ErrCoordinatorBadResponse, err)
	}
	return nil
}

// RefusedError is a 4xx answer from the coordinator. It matches
// ErrCoordinatorRefused.
type RefusedError struct {
	Status  int
	Code    string
	Message string
}

func (e *RefusedError) Error() string {
	return fmt.Sprintf("%s: status %d: %s: %s", ErrCoordinatorRefused, e.Status, e.Code, e.Message)
}

// Is makes errors.Is(err, ErrCoordinatorRefused) hold.
func (e *RefusedError) Is(target error) bool { return target == ErrCoordinatorRefused }
