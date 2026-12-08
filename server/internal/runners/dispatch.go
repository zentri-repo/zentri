// SPDX-License-Identifier: Apache-2.0

package runners

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/audit"
	"zentri.dev/zentri/server/internal/auth"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/intents"
	"zentri.dev/zentri/server/internal/notices"
	"zentri.dev/zentri/server/internal/router"
	"zentri.dev/zentri/server/internal/sessions"
	"zentri.dev/zentri/server/internal/store"
)

// Dispatched is an approved dispatch: the provider resolved for it, fixed
// until a runner leases it or it expires.
type Dispatched struct {
	IntentID     uuid.UUID            `json:"intent_id"`
	Dispatch     domain.DispatchState `json:"dispatch"`
	Agent        domain.AgentKind     `json:"agent"`
	ProviderName string               `json:"provider_name"`
	ProviderKind domain.ProviderKind  `json:"provider_kind"`
	// RunnerID is set for a user's own provider, which lives on one runner.
	RunnerID  *uuid.UUID `json:"runner_id"`
	ExpiresAt time.Time  `json:"expires_at"`
}

// Dispatch approves a queued intent for a runner (ADR-0019, section 2). The
// caller has been authorized on in. The provider resolves now: the owner's
// own for agent on a runner of the project, else the project's service
// provider, else no_provider.
func (s *Service) Dispatch(ctx context.Context, caller auth.Principal, in intents.Intent, agent domain.AgentKind) (Dispatched, error) {
	by := caller.UserID
	return s.dispatch(ctx, caller.Actor(), &by, in, agent, nil)
}

// AutoDispatch dispatches a trigger's new intent with no person, when a
// lead listed the trigger and the setting has not expired. It returns false
// with no error when the project does not auto-dispatch this trigger.
func (s *Service) AutoDispatch(ctx context.Context, in intents.Intent, triggerID uuid.UUID) (bool, error) {
	set, err := s.Settings(ctx, in.ProjectID)
	if err != nil {
		return false, err
	}
	ad := set.AutoDispatch
	if ad == nil || !s.clock.Now().Before(ad.ExpiresAt) || !slices.Contains(ad.Triggers, triggerID) {
		return false, nil
	}
	if _, err := s.dispatch(ctx, audit.System, nil, in, ad.Agent, &triggerID); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Service) dispatch(ctx context.Context, actor audit.Actor, by *uuid.UUID, in intents.Intent, agent domain.AgentKind,
	triggerID *uuid.UUID) (Dispatched, error) {
	if agent == "" {
		agent = domain.AgentClaude
	}
	if !agent.Valid() {
		return Dispatched{}, apperr.Invalid(fmt.Sprintf("unknown agent %q", agent))
	}
	// A runner gets the prompt in its lease; without one there is no work.
	if s.intents.Reveal(in).RawPrompt == nil {
		return Dispatched{}, apperr.Conflict("no_prompt", "the coordinator holds no prompt for this intent, so a runner cannot run it")
	}
	var out Dispatched
	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		now := s.clock.Now()
		// The project lock orders dispatches and leases, so the caps hold.
		if _, err := tx.Exec(ctx, `SELECT 1 FROM projects WHERE id = $1 FOR NO KEY UPDATE`, in.ProjectID); err != nil {
			return fmt.Errorf("runners: lock project: %w", err)
		}
		var status, dispatch string
		err := tx.QueryRow(ctx, `SELECT status, dispatch FROM intents WHERE id = $1 FOR NO KEY UPDATE`, in.ID).Scan(&status, &dispatch)
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.NotFound("intent")
		}
		if err != nil {
			return fmt.Errorf("runners: lock intent: %w", err)
		}
		if domain.IntentStatus(status) != domain.IntentQueued {
			return apperr.Conflict("intent_not_queued", fmt.Sprintf("the intent is %s, not queued", status))
		}
		if domain.DispatchState(dispatch) != domain.DispatchNone {
			return apperr.Conflict("already_dispatched", "the intent is already dispatched")
		}
		runs, err := dayRuns(ctx, tx, in.ProjectID, now, "")
		if err != nil {
			return err
		}
		if runs >= RunsPerDay {
			return apperr.Conflict("run_cap", fmt.Sprintf("the project has had %d runs in the last 24 hours, its cap", RunsPerDay))
		}
		d, err := resolve(ctx, tx, in, agent, now)
		if err != nil {
			return err
		}
		d.IntentID, d.Dispatch, d.ExpiresAt = in.ID, domain.DispatchApproved, now.Add(ApprovalTTL)
		if _, err := tx.Exec(ctx, `
			UPDATE intents SET dispatch = 'approved', dispatch_agent = $2, dispatch_provider = $3, dispatch_provider_kind = $4,
			       dispatch_runner_id = $5, dispatched_by = $6, dispatched_at = $7, dispatch_expires_at = $8
			WHERE id = $1`, in.ID, string(agent), d.ProviderName, string(d.ProviderKind), d.RunnerID, by, now, d.ExpiresAt); err != nil {
			return fmt.Errorf("runners: dispatch: %w", err)
		}
		detail := map[string]any{"agent": string(agent), "provider_name": d.ProviderName,
			"provider_kind": string(d.ProviderKind), "auto": triggerID != nil}
		if d.RunnerID != nil {
			detail["runner_id"] = d.RunnerID.String()
		}
		if triggerID != nil {
			detail["trigger_id"] = triggerID.String()
		}
		var l audit.Log
		l.Add(audit.Entry{At: now, Actor: actor, Action: "intent.dispatch", ProjectID: &in.ProjectID,
			TargetKind: "intent", TargetID: in.ID.String(), Detail: detail})
		out = d
		return l.Flush(ctx, tx)
	})
	return out, err
}

