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
	var skills []byte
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
		         GROUP BY 1) g)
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
		&st.Routing.Cheap, &st.Routing.Frontier, &st.Routing.Skipped, &st.RetrosOpened, &skills)
	if err != nil {
		return Stats{}, fmt.Errorf("stats: %w", err)
	}
	st.Skills = []SkillStats{}
	if err := json.Unmarshal(skills, &st.Skills); err != nil {
		return Stats{}, fmt.Errorf("stats: skills: %w", err)
	}
	return st, nil
}
