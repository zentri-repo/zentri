// SPDX-License-Identifier: Apache-2.0

// Package runners serves the factory runner (ADR-0019): runners an admin
// registers, the provider names they report, dispatch, leases, and runs.
// Zentri stores provider names only; their values stay on the runner's
// OpenShell gateway.
package runners

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/audit"
	"zentri.dev/zentri/server/internal/auth"
	"zentri.dev/zentri/server/internal/clock"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/intents"
	"zentri.dev/zentri/server/internal/projects"
	"zentri.dev/zentri/server/internal/router"
	"zentri.dev/zentri/server/internal/sessions"
	"zentri.dev/zentri/server/internal/store"
)

// The hard limits of ADR-0019, section 4.
const (
	// RunDeadline is the wall-clock limit of one run.
	RunDeadline = 2 * time.Hour
	// ConcurrentRuns caps a project's live runner sessions.
	ConcurrentRuns = 3
	// RunsPerDay caps a project's runs in any 24 hours, counting approvals
	// not yet leased.
	RunsPerDay = 20
	// ApprovalTTL is how long a dispatch waits for a runner.
	ApprovalTTL = 24 * time.Hour
	// MaxSettingTTL bounds a service provider's and an auto-dispatch
	// setting's expires_at.
	MaxSettingTTL = 90 * 24 * time.Hour
	// MaxLeaseWait is the longest a lease long-polls, under the 30 s write
	// timeout.
	MaxLeaseWait = 25 * time.Second
	// MaxProviders caps the provider names a runner reports.
	MaxProviders = 64
)

var (
	runnerName   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	providerName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
)

// Service serves runners.
type Service struct {
	db       store.DB
	clock    clock.Clock
	intents  *intents.Service
	router   *router.Service
	sessions *sessions.Service
	log      *slog.Logger
	// pollWait is how often a long-polled lease looks again.
	pollWait time.Duration

	// leasing holds the runners with a lease in flight on this replica:
	// a second concurrent lease stream from one token is refused (T82).
	mu      sync.Mutex
	leasing map[uuid.UUID]bool
}

// NewService returns a runner service. rt may be nil.
func NewService(db store.DB, c clock.Clock, in *intents.Service, rt *router.Service, ss *sessions.Service, log *slog.Logger) *Service {
	return &Service{db: db, clock: c, intents: in, router: rt, sessions: ss, log: log,
		pollWait: time.Second, leasing: map[uuid.UUID]bool{}}
}

// Runner is a registered runner.
type Runner struct {
	ID         uuid.UUID          `json:"id"`
	Name       string             `json:"name"`
	Agents     []domain.AgentKind `json:"agents"`
	Providers  []string           `json:"providers"`
	ProjectIDs []uuid.UUID        `json:"project_ids"`
	CreatedAt  time.Time          `json:"created_at"`
	LastSeenAt *time.Time         `json:"last_seen_at"`
	RetiredAt  *time.Time         `json:"retired_at,omitempty"`

	orgID uuid.UUID
}

// Resource is the runner as the authorizer sees it.
func (r Runner) Resource() auth.Resource { return auth.Resource{OrgID: r.orgID, RunnerID: r.ID} }

const runnerColumns = `r.id, r.org_id, r.name, r.agents, r.providers, r.created_at, r.last_seen_at, r.retired_at,
	COALESCE((SELECT array_agg(rp.project_id ORDER BY rp.project_id) FROM runner_projects rp WHERE rp.runner_id = r.id), '{}')`

func scanRunner(row pgx.Row) (Runner, error) {
	var r Runner
	var agents []string
	err := row.Scan(&r.ID, &r.orgID, &r.Name, &agents, &r.Providers, &r.CreatedAt, &r.LastSeenAt, &r.RetiredAt, &r.ProjectIDs)
	for _, a := range agents {
		r.Agents = append(r.Agents, domain.AgentKind(a))
	}
	return r, err
}

