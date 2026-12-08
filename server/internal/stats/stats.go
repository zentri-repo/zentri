// SPDX-License-Identifier: Apache-2.0

// Package stats computes a project's value metrics from rows that already
// exist (ADR-0009, section 12). Every count covers events in the window
// (Since, Until], which ends now. docs/architecture/schema.md defines each
// metric.
package stats

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/clock"
	"zentri.dev/zentri/server/internal/store"
)

// Window limits, in days.
const (
	DefaultDays = 30
	MaxDays     = 365
)

// TimeToAnswer is how long people took to answer, in seconds. The median
// and p90 are absent when no one answered in the window.
type TimeToAnswer struct {
	Count         int      `json:"count"`
	MedianSeconds *float64 `json:"median_seconds,omitempty"`
	P90Seconds    *float64 `json:"p90_seconds,omitempty"`
}

// Questions counts the questions asked in the window by their status now.
type Questions struct {
	Open     int `json:"open"`
	Answered int `json:"answered"`
	Expired  int `json:"expired"`
}

// Decisions counts decisions in the window. Pending are proposed in the
// window and still waiting. Approved and Rejected are reviews given in the
// window. AutoAccepted are low-risk decisions proposed in the window, which
// were accepted when proposed.
type Decisions struct {
	Pending      int `json:"pending"`
	Approved     int `json:"approved"`
	Rejected     int `json:"rejected"`
	AutoAccepted int `json:"auto_accepted"`
}

// Routing counts the sessions the model router routed in the window
// (ADR-0011). Cheap and Frontier got that tier's model. Skipped got none,
// for a subscription, an agent with no models, or no prompt to read.
type Routing struct {
	Cheap    int `json:"cheap"`
	Frontier int `json:"frontier"`
	Skipped  int `json:"skipped"`
}

// SkillStats counts the sessions created in the window that ran one skill
// version (ADR-0023). Version is "unknown" for sessions that recorded
// none. RepeatQuestions are those sessions' questions answered by reuse,
// and RefusedClaims their requester-side claim_conflict notices, summed by
// count.
type SkillStats struct {
	Version         string `json:"version"`
	Sessions        int    `json:"sessions"`
	RepeatQuestions int    `json:"repeat_questions"`
	RefusedClaims   int    `json:"refused_claims"`
}

// UnknownSkills is the Version of sessions with no recorded skill version.
const UnknownSkills = "unknown"

// Stats is a project's value metrics over Days days.
type Stats struct {
	ProjectID           uuid.UUID    `json:"project_id"`
	Days                int          `json:"days"`
	Since               time.Time    `json:"since"`
	Until               time.Time    `json:"until"`
	DuplicatesPrevented int          `json:"duplicates_prevented"`
	ConflictsAvoided    int          `json:"conflicts_avoided"`
	AnswersReused       int          `json:"answers_reused"`
	TimeToAnswer        TimeToAnswer `json:"time_to_answer"`
	Questions           Questions    `json:"questions"`
	Decisions           Decisions    `json:"decisions"`
	Routing             Routing      `json:"routing"`
	// RetrosOpened counts the retro intents registered in the window
	// (ADR-0023, E2).
	RetrosOpened int `json:"retros_opened"`
	// Skills holds one row per skill version, most sessions first, then
	// by version. It is empty, never null, when no session started.
	Skills []SkillStats `json:"skills"`
	// Factory holds the runner metrics (ADR-0025).
	Factory Factory `json:"factory"`
}

// Dist is a duration distribution in seconds. P50 and P90 are absent when
// Count is zero.
type Dist struct {
	Count      int      `json:"count"`
	P50Seconds *float64 `json:"p50_seconds,omitempty"`
	P90Seconds *float64 `json:"p90_seconds,omitempty"`
}

// RunOutcomes counts runs by how they ended. Lost runs were ended by the
// coordinator for silence or the deadline. Running have not ended. Unknown
// ended before outcomes were kept and left no run.finish audit entry.
type RunOutcomes struct {
	Done       int `json:"done"`
	NeedsHuman int `json:"needs_human"`
	Failed     int `json:"failed"`
	Lost       int `json:"lost"`
	Running    int `json:"running"`
	Unknown    int `json:"unknown"`
}

// ProviderKinds counts runs by the kind of model credential they ran on.
type ProviderKinds struct {
	User    int `json:"user"`
	Service int `json:"service"`
}

// Runs counts the runner sessions started in the window. Requests is the
// number of intents they ran for, and MaxPerRequest the most runs one of
// those intents had in the window.
type Runs struct {
	Total         int           `json:"total"`
	Requests      int           `json:"requests"`
	MaxPerRequest int           `json:"max_per_request"`
	Outcomes      RunOutcomes   `json:"outcomes"`
	ProviderKinds ProviderKinds `json:"provider_kinds"`
}

