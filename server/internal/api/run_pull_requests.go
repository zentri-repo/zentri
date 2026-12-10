// SPDX-License-Identifier: Apache-2.0

package api

import (
	"net/http"
	"strings"

	"zentri.dev/zentri/server/internal/auth"
	"zentri.dev/zentri/server/internal/oneline"
	"zentri.dev/zentri/server/internal/report"
	"zentri.dev/zentri/server/internal/runners"
	"zentri.dev/zentri/server/internal/secretscan"
)

// The GitHub App opens the pull request of each runner run that pushed a
// branch (ADR-0019, D3). It leases pending rows with a runs:pr integration
// token and acks each one; the coordinator makes no outbound call.

// maxPRTitle bounds a pull request title, in runes, as zt done --pr does.
const maxPRTitle = 120

type runPRLeaseRequest struct {
	Max          int `json:"max"`
	LeaseSeconds int `json:"lease_seconds"`
}

// runPR is a leased row with what the App puts on GitHub.
type runPR struct {
	runners.PullRequest
	Title string `json:"title"`
	// Body is the session's report (ADR-0020), already escaped for GitHub.
	Body string `json:"body"`
	// Draft is set when the run needs a person, or when the report lists
	// something to settle before merging (ADR-0019, section 5.3).
	Draft bool `json:"draft"`
}

type runPRLeaseResponse struct {
	PullRequests []runPR `json:"pull_requests"`
}

func leaseRunPullRequests(c *call) (int, any, error) {
	if _, err := c.authorize(c.orgResource()); err != nil {
		return 0, nil, err
	}
	var in runPRLeaseRequest
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	leased, err := c.s.d.Runners.LeasePullRequests(c.r.Context(), c.p.OrgID, in.Max, in.LeaseSeconds)
	if err != nil {
		return 0, nil, err
	}
	out := runPRLeaseResponse{PullRequests: make([]runPR, 0, len(leased))}
	for _, l := range leased {
		// A failure here leaves the row leased; it comes back when the
		// lease runs out.
		if l.RetroOfSessionID != nil {
			counts, err := c.s.d.Runners.RetroSignals(c.r.Context(), *l.RetroOfSessionID)
			if err != nil {
				return 0, nil, err
			}
			out.PullRequests = append(out.PullRequests, retroPR(l, counts))
			continue
		}
		s, err := c.s.d.Sessions.Get(c.r.Context(), l.SessionID)
		if err != nil {
			return 0, nil, err
		}
		rep, err := c.s.d.Report.Session(c.r.Context(), s)
		if err != nil {
			return 0, nil, err
		}
		out.PullRequests = append(out.PullRequests, runPR{
			PullRequest: l,
			Title:       prTitle(rep, l.Branch),
			Body:        rep.Markdown,
			Draft:       l.Outcome == runners.OutcomeNeedsHuman || len(rep.Attention) > 0,
		})
	}
	return http.StatusOK, out, nil
}

// prTitle is the intent's summary, else the first line of the session's
// latest plan summary, on one line and redacted, with the intent's ticket in
// front when the text does not already name it. With neither, it is the
// branch. Summaries stored before the extractor redacted them are redacted
// here too, since the title is public.
func prTitle(rep report.Report, branch string) string {
	var text, ticket string
	if rep.Intent != nil {
		text, ticket = rep.Intent.Summary, rep.Intent.TicketRef
	}
	if strings.TrimSpace(text) == "" && rep.Plan != nil {
		text, _, _ = strings.Cut(strings.TrimSpace(rep.Plan.Summary), "\n")
	}
	text, _ = secretscan.Redact(oneline.Clean(text))
	if text == "" {
		return branch
	}
	if ticket != "" && !strings.Contains(strings.ToUpper(text), strings.ToUpper(ticket)) {
		text = ticket + ": " + text
	}
	return oneline.Truncate(text, maxPRTitle)
}

func ackRunPullRequest(c *call) (int, any, error) {
	id, err := c.pathID("session_id")
	if err != nil {
		return 0, nil, err
	}
	// Another org's row reads as missing, as the Slack ack's does.
	org, err := c.s.d.Runners.PullRequestOrg(c.r.Context(), id)
	if err != nil {
		return 0, nil, err
	}
	if _, err := c.authorize(auth.Resource{OrgID: org}); err != nil {
		return 0, nil, err
	}
	var in runners.PRAck
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	out, err := c.s.d.Runners.AckPullRequest(c.r.Context(), c.p, id, in)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, out, nil
}

// recordRunPullRequestEvent takes the App's report of one pull_request or
// pull_request_review webhook on a run pull request (ADR-0025). Another
// org's project, an unknown branch, or another number reads as missing.
func recordRunPullRequestEvent(c *call) (int, any, error) {
	if _, err := c.authorize(c.orgResource()); err != nil {
		return 0, nil, err
	}
	var in runners.PREvent
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	out, err := c.s.d.Runners.RecordPullRequestEvent(c.r.Context(), c.p, in)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, out, nil
}