// Get returns a runner from any org. Callers authorize on Resource().
func (s *Service) Get(ctx context.Context, id uuid.UUID) (Runner, error) {
	r, err := scanRunner(s.db.QueryRow(ctx, `SELECT `+runnerColumns+` FROM runners r WHERE r.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Runner{}, apperr.NotFound("runner")
	}
	return r, err
}

// List returns an org's runners, retired ones last.
func (s *Service) List(ctx context.Context, orgID uuid.UUID) ([]Runner, error) {
	rows, err := s.db.Query(ctx, `SELECT `+runnerColumns+` FROM runners r WHERE r.org_id = $1
		ORDER BY r.retired_at IS NOT NULL, r.name LIMIT 1000`, orgID)
	if err != nil {
		return nil, fmt.Errorf("runners: list: %w", err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Runner, error) { return scanRunner(row) })
}

// RegisterInput registers a runner.
type RegisterInput struct {
	Name       string             `json:"name"`
	Agents     []domain.AgentKind `json:"agents"`
	ProjectIDs []uuid.UUID        `json:"project_ids"`
	Providers  []string           `json:"providers"`
}

// Registered is a new runner and its token, shown only here.
type Registered struct {
	Runner    Runner         `json:"runner"`
	Token     string         `json:"token"`
	TokenInfo auth.TokenInfo `json:"token_info"`
}

func checkAgents(agents []domain.AgentKind) ([]string, error) {
	if len(agents) == 0 {
		return nil, apperr.Invalid("agents names at least one of claude, codex, opencode")
	}
	out := []string{}
	for _, a := range agents {
		if !a.Valid() {
			return nil, apperr.Invalid(fmt.Sprintf("unknown agent %q", a))
		}
		if !slices.Contains(out, string(a)) {
			out = append(out, string(a))
		}
	}
	return out, nil
}

func checkProviders(names []string) ([]string, error) {
	if len(names) > MaxProviders {
		return nil, apperr.Invalid(fmt.Sprintf("at most %d providers", MaxProviders))
	}
	out := []string{}
	for _, n := range names {
		if !providerName.MatchString(n) {
			return nil, apperr.Invalid(fmt.Sprintf("provider name %q must match %s", n, providerName))
		}
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out, nil
}

// Register creates a runner and mints its zt_r_ token in one transaction.
// The caller has been authorized as an admin of orgID.
func (s *Service) Register(ctx context.Context, caller auth.Principal, in RegisterInput) (Registered, error) {
	if !runnerName.MatchString(in.Name) {
		return Registered{}, apperr.Invalid("name must be lowercase letters, digits, and dashes, at most 63")
	}
	agents, err := checkAgents(in.Agents)
	if err != nil {
		return Registered{}, err
	}
	providers, err := checkProviders(in.Providers)
	if err != nil {
		return Registered{}, err
	}
	if len(in.ProjectIDs) == 0 {
		return Registered{}, apperr.Invalid("project_ids names at least one project")
	}
	var out Registered
	err = store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM projects WHERE org_id = $1 AND id = ANY($2)`,
			caller.OrgID, in.ProjectIDs).Scan(&n); err != nil {
			return fmt.Errorf("runners: projects: %w", err)
		}
		ids := uniqueIDs(in.ProjectIDs)
		if n != len(ids) {
			return apperr.NotFound("project")
		}
		now := s.clock.Now()
		id := store.NewID()
		if _, err := tx.Exec(ctx, `
			INSERT INTO runners (id, org_id, name, agents, providers, created_by, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`, id, caller.OrgID, in.Name, agents, providers, caller.UserID, now); err != nil {
			if store.UniqueViolation(err, "runners_name_unique") {
				return apperr.Conflict("runner_exists", "a runner with that name exists")
			}
			return fmt.Errorf("runners: insert: %w", err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO runner_projects (runner_id, project_id) SELECT $1, unnest($2::uuid[])`,
			id, ids); err != nil {
			return fmt.Errorf("runners: projects: %w", err)
		}
		var l audit.Log
		l.Add(audit.Entry{At: now, Actor: caller.Actor(), Action: "runner.create", TargetKind: "runner", TargetID: id.String(),
			Detail: map[string]any{"name": in.Name, "agents": agents, "providers": providers, "project_ids": ids}})
		sec, info, err := auth.IssueRunnerToken(ctx, tx, &l, caller.Actor(), now, caller.OrgID, id, "runner "+in.Name)
		if err != nil {
			return err
		}
		r, err := scanRunner(tx.QueryRow(ctx, `SELECT `+runnerColumns+` FROM runners r WHERE r.id = $1`, id))
		if err != nil {
			return err
		}
		out = Registered{Runner: r, Token: sec.Value, TokenInfo: info}
		return l.Flush(ctx, tx)
	})
	return out, err
}

func uniqueIDs(ids []uuid.UUID) []uuid.UUID {
	out := []uuid.UUID{}
	for _, id := range ids {
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// Retire revokes a runner's token, takes it off its projects, and drops the
// providers users mapped on it. The row stays for the audit trail.
func (s *Service) Retire(ctx context.Context, caller auth.Principal, r Runner) (Runner, error) {
	var out Runner
	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		now := s.clock.Now()
		tag, err := tx.Exec(ctx, `UPDATE runners SET retired_at = $2 WHERE id = $1 AND retired_at IS NULL`, r.ID, now)
		if err != nil {
			return fmt.Errorf("runners: retire: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return apperr.Conflict("runner_retired", "the runner is already retired")
		}
		for _, q := range []string{`DELETE FROM runner_projects WHERE runner_id = $1`, `DELETE FROM runner_user_providers WHERE runner_id = $1`} {
			if _, err := tx.Exec(ctx, q, r.ID); err != nil {
				return fmt.Errorf("runners: retire: %w", err)
			}
		}
		var l audit.Log
		l.Add(audit.Entry{At: now, Actor: caller.Actor(), Action: "runner.retire", TargetKind: "runner", TargetID: r.ID.String(),
			Detail: map[string]any{"name": r.Name}})
		if err := auth.RevokeRunnerTokens(ctx, tx, &l, caller.Actor(), now, r.ID); err != nil {
			return err
		}
		if out, err = scanRunner(tx.QueryRow(ctx, `SELECT `+runnerColumns+` FROM runners r WHERE r.id = $1`, r.ID)); err != nil {
			return err
		}
		return l.Flush(ctx, tx)
	})
	return out, err
}

// ReportProviders replaces the provider names the runner's gateway holds.
// Names only: a value never reaches Zentri.
func (s *Service) ReportProviders(ctx context.Context, caller auth.Principal, r Runner, names []string) (Runner, error) {
	providers, err := checkProviders(names)
	if err != nil {
		return Runner{}, err
	}
	var out Runner
	err = store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		now := s.clock.Now()
		tag, err := tx.Exec(ctx, `UPDATE runners SET providers = $2, last_seen_at = $3 WHERE id = $1 AND retired_at IS NULL`,
			r.ID, providers, now)
		if err != nil {
			return fmt.Errorf("runners: providers: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return apperr.NotFound("runner")
		}
		if !slices.Equal(providers, r.Providers) {
			var l audit.Log
			l.Add(audit.Entry{At: now, Actor: caller.Actor(), Action: "runner.providers", TargetKind: "runner", TargetID: r.ID.String(),
				Detail: map[string]any{"providers": providers}})
			if err := l.Flush(ctx, tx); err != nil {
				return err
			}
		}
		out, err = scanRunner(tx.QueryRow(ctx, `SELECT `+runnerColumns+` FROM runners r WHERE r.id = $1`, r.ID))
		return err
	})
	return out, err
}

// Mapping is a user's own provider for one agent on one runner.
type Mapping struct {
	RunnerID     uuid.UUID        `json:"runner_id"`
	Agent        domain.AgentKind `json:"agent"`
	ProviderName *string          `json:"provider_name"`
}

// SetMapping sets or, with a nil name, clears the caller's own provider for
// agent on r. The runner must have reported the name.
func (s *Service) SetMapping(ctx context.Context, caller auth.Principal, r Runner, agent domain.AgentKind, name *string) (Mapping, error) {
	if !agent.Valid() {
		return Mapping{}, apperr.Invalid(fmt.Sprintf("unknown agent %q", agent))
	}
	if r.RetiredAt != nil {
		return Mapping{}, apperr.Conflict("runner_retired", "the runner is retired")
	}
	if name != nil {
		if !slices.Contains(r.Agents, agent) {
			return Mapping{}, apperr.Invalid(fmt.Sprintf("runner %s does not run %s", r.Name, agent))
		}
		if !slices.Contains(r.Providers, *name) {
			return Mapping{}, apperr.Conflict("unknown_provider", fmt.Sprintf("runner %s has not reported a provider named %q", r.Name, *name))
		}
	}
	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		now := s.clock.Now()
		var err error
		if name == nil {
			_, err = tx.Exec(ctx, `DELETE FROM runner_user_providers WHERE user_id = $1 AND runner_id = $2 AND agent = $3`,
				caller.UserID, r.ID, string(agent))
		} else {
			_, err = tx.Exec(ctx, `
				INSERT INTO runner_user_providers (user_id, runner_id, agent, provider_name, updated_at)
				VALUES ($1, $2, $3, $4, $5)
				ON CONFLICT (user_id, runner_id, agent) DO UPDATE SET provider_name = EXCLUDED.provider_name, updated_at = EXCLUDED.updated_at`,
				caller.UserID, r.ID, string(agent), *name, now)
		}
		if err != nil {
			return fmt.Errorf("runners: mapping: %w", err)
		}
		var l audit.Log
		l.Add(audit.Entry{At: now, Actor: caller.Actor(), Action: "runner.mapping", TargetKind: "runner", TargetID: r.ID.String(),
			Detail: map[string]any{"agent": string(agent), "provider_name": name}})
		return l.Flush(ctx, tx)
	})
	return Mapping{RunnerID: r.ID, Agent: agent, ProviderName: name}, err
}

// Settings are a project's dispatch settings.
type Settings struct {
	// GitProvider is the provider the runner pushes through.
	GitProvider     *string          `json:"git_provider"`
	ServiceProvider *ServiceProvider `json:"service_provider"`
	AutoDispatch    *AutoDispatch    `json:"auto_dispatch"`
	// Retro queues a retro run after each finished run with a signal
	// (ADR-0023, E2). Off by default.
	Retro     bool       `json:"retro"`
	UpdatedAt *time.Time `json:"updated_at"`
	UpdatedBy *string    `json:"updated_by"`
}

// ServiceProvider is the project's own provider, per agent, used when the
// intent's owner mapped none. Off by default, capped, and it expires.
type ServiceProvider struct {
	Providers map[domain.AgentKind]string `json:"providers"`
	DailyCap  int                         `json:"daily_cap"`
	ExpiresAt time.Time                   `json:"expires_at"`
}

// AutoDispatch names the triggers whose new intents dispatch with no
// person. It expires.
type AutoDispatch struct {
	Triggers  []uuid.UUID      `json:"triggers"`
	Agent     domain.AgentKind `json:"agent"`
	ExpiresAt time.Time        `json:"expires_at"`
}

// SettingsUpdate changes the fields it names. A field sent as null turns
// that setting off; a field left out keeps it.
type SettingsUpdate struct {
	GitProvider     json.RawMessage `json:"git_provider"`
	ServiceProvider json.RawMessage `json:"service_provider"`
	AutoDispatch    json.RawMessage `json:"auto_dispatch"`
	Retro           *bool           `json:"retro"`
}

// Settings returns a project's dispatch settings.
func (s *Service) Settings(ctx context.Context, projectID uuid.UUID) (Settings, error) {
	return settings(ctx, s.db, projectID)
}

func settings(ctx context.Context, q store.Querier, projectID uuid.UUID) (Settings, error) {
	var out Settings
	var svc []byte
	var dailyCap *int
	var svcExp, autoExp *time.Time
	var triggers []uuid.UUID
	var agent *string
	var at time.Time
	var by string
	err := q.QueryRow(ctx, `
		SELECT d.git_provider, d.service_providers, d.service_daily_cap, d.service_expires_at,
		       d.auto_triggers, d.auto_agent, d.auto_expires_at, d.retro, d.updated_at, u.handle
		FROM project_dispatch_settings d JOIN users u ON u.id = d.updated_by
		WHERE d.project_id = $1`, projectID).Scan(&out.GitProvider, &svc, &dailyCap, &svcExp, &triggers, &agent, &autoExp, &out.Retro, &at, &by)
	if errors.Is(err, pgx.ErrNoRows) {
		return Settings{}, nil
	}
	if err != nil {
		return Settings{}, fmt.Errorf("runners: settings: %w", err)
	}
	out.UpdatedAt, out.UpdatedBy = &at, &by
	if dailyCap != nil && svcExp != nil {
		sp := ServiceProvider{DailyCap: *dailyCap, ExpiresAt: *svcExp}
		if err := json.Unmarshal(svc, &sp.Providers); err != nil {
			return Settings{}, fmt.Errorf("runners: service providers: %w", err)
		}
		out.ServiceProvider = &sp
	}
	if agent != nil && autoExp != nil {
		out.AutoDispatch = &AutoDispatch{Triggers: triggers, Agent: domain.AgentKind(*agent), ExpiresAt: *autoExp}
	}
	return out, nil
}

// present reports whether a JSON field was sent, and whether as null.
func present(raw json.RawMessage) (sent, null bool) {
	if raw == nil {
		return false, false
	}
	return true, string(raw) == "null"
}

// UpdateSettings applies u to a project's settings. The caller has been
// authorized as a lead of p.
func (s *Service) UpdateSettings(ctx context.Context, caller auth.Principal, p projects.Project, u SettingsUpdate) (Settings, error) {
	var out Settings
	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		now := s.clock.Now()
		cur, err := settings(ctx, tx, p.ID)
		if err != nil {
			return err
		}
		detail := map[string]any{}
		if sent, null := present(u.GitProvider); sent {
			cur.GitProvider = nil
			if !null {
				var name string
				if err := json.Unmarshal(u.GitProvider, &name); err != nil || !providerName.MatchString(name) {
					return apperr.Invalid("git_provider must be a provider name")
				}
				cur.GitProvider = &name
			}
			detail["git_provider"] = cur.GitProvider
		}
		if sent, null := present(u.ServiceProvider); sent {
			cur.ServiceProvider = nil
			if !null {
				var sp ServiceProvider
				if err := json.Unmarshal(u.ServiceProvider, &sp); err != nil {
					return apperr.Invalid("service_provider: " + err.Error())
				}
				if err := checkService(sp, now); err != nil {
					return err
				}
				cur.ServiceProvider = &sp
			}
			detail["service_provider"] = cur.ServiceProvider
		}
		if sent, null := present(u.AutoDispatch); sent {
			cur.AutoDispatch = nil
			if !null {
				var ad AutoDispatch
				if err := json.Unmarshal(u.AutoDispatch, &ad); err != nil {
					return apperr.Invalid("auto_dispatch: " + err.Error())
				}
				ad.Triggers = uniqueIDs(ad.Triggers)
				if err := checkAuto(ctx, tx, p.ID, ad, now); err != nil {
					return err
				}
				cur.AutoDispatch = &ad
			}
			detail["auto_dispatch"] = cur.AutoDispatch
		}
		if u.Retro != nil {
			cur.Retro = *u.Retro
			detail["retro"] = cur.Retro
		}
		svc, dailyCap, svcExp := []byte("{}"), (*int)(nil), (*time.Time)(nil)
		if sp := cur.ServiceProvider; sp != nil {
			if svc, err = json.Marshal(sp.Providers); err != nil {
				return err
			}
			dailyCap, svcExp = &sp.DailyCap, &sp.ExpiresAt
		}
		triggers, agent, autoExp := []uuid.UUID{}, (*string)(nil), (*time.Time)(nil)
		if ad := cur.AutoDispatch; ad != nil {
			a := string(ad.Agent)
			triggers, agent, autoExp = ad.Triggers, &a, &ad.ExpiresAt
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO project_dispatch_settings (project_id, git_provider, service_providers, service_daily_cap,
			  service_expires_at, auto_triggers, auto_agent, auto_expires_at, retro, updated_by, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
			ON CONFLICT (project_id) DO UPDATE SET git_provider = EXCLUDED.git_provider,
			  service_providers = EXCLUDED.service_providers, service_daily_cap = EXCLUDED.service_daily_cap,
			  service_expires_at = EXCLUDED.service_expires_at, auto_triggers = EXCLUDED.auto_triggers,
			  auto_agent = EXCLUDED.auto_agent, auto_expires_at = EXCLUDED.auto_expires_at, retro = EXCLUDED.retro,
			  updated_by = EXCLUDED.updated_by, updated_at = EXCLUDED.updated_at`,
			p.ID, cur.GitProvider, svc, dailyCap, svcExp, triggers, agent, autoExp, cur.Retro, caller.UserID, now); err != nil {
			return fmt.Errorf("runners: update settings: %w", err)
		}
		var l audit.Log
		l.Add(audit.Entry{At: now, Actor: caller.Actor(), Action: "dispatch_settings.update", ProjectID: &p.ID,
			TargetKind: "project", TargetID: p.ID.String(), Detail: detail})
		if err := l.Flush(ctx, tx); err != nil {
			return err
		}
		out, err = settings(ctx, tx, p.ID)
		return err
	})
	return out, err
}

