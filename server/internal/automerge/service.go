// SPDX-License-Identifier: Apache-2.0

package automerge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/audit"
	"zentri.dev/zentri/server/internal/auth"
	"zentri.dev/zentri/server/internal/clock"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/mergecheck"
	"zentri.dev/zentri/server/internal/projects"
	"zentri.dev/zentri/server/internal/report"
	"zentri.dev/zentri/server/internal/sessions"
	"zentri.dev/zentri/server/internal/store"
)

// Sessions loads a session by ID.
type Sessions interface {
	Get(ctx context.Context, id uuid.UUID) (sessions.Session, error)
}

// Service serves ADR-0022.
type Service struct {
	db       store.DB
	clock    clock.Clock
	merge    *mergecheck.Service
	report   *report.Service
	sessions Sessions
}

// NewService returns an eligibility service.
func NewService(db store.DB, c clock.Clock, merge *mergecheck.Service, rep *report.Service, ss Sessions) *Service {
	return &Service{db: db, clock: c, merge: merge, report: rep, sessions: ss}
}

// Settings are a project's eligibility settings.
type Settings struct {
	Enabled bool     `json:"enabled"`
	Budgets []Budget `json:"budgets"`
	// UpdatedAt and UpdatedBy are null until a lead first sets them.
	UpdatedAt *time.Time `json:"updated_at"`
	UpdatedBy *string    `json:"updated_by"`
}

// SettingsUpdate changes the fields it sets and keeps the rest.
type SettingsUpdate struct {
	Enabled *bool     `json:"enabled"`
	Budgets *[]Budget `json:"budgets"`
}

// Settings returns a project's settings. A project no lead configured is
// off, with no budgets.
func (s *Service) Settings(ctx context.Context, projectID uuid.UUID) (Settings, error) {
	return settings(ctx, s.db, projectID)
}

func settings(ctx context.Context, q store.Querier, projectID uuid.UUID) (Settings, error) {
	var out Settings
	var raw []byte
	var at time.Time
	var by string
	err := q.QueryRow(ctx, `
		SELECT a.enabled, a.budgets, a.updated_at, u.handle
		FROM automerge_settings a JOIN users u ON u.id = a.updated_by
		WHERE a.project_id = $1`, projectID).Scan(&out.Enabled, &raw, &at, &by)
	if errors.Is(err, pgx.ErrNoRows) {
		return Settings{Budgets: []Budget{}}, nil
	}
	if err != nil {
		return Settings{}, fmt.Errorf("automerge: settings: %w", err)
	}
	if err := json.Unmarshal(raw, &out.Budgets); err != nil {
		return Settings{}, fmt.Errorf("automerge: budgets: %w", err)
	}
	if out.Budgets == nil {
		out.Budgets = []Budget{}
	}
	out.UpdatedAt, out.UpdatedBy = &at, &by
	return out, nil
}