// PullRequests counts the run pull requests queued in the window by their
// status now.
type PullRequests struct {
	Pending int `json:"pending"`
	Opened  int `json:"opened"`
	Dead    int `json:"dead"`
}

// LeadTime measures a run's request. RequestToPR covers pull requests the
// App opened in the window. PRToMerge and RequestToMerge cover those merged
// in the window, and are absent until the App has reported any event for
// the project.
type LeadTime struct {
	RequestToPR    Dist  `json:"request_to_pr"`
	PRToMerge      *Dist `json:"pr_to_merge"`
	RequestToMerge *Dist `json:"request_to_merge"`
}

// Merges counts run pull requests merged in the window by who merged them,
// and those closed unmerged in the window. Auto means GitHub auto-merge
// was on at the merge; Human means a person merged by hand; Other means a
// bot or an unknown account merged.
type Merges struct {
	Auto           int `json:"auto"`
	Human          int `json:"human"`
	Other          int `json:"other"`
	ClosedUnmerged int `json:"closed_unmerged"`
}

// HumanReview covers run pull requests merged in the window. ReadyToApproval
// is the wall-clock time from ready for review to the last human approval
// before the merge, for those that had one: elapsed time, not effort.
// Reviews counts human reviews submitted in the window.
type HumanReview struct {
	MergedWithApproval    int  `json:"merged_with_approval"`
	MergedWithoutApproval int  `json:"merged_without_approval"`
	Reviews               int  `json:"reviews"`
	ReadyToApproval       Dist `json:"ready_to_approval"`
}

// Factory holds the runner metrics. Merges is absent until the App has
// reported a pull request event for the project, and HumanReview until it
// has reported a review: no data is not zero.
type Factory struct {
	Runs         Runs         `json:"runs"`
	PullRequests PullRequests `json:"pull_requests"`
	LeadTime     LeadTime     `json:"lead_time"`
	Merges       *Merges      `json:"merges"`
	HumanReview  *HumanReview `json:"human_review"`
}

// Service computes stats.
type Service struct {
	db    store.DB
	clock clock.Clock
}

// NewService returns a stats service.
func NewService(db store.DB, c clock.Clock) *Service {
	return &Service{db: db, clock: c}
}