func checkExpiry(field string, at, now time.Time) error {
	if !at.After(now) || at.After(now.Add(MaxSettingTTL)) {
		return apperr.Invalid(field + ".expires_at must be in the future and at most 90 days ahead")
	}
	return nil
}

func checkService(sp ServiceProvider, now time.Time) error {
	if len(sp.Providers) == 0 {
		return apperr.Invalid("service_provider.providers names a provider for at least one agent; send null to turn it off")
	}
	for a, n := range sp.Providers {
		if !a.Valid() {
			return apperr.Invalid(fmt.Sprintf("service_provider.providers: unknown agent %q", a))
		}
		if !providerName.MatchString(n) {
			return apperr.Invalid(fmt.Sprintf("service_provider.providers: provider name %q is not valid", n))
		}
	}
	if sp.DailyCap < 1 || sp.DailyCap > 1000 {
		return apperr.Invalid("service_provider.daily_cap must be 1 to 1000")
	}
	return checkExpiry("service_provider", sp.ExpiresAt, now)
}

func checkAuto(ctx context.Context, tx pgx.Tx, projectID uuid.UUID, ad AutoDispatch, now time.Time) error {
	if len(ad.Triggers) == 0 {
		return apperr.Invalid("auto_dispatch.triggers names at least one trigger; send null to turn it off")
	}
	if !ad.Agent.Valid() {
		return apperr.Invalid(fmt.Sprintf("auto_dispatch.agent: unknown agent %q", ad.Agent))
	}
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM triggers WHERE project_id = $1 AND id = ANY($2)`,
		projectID, ad.Triggers).Scan(&n); err != nil {
		return fmt.Errorf("runners: triggers: %w", err)
	}
	if n != len(ad.Triggers) {
		return apperr.Invalid("auto_dispatch.triggers names a trigger this project does not have")
	}
	return checkExpiry("auto_dispatch", ad.ExpiresAt, now)
}