// dayRuns counts a project's runs in the 24 hours before now plus its
// approvals not yet leased, optionally of one provider kind.
func dayRuns(ctx context.Context, tx pgx.Tx, projectID uuid.UUID, now time.Time, kind domain.ProviderKind) (int, error) {
	var n int
	err := tx.QueryRow(ctx, `
		SELECT (SELECT count(*) FROM sessions WHERE project_id = $1 AND runner_id IS NOT NULL AND created_at > $2
		          AND ($3 = '' OR provider_kind = $3))
		     + (SELECT count(*) FROM intents WHERE project_id = $1 AND dispatch = 'approved'
		          AND ($3 = '' OR dispatch_provider_kind = $3))`,
		projectID, now.Add(-24*time.Hour), string(kind)).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("runners: count runs: %w", err)
	}
	return n, nil
}

// resolve fixes the provider for a dispatch (ADR-0019, section 3.2).
func resolve(ctx context.Context, tx pgx.Tx, in intents.Intent, agent domain.AgentKind, now time.Time) (Dispatched, error) {
	var runnerID uuid.UUID
	var name string
	err := tx.QueryRow(ctx, `
		SELECT m.runner_id, m.provider_name FROM runner_user_providers m
		JOIN runners r ON r.id = m.runner_id AND r.retired_at IS NULL
		JOIN runner_projects rp ON rp.runner_id = r.id AND rp.project_id = $2
		WHERE m.user_id = $1 AND m.agent = $3 AND $3 = ANY(r.agents) AND m.provider_name = ANY(r.providers)
		ORDER BY r.name LIMIT 1`, in.UserID, in.ProjectID, string(agent)).Scan(&runnerID, &name)
	if err == nil {
		return Dispatched{Agent: agent, ProviderName: name, ProviderKind: domain.ProviderUser, RunnerID: &runnerID}, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return Dispatched{}, fmt.Errorf("runners: user provider: %w", err)
	}
	set, err := settings(ctx, tx, in.ProjectID)
	if err != nil {
		return Dispatched{}, err
	}
	noProvider := apperr.Conflict("no_provider", fmt.Sprintf(
		"no provider for %s: the owner mapped none on a runner of this project, and the project has no service provider for it", agent))
	sp := set.ServiceProvider
	if sp == nil || !now.Before(sp.ExpiresAt) || sp.Providers[agent] == "" {
		return Dispatched{}, noProvider
	}
	name = sp.Providers[agent]
	var served bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM runners r JOIN runner_projects rp ON rp.runner_id = r.id AND rp.project_id = $1
		               WHERE r.retired_at IS NULL AND $2 = ANY(r.agents) AND $3 = ANY(r.providers))`,
		in.ProjectID, string(agent), name).Scan(&served); err != nil {
		return Dispatched{}, fmt.Errorf("runners: service provider: %w", err)
	}
	if !served {
		return Dispatched{}, noProvider
	}
	used, err := dayRuns(ctx, tx, in.ProjectID, now, domain.ProviderService)
	if err != nil {
		return Dispatched{}, err
	}
	if used >= sp.DailyCap {
		return Dispatched{}, apperr.Conflict("service_cap", fmt.Sprintf("the service provider has had %d runs in the last 24 hours, its cap", sp.DailyCap))
	}
	return Dispatched{Agent: agent, ProviderName: name, ProviderKind: domain.ProviderService}, nil
}

// Lease is one dispatched intent handed to a runner, with the session the
// lease created. The session token appears only here.
type Lease struct {
	SessionID    uuid.UUID           `json:"session_id"`
	IntentID     uuid.UUID           `json:"intent_id"`
	ProjectID    uuid.UUID           `json:"project_id"`
	ProjectName  string              `json:"project_name"`
	Token        string              `json:"token"`
	Prompt       string              `json:"prompt"`
	Agent        domain.AgentKind    `json:"agent"`
	ProviderName string              `json:"provider_name"`
	ProviderKind domain.ProviderKind `json:"provider_kind"`
	GitProvider  *string             `json:"git_provider"`
	DeadlineAt   time.Time           `json:"deadline_at"`
	// Route is the router's choice for the run; its auth is always api_key.
	Route *router.Route `json:"route,omitempty"`
	// Retro marks a retro run (ADR-0023, E2). The runner then pushes only
	// a change confined to zentri/skills/ whose skills pass the check.
	Retro bool `json:"retro"`
}

// Lease hands r the oldest dispatched intent it can run, waiting up to wait
// for one. It returns nil when none came. A runner holds one lease call at
// a time.
func (s *Service) Lease(ctx context.Context, r Runner, wait time.Duration) (*Lease, error) {
	if r.RetiredAt != nil {
		return nil, apperr.NotFound("runner")
	}
	wait = min(max(wait, 0), MaxLeaseWait)
	s.mu.Lock()
	if s.leasing[r.ID] {
		s.mu.Unlock()
		return nil, apperr.Conflict("lease_in_progress", "this runner already has a lease call in flight")
	}
	s.leasing[r.ID] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.leasing, r.ID)
		s.mu.Unlock()
	}()
	deadline := time.Now().Add(wait)
	for {
		l, err := s.leaseOnce(ctx, r)
		if err != nil || l != nil {
			return l, err
		}
		left := time.Until(deadline)
		if left <= 0 {
			return nil, nil
		}
		select {
		case <-ctx.Done():
			return nil, nil
		case <-time.After(min(left, s.pollWait)):
		}
	}
}

func (s *Service) leaseOnce(ctx context.Context, r Runner) (*Lease, error) {
	var out *Lease
	var owner uuid.UUID
	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		out = nil
		now := s.clock.Now()
		var agents, providers []string
		err := tx.QueryRow(ctx, `UPDATE runners SET last_seen_at = $2 WHERE id = $1 AND retired_at IS NULL
			RETURNING agents, providers`, r.ID, now).Scan(&agents, &providers)
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.NotFound("runner")
		}
		if err != nil {
			return fmt.Errorf("runners: seen: %w", err)
		}
		var id, projectID uuid.UUID
		var agent, provider, kind string
		var isRetro bool
		err = tx.QueryRow(ctx, `
			SELECT i.id, i.project_id, i.user_id, i.dispatch_agent, i.dispatch_provider, i.dispatch_provider_kind,
			       i.retro_of_session_id IS NOT NULL
			FROM intents i JOIN runner_projects rp ON rp.project_id = i.project_id AND rp.runner_id = $1
			WHERE i.dispatch = 'approved' AND i.dispatch_expires_at > $2
			  AND i.dispatch_agent = ANY($3) AND i.dispatch_provider = ANY($4)
			  AND (i.dispatch_runner_id IS NULL OR i.dispatch_runner_id = $1)
			  AND (SELECT count(*) FROM sessions s WHERE s.project_id = i.project_id AND s.runner_id IS NOT NULL
			         AND s.ended_at IS NULL) < $5
			ORDER BY i.dispatched_at, i.id LIMIT 1
			FOR UPDATE OF i SKIP LOCKED`, r.ID, now, agents, providers, ConcurrentRuns).
			Scan(&id, &projectID, &owner, &agent, &provider, &kind, &isRetro)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("runners: find work: %w", err)
		}
		// Recount under the project lock, which dispatches take too.
		var name string
		var orgID uuid.UUID
		var live int
		if err := tx.QueryRow(ctx, `SELECT name, org_id FROM projects WHERE id = $1 FOR NO KEY UPDATE`, projectID).
			Scan(&name, &orgID); err != nil {
			return fmt.Errorf("runners: lock project: %w", err)
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM sessions WHERE project_id = $1 AND runner_id IS NOT NULL AND ended_at IS NULL`,
			projectID).Scan(&live); err != nil {
			return fmt.Errorf("runners: count live runs: %w", err)
		}
		if live >= ConcurrentRuns {
			return nil
		}
		tag, err := tx.Exec(ctx, `UPDATE intents SET dispatch = 'leased', status = 'active'
			WHERE id = $1 AND dispatch = 'approved' AND status = 'queued'`, id)
		if err != nil {
			return fmt.Errorf("runners: lease: %w", err)
		}
		if tag.RowsAffected() != 1 {
			return nil
		}
		actor := audit.Actor{Kind: domain.ActorRunner, ID: &r.ID}
		var l audit.Log
		created, err := sessions.CreateTx(ctx, tx, &l, actor, now, orgID, owner, projectID, &id)
		if err != nil {
			return err
		}
		deadline := now.Add(RunDeadline)
		if _, err := tx.Exec(ctx, `UPDATE sessions SET runner_id = $2, agent = $3, provider_name = $4, provider_kind = $5,
			deadline_at = $6 WHERE id = $1`, created.Session.ID, r.ID, agent, provider, kind, deadline); err != nil {
			return fmt.Errorf("runners: run session: %w", err)
		}
		l.Add(audit.Entry{At: now, Actor: actor, Action: "intent.lease", ProjectID: &projectID,
			TargetKind: "intent", TargetID: id.String(),
			Detail: map[string]any{"runner_id": r.ID.String(), "session_id": created.Session.ID.String(),
				"agent": agent, "provider_name": provider, "provider_kind": kind}})
		var git *string
		if err := tx.QueryRow(ctx, `SELECT git_provider FROM project_dispatch_settings WHERE project_id = $1`, projectID).
			Scan(&git); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("runners: git provider: %w", err)
		}
		out = &Lease{SessionID: created.Session.ID, IntentID: id, ProjectID: projectID, ProjectName: name,
			Token: created.Token, Agent: domain.AgentKind(agent), ProviderName: provider,
			ProviderKind: domain.ProviderKind(kind), GitProvider: git, DeadlineAt: deadline, Retro: isRetro}
		return l.Flush(ctx, tx)
	})
	if err != nil || out == nil {
		return nil, err
	}
	in, err := s.intents.Get(ctx, out.IntentID)
	if err != nil {
		return nil, err
	}
	if p := s.intents.Reveal(in).RawPrompt; p != nil {
		out.Prompt = *p
	}
	out.Route = s.route(ctx, *out)
	return out, nil
}