// UpdateSettings applies in as caller, a lead, and audits the change.
func (s *Service) UpdateSettings(ctx context.Context, caller auth.Principal, p projects.Project, in SettingsUpdate) (Settings, error) {
	if in.Enabled == nil && in.Budgets == nil {
		return Settings{}, apperr.Invalid("set enabled or budgets")
	}
	if in.Budgets != nil {
		if err := ValidateBudgets(*in.Budgets); err != nil {
			return Settings{}, apperr.Invalid(err.Error())
		}
	}
	now := s.clock.Now()
	var out Settings
	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		// Serialize updates of one project, so two leads' changes apply
		// one after the other.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('automerge:' || $1::text, 0))`, p.ID); err != nil {
			return fmt.Errorf("automerge: lock: %w", err)
		}
		cur, err := settings(ctx, tx, p.ID)
		if err != nil {
			return err
		}
		if in.Enabled != nil {
			cur.Enabled = *in.Enabled
		}
		if in.Budgets != nil {
			cur.Budgets = *in.Budgets
		}
		raw, err := json.Marshal(cur.Budgets)
		if err != nil {
			return fmt.Errorf("automerge: budgets: %w", err)
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO automerge_settings (project_id, enabled, budgets, updated_by, updated_at)
			VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (project_id) DO UPDATE
			SET enabled = excluded.enabled, budgets = excluded.budgets,
			    updated_by = excluded.updated_by, updated_at = excluded.updated_at`,
			p.ID, cur.Enabled, raw, caller.UserID, now); err != nil {
			return fmt.Errorf("automerge: save: %w", err)
		}
		metrics := make([]string, 0, len(cur.Budgets))
		for _, b := range cur.Budgets {
			metrics = append(metrics, b.Metric)
		}
		var l audit.Log
		l.Add(audit.Entry{At: now, Actor: caller.Actor(), Action: "automerge.update", ProjectID: &p.ID,
			TargetKind: "project", TargetID: p.ID.String(),
			Detail: map[string]any{"enabled": cur.Enabled, "budget_metrics": metrics}})
		if err := l.Flush(ctx, tx); err != nil {
			return err
		}
		out, err = settings(ctx, tx, p.ID)
		return err
	})
	if err != nil {
		return Settings{}, err
	}
	return out, nil
}

// ReportInput is what CI reports for one commit.
type ReportInput struct {
	HeadSHA string   `json:"head_sha"`
	Metrics []Metric `json:"metrics"`
}

// ReportResult says how many values were stored.
type ReportResult struct {
	Accepted int `json:"accepted"`
}

var errTooManyResults = apperr.TooMany("budget_results_full",
	fmt.Sprintf("this commit already has %d reported values", MaxResultsPerCommit))

// Report stores CI's values for a commit. Every value is kept, so a later,
// better value cannot replace a worse one.
func (s *Service) Report(ctx context.Context, caller auth.Principal, p projects.Project, in ReportInput) (ReportResult, error) {
	if err := mergecheck.CheckSHA(in.HeadSHA); err != nil {
		return ReportResult{}, apperr.Invalid("head_sha: " + err.Error())
	}
	if err := ValidateMetrics(in.Metrics); err != nil {
		return ReportResult{}, apperr.Invalid(err.Error())
	}
	now := s.clock.Now()
	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('budget:' || $1::text || ':' || $2, 0))`, p.ID, in.HeadSHA); err != nil {
			return fmt.Errorf("automerge: lock: %w", err)
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM budget_results WHERE project_id = $1 AND head_sha = $2`,
			p.ID, in.HeadSHA).Scan(&n); err != nil {
			return fmt.Errorf("automerge: count: %w", err)
		}
		if n+len(in.Metrics) > MaxResultsPerCommit {
			return errTooManyResults
		}
		names := make([]string, 0, len(in.Metrics))
		for _, m := range in.Metrics {
			if _, err := tx.Exec(ctx, `
				INSERT INTO budget_results (id, project_id, head_sha, metric, value, token_id, created_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7)`,
				store.NewID(), p.ID, in.HeadSHA, m.Name, m.Value, caller.TokenID, now); err != nil {
				return fmt.Errorf("automerge: insert: %w", err)
			}
			names = append(names, m.Name)
		}
		// Values are left out: the audit detail refuses large floats, and
		// the rows themselves are kept.
		var l audit.Log
		l.Add(audit.Entry{At: now, Actor: caller.Actor(), Action: "budget.report", ProjectID: &p.ID,
			TargetKind: "commit", TargetID: in.HeadSHA, Detail: map[string]any{"metrics": names}})
		return l.Flush(ctx, tx)
	})
	if err != nil {
		return ReportResult{}, err
	}
	return ReportResult{Accepted: len(in.Metrics)}, nil
}

// Check decides a pull request and audits the verdict. It runs whether or
// not the project turned the check on, so a team can watch what it would
// say before relying on it. Off, it always fails.
func (s *Service) Check(ctx context.Context, caller auth.Principal, p projects.Project, req mergecheck.Request) (Verdict, error) {
	mv, err := s.merge.Run(ctx, p, req)
	if err != nil {
		return Verdict{}, err
	}
	set, err := s.Settings(ctx, p.ID)
	if err != nil {
		return Verdict{}, err
	}
	f := Facts{Enabled: set.Enabled, Budgets: set.Budgets, MergeCheck: mv, Files: req.Files}
	if mv.SessionID != nil {
		if f.Session, err = s.session(ctx, p, *mv.SessionID); err != nil {
			return Verdict{}, err
		}
	}
	if f.Results, err = s.results(ctx, p.ID, req.HeadSHA); err != nil {
		return Verdict{}, err
	}
	v := Decide(f)
	err = store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		detail := map[string]any{
			"conclusion": string(v.Conclusion), "rules": v.Rules(), "head_sha": req.HeadSHA,
			"pull_request": req.PullRequest, "merge_check": string(mv.Conclusion), "enabled": set.Enabled,
		}
		if v.SessionID != nil {
			detail["session_id"] = v.SessionID.String()
		}
		var l audit.Log
		l.Add(audit.Entry{At: s.clock.Now(), Actor: caller.Actor(), Action: "automerge.check", ProjectID: &p.ID,
			TargetKind: "pull_request", TargetID: fmt.Sprint(req.PullRequest), Detail: detail})
		return l.Flush(ctx, tx)
	})
	if err != nil {
		return Verdict{}, err
	}
	return v, nil
}

// session reads the branch's session through its pull request report.
func (s *Service) session(ctx context.Context, p projects.Project, id uuid.UUID) (*Session, error) {
	sess, err := s.sessions.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if sess.ProjectID != p.ID {
		return nil, apperr.NotFound("session")
	}
	r, err := s.report.Session(ctx, sess)
	if err != nil {
		return nil, err
	}
	out := &Session{ID: sess.ID, Risk: r.Risk, Overlaps: len(r.Overlaps), Attention: len(r.Attention)}
	for _, d := range r.Decisions {
		if d.Risk == domain.RiskHigh {
			out.HighDecisions++
		}
	}
	return out, nil
}

func (s *Service) results(ctx context.Context, projectID uuid.UUID, sha string) ([]Metric, error) {
	rows, err := s.db.Query(ctx, `
		SELECT metric, value FROM budget_results
		WHERE project_id = $1 AND head_sha = $2
		ORDER BY created_at, id`, projectID, sha)
	if err != nil {
		return nil, fmt.Errorf("automerge: results: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Metric, error) {
		var m Metric
		return m, r.Scan(&m.Name, &m.Value)
	})
	if err != nil {
		return nil, fmt.Errorf("automerge: results: %w", err)
	}
	return out, nil
}