// Project computes projectID's stats over the last days days. Zero days
// means DefaultDays.
func (s *Service) Project(ctx context.Context, projectID uuid.UUID, days int) (Stats, error) {
	if days == 0 {
		days = DefaultDays
	}
	if days < 1 || days > MaxDays {
		return Stats{}, apperr.Invalid(fmt.Sprintf("days must be 1 to %d", MaxDays))
	}
	until := s.clock.Now()
	st := Stats{ProjectID: projectID, Days: days, Since: until.Add(-time.Duration(days) * 24 * time.Hour), Until: until}
	var skills, factory []byte
	// One snapshot, so the counts agree with each other.
	err := s.db.QueryRow(ctx, `
		WITH w AS (SELECT $2::timestamptz AS since, $3::timestamptz AS until)
		SELECT
		  (SELECT count(*) FROM intents i, w
		   WHERE i.project_id = $1 AND i.created_at > w.since AND i.created_at <= w.until
		     AND i.class IN ('active_duplicate', 'already_done')
		     AND i.resolution IN ('merge', 'queue', 'join_as_watcher', 'escalate')),
		  (SELECT coalesce(sum(n.count), 0) FROM notices n JOIN sessions s ON s.id = n.session_id, w
		   WHERE s.project_id = $1 AND n.kind = 'claim_conflict' AND n.payload->>'role' = 'requester'
		     AND n.created_at > w.since AND n.created_at <= w.until),
		  (SELECT count(*) FROM answers a JOIN questions q ON q.id = a.question_id, w
		   WHERE q.project_id = $1 AND a.source = 'reuse' AND a.created_at > w.since AND a.created_at <= w.until),
		  t.n, t.median, t.p90,
		  (SELECT count(*) FILTER (WHERE q.status = 'open') FROM questions q, w
		   WHERE q.project_id = $1 AND q.created_at > w.since AND q.created_at <= w.until),
		  (SELECT count(*) FILTER (WHERE q.status = 'answered') FROM questions q, w
		   WHERE q.project_id = $1 AND q.created_at > w.since AND q.created_at <= w.until),
		  (SELECT count(*) FILTER (WHERE q.status = 'expired') FROM questions q, w
		   WHERE q.project_id = $1 AND q.created_at > w.since AND q.created_at <= w.until),
		  (SELECT count(*) FROM decisions d, w
		   WHERE d.project_id = $1 AND d.status = 'proposed' AND d.created_at > w.since AND d.created_at <= w.until),
		  (SELECT count(*) FILTER (WHERE r.verdict = 'approved') FROM decision_reviews r JOIN decisions d ON d.id = r.decision_id, w
		   WHERE d.project_id = $1 AND r.created_at > w.since AND r.created_at <= w.until),
		  (SELECT count(*) FILTER (WHERE r.verdict = 'rejected') FROM decision_reviews r JOIN decisions d ON d.id = r.decision_id, w
		   WHERE d.project_id = $1 AND r.created_at > w.since AND r.created_at <= w.until),
		  (SELECT count(*) FROM decisions d, w
		   WHERE d.project_id = $1 AND d.risk = 'low' AND d.created_at > w.since AND d.created_at <= w.until),
		  (SELECT count(*) FROM session_routes r, w
		   WHERE r.project_id = $1 AND r.skipped IS NULL AND r.tier = 'cheap' AND r.created_at > w.since AND r.created_at <= w.until),
		  (SELECT count(*) FROM session_routes r, w
		   WHERE r.project_id = $1 AND r.skipped IS NULL AND r.tier = 'frontier' AND r.created_at > w.since AND r.created_at <= w.until),
		  (SELECT count(*) FROM session_routes r, w
		   WHERE r.project_id = $1 AND r.skipped IS NOT NULL AND r.created_at > w.since AND r.created_at <= w.until),
		  (SELECT count(*) FROM intents i, w
		   WHERE i.project_id = $1 AND i.retro_of_session_id IS NOT NULL AND i.created_at > w.since AND i.created_at <= w.until),
		  (SELECT coalesce(json_agg(json_build_object('version', g.version, 'sessions', g.sessions,
		            'repeat_questions', g.repeat_questions, 'refused_claims', g.refused_claims)
		          ORDER BY g.sessions DESC, g.version), '[]'::json)
		   FROM (SELECT coalesce(s.skills_version, '`+UnknownSkills+`') AS version, count(*) AS sessions,
		                sum((SELECT count(*) FROM answers a JOIN questions q ON q.id = a.question_id
		                     WHERE q.session_id = s.id AND a.source = 'reuse'))::bigint AS repeat_questions,
		                sum((SELECT coalesce(sum(n.count), 0) FROM notices n
		                     WHERE n.session_id = s.id AND n.kind = 'claim_conflict' AND n.payload->>'role' = 'requester'))::bigint AS refused_claims
		         FROM sessions s, w
		         WHERE s.project_id = $1 AND s.created_at > w.since AND s.created_at <= w.until
		         GROUP BY 1) g),
		  (`+factorySQL+`)
		FROM (
		  SELECT count(*) AS n,
		         percentile_cont(0.5) WITHIN GROUP (ORDER BY secs) AS median,
		         percentile_cont(0.9) WITHIN GROUP (ORDER BY secs) AS p90
		  FROM (SELECT extract(epoch FROM a.created_at - q.created_at)::float8 AS secs
		        FROM answers a JOIN questions q ON q.id = a.question_id, w
		        WHERE q.project_id = $1 AND a.source = 'human' AND a.created_at > w.since AND a.created_at <= w.until) x
		) t`, projectID, st.Since, st.Until).Scan(
		&st.DuplicatesPrevented, &st.ConflictsAvoided, &st.AnswersReused,
		&st.TimeToAnswer.Count, &st.TimeToAnswer.MedianSeconds, &st.TimeToAnswer.P90Seconds,
		&st.Questions.Open, &st.Questions.Answered, &st.Questions.Expired,
		&st.Decisions.Pending, &st.Decisions.Approved, &st.Decisions.Rejected, &st.Decisions.AutoAccepted,
		&st.Routing.Cheap, &st.Routing.Frontier, &st.Routing.Skipped, &st.RetrosOpened, &skills, &factory)
	if err != nil {
		return Stats{}, fmt.Errorf("stats: %w", err)
	}
	st.Skills = []SkillStats{}
	if err := json.Unmarshal(skills, &st.Skills); err != nil {
		return Stats{}, fmt.Errorf("stats: skills: %w", err)
	}
	if err := json.Unmarshal(factory, &st.Factory); err != nil {
		return Stats{}, fmt.Errorf("stats: factory: %w", err)
	}
	return st, nil
}