// route asks the router for the run's route, always on an API key: a
// subscription never runs on a runner (ADR-0019, section 3.3). A router
// failure leaves the run unrouted rather than failing a committed lease.
func (s *Service) route(ctx context.Context, l Lease) *router.Route {
	if s.router == nil {
		return nil
	}
	req, err := router.Request{Agent: l.Agent, Auth: domain.AuthAPIKey}.Validate()
	if err != nil {
		return nil
	}
	rt, err := s.router.Decide(ctx, l.ProjectID, req, l.Prompt)
	if err == nil {
		err = store.InTx(ctx, s.db, func(tx pgx.Tx) error {
			return router.Record(ctx, tx, l.SessionID, l.ProjectID, s.clock.Now(), rt)
		})
	}
	if err != nil {
		s.log.Warn("runners: route", "session_id", l.SessionID, "error", err)
		return nil
	}
	return &rt
}

// run loads a live session r leased.
func (s *Service) run(ctx context.Context, tx pgx.Tx, r Runner, sessionID uuid.UUID) (uuid.UUID, uuid.UUID, uuid.UUID, error) {
	var intentID, projectID, owner uuid.UUID
	err := tx.QueryRow(ctx, `SELECT intent_id, project_id, user_id FROM sessions
		WHERE id = $1 AND runner_id = $2 AND ended_at IS NULL FOR NO KEY UPDATE`, sessionID, r.ID).Scan(&intentID, &projectID, &owner)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, uuid.Nil, uuid.Nil, apperr.NotFound("run")
	}
	return intentID, projectID, owner, err
}

// Heartbeat says r's run of sessionID is alive. The first one marks the
// intent started and the session running; each renews the session and its
// claims.
func (s *Service) Heartbeat(ctx context.Context, r Runner, sessionID uuid.UUID, activity *string) (sessions.Session, error) {
	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		intentID, _, _, err := s.run(ctx, tx, r, sessionID)
		if err != nil {
			return err
		}
		now := s.clock.Now()
		if _, err := tx.Exec(ctx, `UPDATE intents SET dispatch = 'started' WHERE id = $1 AND dispatch = 'leased'`, intentID); err != nil {
			return fmt.Errorf("runners: start: %w", err)
		}
		var l audit.Log
		if err := sessions.StartRunTx(ctx, tx, &l, audit.Actor{Kind: domain.ActorRunner, ID: &r.ID}, now, sessionID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE runners SET last_seen_at = $2 WHERE id = $1`, r.ID, now); err != nil {
			return fmt.Errorf("runners: seen: %w", err)
		}
		return l.Flush(ctx, tx)
	})
	if err != nil {
		return sessions.Session{}, err
	}
	sess, _, err := s.sessions.Heartbeat(ctx, sessionID, activity)
	return sess, err
}

// Outcome is how a run ended.
type Outcome string

// Outcomes.
const (
	OutcomeDone       Outcome = "done"
	OutcomeFailed     Outcome = "failed"
	OutcomeNeedsHuman Outcome = "needs_human"
)

// FinishInput is what a runner reports when a run ends.
type FinishInput struct {
	Outcome Outcome `json:"outcome"`
	// Branch is the branch the runner pushed: the session's own,
	// zentri/<slug>-<last 8 of the session ID> (T86).
	Branch *string `json:"branch"`
	// SkillsVersion is the skill version of the runner's kit (ADR-0023).
	SkillsVersion *string `json:"skills_version,omitempty"`
}

var branchName = regexp.MustCompile(`^zentri/[a-z0-9-]{1,200}-[0-9a-f]{8}$`)

// sessionBranch reports whether branch is the one a runner made for
// sessionID.
func sessionBranch(branch string, sessionID uuid.UUID) bool {
	id := sessionID.String()
	return branchName.MatchString(branch) && strings.HasSuffix(branch, "-"+id[len(id)-8:])
}

// Finish ends r's run of sessionID. done ends the intent done, failed ends
// it abandoned, and needs_human puts it back in the queue undispatched,
// for a person. The owner gets run_finished. A done or needs_human run with
// a branch queues its pull request for the GitHub App (D3). A done or
// needs_human run of a project with retro on may queue a retro (ADR-0023).
func (s *Service) Finish(ctx context.Context, r Runner, sessionID uuid.UUID, in FinishInput) (sessions.Session, error) {
	var to domain.SessionStatus
	requeue := false
	switch in.Outcome {
	case OutcomeDone:
		to = domain.SessionDone
	case OutcomeFailed:
		to = domain.SessionFailed
	case OutcomeNeedsHuman:
		to, requeue = domain.SessionDone, true
	default:
		return sessions.Session{}, apperr.Invalid("outcome must be done, failed, or needs_human")
	}
	if in.Branch != nil && !sessionBranch(*in.Branch, sessionID) {
		return sessions.Session{}, apperr.Invalid("branch must be the session's own: zentri/<slug>-<last 8 characters of the session ID>")
	}
	if err := sessions.CheckSkillsVersion(in.SkillsVersion); err != nil {
		return sessions.Session{}, err
	}
	var out sessions.Session
	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		intentID, projectID, owner, err := s.run(ctx, tx, r, sessionID)
		if err != nil {
			return err
		}
		now := s.clock.Now()
		actor := audit.Actor{Kind: domain.ActorRunner, ID: &r.ID}
		var l audit.Log
		if out, err = sessions.EndRunTx(ctx, tx, &l, actor, now, sessionID, to, requeue); err != nil {
			return err
		}
		if err := sessions.SetSkillsVersionTx(ctx, tx, sessionID, in.SkillsVersion); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE sessions SET run_outcome = $2 WHERE id = $1`, sessionID, string(in.Outcome)); err != nil {
			return fmt.Errorf("runners: run outcome: %w", err)
		}
		detail := map[string]any{"session_id": sessionID.String(), "outcome": string(in.Outcome)}
		var retroOf *uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT retro_of_session_id FROM intents WHERE id = $1`, intentID).Scan(&retroOf); err != nil {
			return fmt.Errorf("runners: retro of: %w", err)
		}
		if retroOf != nil {
			detail["retro_of_session_id"] = retroOf.String()
		}
		payload := map[string]any{"intent_id": intentID.String(), "session_id": sessionID.String(),
			"project_id": projectID.String(), "outcome": string(in.Outcome)}
		if in.Branch != nil {
			detail["branch"], payload["branch"] = *in.Branch, *in.Branch
		}
		l.Add(audit.Entry{At: now, Actor: actor, Action: "run.finish", ProjectID: &projectID,
			TargetKind: "intent", TargetID: intentID.String(), Detail: detail})
		if err := notices.InsertUser(ctx, tx, now, owner, domain.NoticeRunFinished, payload); err != nil {
			return err
		}
		if in.Branch != nil && in.Outcome != OutcomeFailed {
			if err := queuePullRequest(ctx, tx, now, sessionID, intentID, projectID, *in.Branch, in.Outcome); err != nil {
				return err
			}
		}
		if in.Outcome != OutcomeFailed {
			if _, err := queueRetro(ctx, tx, &l, actor, now, sessionID, intentID, projectID, in.Outcome); err != nil {
				return err
			}
		}
		return l.Flush(ctx, tx)
	})
	return out, err
}

// expireBatch bounds how many approvals one sweep expires.
const expireBatch = 500

// SweepOnce returns approvals no runner leased within ApprovalTTL to the
// queue, undispatched, and tells each owner (ADR-0019, section 2.4).
func (s *Service) SweepOnce(ctx context.Context) (int, error) {
	n := 0
	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		n = 0
		now := s.clock.Now()
		rows, err := tx.Query(ctx, `
			UPDATE intents SET dispatch = 'none', dispatch_agent = NULL, dispatch_provider = NULL,
			       dispatch_provider_kind = NULL, dispatch_runner_id = NULL, dispatched_by = NULL,
			       dispatched_at = NULL, dispatch_expires_at = NULL
			WHERE id IN (SELECT id FROM intents WHERE dispatch = 'approved' AND dispatch_expires_at <= $1
			             ORDER BY dispatch_expires_at LIMIT $2 FOR UPDATE SKIP LOCKED)
			RETURNING id, project_id, user_id`, now, expireBatch)
		if err != nil {
			return fmt.Errorf("runners: expire: %w", err)
		}
		type expired struct{ id, project, owner uuid.UUID }
		list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (expired, error) {
			var e expired
			return e, row.Scan(&e.id, &e.project, &e.owner)
		})
		if err != nil {
			return fmt.Errorf("runners: expire: %w", err)
		}
		var l audit.Log
		for _, e := range list {
			l.Add(audit.Entry{At: now, Actor: audit.System, Action: "intent.dispatch_expired", ProjectID: &e.project,
				TargetKind: "intent", TargetID: e.id.String()})
			if err := notices.InsertUser(ctx, tx, now, e.owner, domain.NoticeDispatchExpired, map[string]any{
				"intent_id": e.id.String(), "project_id": e.project.String()}); err != nil {
				return err
			}
		}
		n = len(list)
		return l.Flush(ctx, tx)
	})
	return n, err
}

// Run sweeps every interval until ctx ends: it expires approvals and
// registers queued retros.
func (s *Service) Run(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			n, err := s.SweepOnce(ctx)
			if err != nil && ctx.Err() == nil {
				s.log.Error("runners: sweep", "error", err)
			}
			if n > 0 {
				s.log.Info("runners: sweep", "expired_dispatches", n)
			}
			r, err := s.DrainRetros(ctx)
			if err != nil && ctx.Err() == nil {
				s.log.Error("runners: retros", "error", err)
			}
			if r > 0 {
				s.log.Info("runners: sweep", "retros_registered", r)
			}
		}
	}
}