// factorySQL builds the factory section as one JSON object inside the
// snapshot query. It reads $1 (project) and the w window.
const factorySQL = `
WITH runs AS (
  SELECT s.intent_id, s.provider_kind,
         CASE WHEN s.ended_at IS NULL THEN 'running'
              WHEN s.run_outcome IS NOT NULL THEN s.run_outcome
              WHEN s.status = 'abandoned' THEN 'lost'
              ELSE 'unknown' END AS outcome
  FROM sessions s, w
  WHERE s.project_id = $1 AND s.runner_id IS NOT NULL AND s.created_at > w.since AND s.created_at <= w.until
),
per_request AS (SELECT intent_id, count(*) AS n FROM runs GROUP BY intent_id),
prs AS (
  SELECT r.*, i.created_at AS requested_at
  FROM run_pull_requests r JOIN intents i ON i.id = r.intent_id
  WHERE r.project_id = $1
),
merged AS (
  SELECT p.*,
         (SELECT max(v.submitted_at) FROM run_pr_reviews v
          WHERE v.session_id = p.session_id AND v.state = 'approved' AND v.submitted_at <= p.merged_at) AS approved_at
  FROM prs p, w WHERE p.merged_at > w.since AND p.merged_at <= w.until
),
seen AS (
  SELECT EXISTS (SELECT 1 FROM run_pull_requests WHERE project_id = $1 AND github_at IS NOT NULL) AS prs,
         EXISTS (SELECT 1 FROM run_pr_reviews WHERE project_id = $1) AS reviews
)
SELECT json_build_object(
  'runs', json_build_object(
    'total', (SELECT count(*) FROM runs),
    'requests', (SELECT count(*) FROM per_request),
    'max_per_request', (SELECT coalesce(max(n), 0) FROM per_request),
    'outcomes', (SELECT json_build_object(
      'done', count(*) FILTER (WHERE outcome = 'done'),
      'needs_human', count(*) FILTER (WHERE outcome = 'needs_human'),
      'failed', count(*) FILTER (WHERE outcome = 'failed'),
      'lost', count(*) FILTER (WHERE outcome = 'lost'),
      'running', count(*) FILTER (WHERE outcome = 'running'),
      'unknown', count(*) FILTER (WHERE outcome = 'unknown')) FROM runs),
    'provider_kinds', (SELECT json_build_object(
      'user', count(*) FILTER (WHERE provider_kind = 'user'),
      'service', count(*) FILTER (WHERE provider_kind = 'service')) FROM runs)),
  'pull_requests', (SELECT json_build_object(
    'pending', count(*) FILTER (WHERE p.status = 'pending'),
    'opened', count(*) FILTER (WHERE p.status = 'opened'),
    'dead', count(*) FILTER (WHERE p.status = 'dead'))
    FROM prs p, w WHERE p.created_at > w.since AND p.created_at <= w.until),
  'lead_time', json_build_object(
    'request_to_pr', (SELECT ` + distSQL + ` FROM (SELECT extract(epoch FROM p.opened_at - p.requested_at)::float8 AS secs
      FROM prs p, w WHERE p.opened_at > w.since AND p.opened_at <= w.until) x),
    'pr_to_merge', CASE WHEN (SELECT prs FROM seen) THEN (SELECT ` + distSQL + ` FROM (
      SELECT extract(epoch FROM m.merged_at - m.opened_at)::float8 AS secs FROM merged m WHERE m.opened_at IS NOT NULL) x) END,
    'request_to_merge', CASE WHEN (SELECT prs FROM seen) THEN (SELECT ` + distSQL + ` FROM (
      SELECT extract(epoch FROM m.merged_at - m.requested_at)::float8 AS secs FROM merged m) x) END),
  'merges', CASE WHEN (SELECT prs FROM seen) THEN json_build_object(
    'auto', (SELECT count(*) FROM merged WHERE merge_kind = 'auto'),
    'human', (SELECT count(*) FROM merged WHERE merge_kind = 'human'),
    'other', (SELECT count(*) FROM merged WHERE merge_kind = 'other'),
    'closed_unmerged', (SELECT count(*) FROM prs p, w
      WHERE p.merged_at IS NULL AND p.closed_at > w.since AND p.closed_at <= w.until)) END,
  'human_review', CASE WHEN (SELECT reviews FROM seen) THEN json_build_object(
    'merged_with_approval', (SELECT count(*) FROM merged WHERE approved_at IS NOT NULL),
    'merged_without_approval', (SELECT count(*) FROM merged WHERE approved_at IS NULL),
    'reviews', (SELECT count(*) FROM run_pr_reviews v, w
      WHERE v.project_id = $1 AND v.submitted_at > w.since AND v.submitted_at <= w.until),
    'ready_to_approval', (SELECT ` + distSQL + ` FROM (
      SELECT extract(epoch FROM m.approved_at - m.ready_at)::float8 AS secs FROM merged m
      WHERE m.approved_at IS NOT NULL AND m.ready_at IS NOT NULL AND m.ready_at <= m.approved_at) x)) END)`

// distSQL turns the secs column of x into a Dist.
const distSQL = `json_strip_nulls(json_build_object('count', count(*),
  'p50_seconds', percentile_cont(0.5) WITHIN GROUP (ORDER BY secs),
  'p90_seconds', percentile_cont(0.9) WITHIN GROUP (ORDER BY secs)))`
