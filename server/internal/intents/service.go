// SPDX-License-Identifier: Apache-2.0

package intents

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/pkg/paths"
	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/audit"
	"zentri.dev/zentri/server/internal/auth"
	"zentri.dev/zentri/server/internal/clock"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/modelclient"
	"zentri.dev/zentri/server/internal/notices"
	"zentri.dev/zentri/server/internal/projects"
	"zentri.dev/zentri/server/internal/router"
	"zentri.dev/zentri/server/internal/sessions"
	"zentri.dev/zentri/server/internal/store"
	"zentri.dev/zentri/server/internal/telemetry"
)

// LLM is an optional extractor model. Its output only adds a summary and
// touched areas on top of the heuristic (see mergeLLM).
type LLM interface {
	Model() string
	Extract(ctx context.Context, prompt string) (LLMOutput, error)
}

// Comparer is an optional judge model. It reads the incoming task next to a
// close candidate, and its answer moves the class only inside the bounds
// Fuse sets.
type Comparer interface {
	Model() string
	Compare(ctx context.Context, incoming, existing string) (Relation, error)
}

// ModelLLM adapts the OpenAI-compatible model client to LLM and Comparer.
type ModelLLM struct{ *modelclient.LLM }

// Compare asks the model whether two tasks are the same work.
func (m ModelLLM) Compare(ctx context.Context, incoming, existing string) (Relation, error) {
	r, err := m.LLM.Compare(ctx, incoming, existing)
	if err != nil {
		return RelationNone, err
	}
	return Relation(r), nil
}

// Extract asks the model to read prompt.
func (m ModelLLM) Extract(ctx context.Context, prompt string) (LLMOutput, error) {
	e, err := m.LLM.Extract(ctx, prompt)
	if err != nil {
		return LLMOutput{}, err
	}
	return LLMOutput{NormalizedText: e.NormalizedText, TouchedAreas: e.TouchedAreas, TicketRef: e.TicketRef, MentionedTickets: e.MentionedTickets}, nil
}

// Config wires the model side of the pipeline.
type Config struct {
	// Embedder is required. NewHash() needs no network.
	Embedder Embedder
	// LLM is optional.
	LLM LLM
	// Judge is optional. It reads the closest candidates next to the
	// incoming task (ADR-0006).
	Judge Comparer
	// Sealer encrypts raw prompts. Without one, raw prompts are not kept.
	Sealer *Sealer
	// Timeout bounds each model call. Zero means DefaultTimeout.
	Timeout time.Duration
	// Router routes the sessions intents start (ADR-0011). Without one, a
	// route request is ignored.
	Router *router.Service
}

// DefaultTimeout bounds one model call (ADR-0006). The calls of one check
// also share CheckModelBudget, so a longer timeout lets one slow call finish
// but never lets a check run long.
const DefaultTimeout = 5 * time.Second

// CheckModelBudget is all the model time one check may spend: extraction,
// embedding, and every judge call share it. It keeps a check inside the
// server's 30 s write timeout whatever the per-call timeout.
const CheckModelBudget = 25 * time.Second

// Degraded steps.
const (
	StepExtract = "extract"
	StepEmbed   = "embed"
	StepJudge   = "judge"
)

// Service checks and registers intents.
type Service struct {
	db      store.DB
	clock   clock.Clock
	emb     Embedder
	llm     LLM
	judge   Comparer
	sealer  *Sealer
	timeout time.Duration
	router  *router.Service
	// budget is CheckModelBudget, shorter in tests.
	budget  time.Duration
	metrics *telemetry.Metrics
	log     *slog.Logger
}

// NewService returns an intents service.
func NewService(db store.DB, c clock.Clock, cfg Config, m *telemetry.Metrics, log *slog.Logger) *Service {
	if cfg.Embedder == nil {
		cfg.Embedder = NewHash()
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = DefaultTimeout
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Service{db: db, clock: c, emb: cfg.Embedder, llm: cfg.LLM, judge: cfg.Judge, sealer: cfg.Sealer,
		timeout: cfg.Timeout, router: cfg.Router, budget: CheckModelBudget, metrics: m, log: log}
}

// EmbeddingModel names the configured embedder.
func (s *Service) EmbeddingModel() string { return s.emb.Model() }

// Embedder is the configured embedder.
func (s *Service) Embedder() Embedder { return s.emb }

// CheckResult is the answer to "has this been done or started already?".
type CheckResult struct {
	Classification domain.IntentClass  `json:"classification"`
	Candidates     []Candidate         `json:"candidates"`
	Choices        []domain.Resolution `json:"choices"`
	DefaultChoice  *domain.Resolution  `json:"default_choice"`
	Degraded       bool                `json:"degraded"`
	DegradedSteps  []string            `json:"degraded_steps"`
	Extraction     Extraction          `json:"extraction"`
	EmbeddingModel string              `json:"embedding_model"`
	DedupWindowHit bool                `json:"dedup_window_hit"`
}

// Input is a task as the caller wrote it.
type Input struct {
	Prompt string `json:"prompt"`
	// ForkOf registers a competing attempt at an existing intent. Matching
	// skips that intent's fork family.
	ForkOf *uuid.UUID `json:"fork_of"`
}

// RegisterInput is a task plus what to do about a match.
type RegisterInput struct {
	Input
	Resolution domain.Resolution `json:"resolution"`
	// AcceptDefault picks the default choice when Resolution is empty, as
	// `zt start --yes` does. It is applied under the registration lock, so
	// it answers the match as it is then.
	AcceptDefault bool `json:"accept_default"`
	// Route asks for a model for the session, when one starts (ADR-0011).
	Route *router.Request `json:"route,omitempty"`
	// SkillsVersion is the skill version of the kit the session will run
	// (ADR-0023), recorded on the session when one starts.
	SkillsVersion *string `json:"skills_version,omitempty"`
	// TriggerID marks a registration by a trigger (ADR-0021). The service
	// then picks the resolution itself, with TriggerResolution, and ignores
	// Resolution and AcceptDefault. It never comes from a request body.
	TriggerID *uuid.UUID `json:"-"`
	// RetroOfSessionID marks a retro of that session, registered by the
	// coordinator (ADR-0023, E2). It resolves as a trigger does. It never
	// comes from a request body.
	RetroOfSessionID *uuid.UUID `json:"-"`
}

// RegisterResult is the outcome of a registration. When Registered is false
// nothing was stored, and Check holds the match the resolution must answer.
type RegisterResult struct {
	Registered bool        `json:"registered"`
	Reason     string      `json:"reason,omitempty"`
	Check      CheckResult `json:"check"`
	Intent     *Intent     `json:"intent"`
	// Session and its token exist only when the intent runs an agent now.
	Session   *sessions.Session `json:"session"`
	Token     string            `json:"token,omitempty"`
	TokenInfo *auth.TokenInfo   `json:"token_info,omitempty"`
	// Route is the session's route, when a session started and one was
	// asked for.
	Route *router.Route `json:"route,omitempty"`
}

// Reasons a registration did not happen.
const (
	ReasonResolutionRequired   = "resolution_required"
	ReasonResolutionNotAllowed = "resolution_not_allowed"
)

// prepared is everything a match needs that is computed outside the
// registration lock.
type prepared struct {
	project  projects.Project
	th       Thresholds
	ex       Extraction
	vec      *string // pgvector text literal; nil means no vector
	model    string
	degraded []string
	forkRoot *uuid.UUID
	// judged holds the judge's relation for each candidate it read.
	judged map[uuid.UUID]Relation
}

// prepare validates the prompt and runs extraction and embedding. Model
// calls happen here, outside any transaction (ADR-0006). They share one
// context that ends at the check's model budget, and each call also has its
// own timeout. Database queries use the request's context.
func (s *Service) prepare(ctx context.Context, project projects.Project, in Input) (*prepared, error) {
	if err := ValidatePrompt(in.Prompt); err != nil {
		return nil, apperr.Invalid(err.Error())
	}
	th, _, err := s.thresholds(ctx, s.db, project.ID)
	if err != nil {
		return nil, err
	}
	tp, err := CompileTicketPatterns(th.TicketPatterns)
	if err != nil {
		// Saved patterns were validated, so this is a bug. Match on defaults.
		s.log.Error("intents: stored ticket patterns do not compile", "project_id", project.ID, "error", err)
		tp, _ = CompileTicketPatterns(nil)
	}
	opt := paths.Options{CaseInsensitive: project.CaseInsensitivePaths}
	p := &prepared{project: project, th: th, model: s.emb.Model(), degraded: []string{}}
	p.ex = Heuristic(in.Prompt, tp, opt)
	mctx, cancel := context.WithTimeout(ctx, s.budget)
	defer cancel()
	if s.llm != nil {
		p.ex = s.extractLLM(mctx, in.Prompt, p, tp, opt)
	}
	if p.ex.NormalizedText == "" && p.ex.TicketRef == nil && len(p.ex.weakTickets) == 0 && len(p.ex.TouchedAreas) == 0 {
		return nil, apperr.Invalid("the prompt has no words, ticket, or paths to match on")
	}
	if p.ex.NormalizedText != "" {
		if v, err := s.embed(mctx, p.ex.NormalizedText); err != nil {
			p.fail(s, StepEmbed, err)
		} else {
			p.vec = &v
		}
	}
	if in.ForkOf != nil {
		var root, projectID uuid.UUID
		err := s.db.QueryRow(ctx, `SELECT COALESCE(fork_of, id), project_id FROM intents WHERE id = $1`, *in.ForkOf).Scan(&root, &projectID)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && projectID != project.ID) {
			return nil, apperr.NotFound("fork_of intent")
		}
		if err != nil {
			return nil, fmt.Errorf("intents: fork root: %w", err)
		}
		p.forkRoot = &root
	}
	if err := s.judgeClose(ctx, mctx, in.Prompt, p); err != nil {
		return nil, err
	}
	return p, nil
}

func (p *prepared) fail(s *Service, step string, err error) {
	p.degraded = append(p.degraded, step)
	s.metrics.IntentDegraded(step)
	// Only the error class is logged: a model's error body may echo the prompt.
	s.log.Warn("intents: model step failed, continuing degraded", "step", step, "reason", reason(err))
}

func (s *Service) extractLLM(ctx context.Context, prompt string, p *prepared, tp TicketPatterns, opt paths.Options) Extraction {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	out, err := s.llm.Extract(ctx, prompt)
	if err != nil {
		p.fail(s, StepExtract, err)
		return p.ex
	}
	merged, err := mergeLLM(prompt, p.ex, out, tp, opt)
	if err != nil {
		p.fail(s, StepExtract, errRejected)
		return p.ex
	}
	return merged
}

var errRejected = errors.New("intents: model output rejected")

func (s *Service) embed(ctx context.Context, text string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	vs, err := s.emb.Embed(ctx, []string{text})
	if err != nil {
		return "", err
	}
	if len(vs) != 1 {
		return "", fmt.Errorf("intents: embedder returned %d vectors for 1 text", len(vs))
	}
	return vectorLiteral(vs[0])
}

// vectorLiteral renders a vector in pgvector's text form after checking it
// is the right size, finite, and not zero (cosine distance needs a norm).
func vectorLiteral(v []float32) (string, error) {
	if len(v) != Dimensions {
		return "", fmt.Errorf("intents: embedding has %d dimensions, want %d", len(v), Dimensions)
	}
	var b strings.Builder
	b.Grow(len(v) * 12)
	b.WriteByte('[')
	nonzero := false
	for i, x := range v {
		if math.IsNaN(float64(x)) || math.IsInf(float64(x), 0) {
			return "", errors.New("intents: embedding is not finite")
		}
		nonzero = nonzero || x != 0
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatFloat(float64(x), 'g', -1, 32))
	}
	b.WriteByte(']')
	if !nonzero {
		return "", errors.New("intents: embedding is all zeros")
	}
	return b.String(), nil
}

// ErrorReason is a log-safe label for a model error: it never carries the
// text that was sent.
func ErrorReason(err error) string { return reason(err) }

// reason is a log-safe label for a model error.
func reason(err error) string {
	var se *modelclient.StatusError
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, errRejected):
		return "output_rejected"
	case errors.As(err, &se):
		return "http_" + strconv.Itoa(se.Code)
	case errors.Is(err, modelclient.ErrSchema), errors.Is(err, modelclient.ErrDimensions), errors.Is(err, modelclient.ErrBadVector):
		return "bad_response"
	case errors.Is(err, modelclient.ErrRefused):
		return "refused"
	case errors.Is(err, modelclient.ErrRedirect):
		return "redirect"
	case errors.Is(err, modelclient.ErrResponseTooLarge):
		return "response_too_large"
	}
	return "error"
}

// Check classifies a task against the project's work without storing it.
func (s *Service) Check(ctx context.Context, caller auth.Principal, project projects.Project, in Input) (CheckResult, error) {
	p, err := s.prepare(ctx, project, in)
	if err != nil {
		return CheckResult{}, err
	}
	var out CheckResult
	err = store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		var err error
		out, _, err = s.match(ctx, tx, p, caller, s.clock.Now())
		return err
	})
	return out, err
}

// lockNamespace is the first key of the per-project registration lock
// ("zent"). Two-key advisory locks never collide with the audit log's
// one-key lock.
const lockNamespace int32 = 0x7a656e74

func projectLockKey(id uuid.UUID) int32 {
	// FNV-1a over the whole UUID. UUIDv7 prefixes are timestamps, so the
	// leading bytes alone would collide for projects made together.
	h := uint32(2166136261)
	for _, b := range id {
		h ^= uint32(b)
		h *= 16777619
	}
	return int32(h) //nolint:gosec // A wrapped hash is still a hash.
}

// errUnresolved rolls a registration back when the resolution does not
// answer the match.
var errUnresolved = errors.New("intents: unresolved")

// Register stores an intent with the caller's resolution, under a
// per-project lock so two identical registrations cannot both run. When the
// intent runs an agent now, it starts the session in the same transaction.
func (s *Service) Register(ctx context.Context, caller auth.Principal, project projects.Project, in RegisterInput) (RegisterResult, error) {
	if !in.Resolution.Valid() {
		return RegisterResult{}, apperr.Invalid("unknown resolution " + string(in.Resolution))
	}
	if err := sessions.CheckSkillsVersion(in.SkillsVersion); err != nil {
		return RegisterResult{}, err
	}
	p, err := s.prepare(ctx, project, in.Input)
	if err != nil {
		return RegisterResult{}, err
	}
	route, err := s.route(ctx, project.ID, in.Route, in.Prompt)
	if err != nil {
		return RegisterResult{}, err
	}
	var sealed []byte
	var out RegisterResult
	err = store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		out = RegisterResult{}
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1::int4, $2::int4)`, lockNamespace, projectLockKey(project.ID)); err != nil {
			return fmt.Errorf("intents: lock: %w", err)
		}
		now := s.clock.Now()
		check, top, err := s.match(ctx, tx, p, caller, now)
		if err != nil {
			return err
		}
		out.Check = check
		res, why := resolve(check, in)
		if in.TriggerID != nil || in.RetroOfSessionID != nil {
			res, why = TriggerResolution(check)
		}
		if why != "" {
			out.Reason = why
			return errUnresolved
		}
		id := store.NewID()
		row := intentRow{status: statusFor(res, caller), class: check.Classification, forkOf: p.forkRoot,
			trigger: in.TriggerID, retroOf: in.RetroOfSessionID}
		if res != domain.ResolutionNone {
			row.resolution, row.matched = &res, &top.IntentID
			if res == domain.ResolutionFork {
				root := top.IntentID
				if top.forkOf != nil {
					root = *top.forkOf
				}
				row.forkOf = &root
			}
		}
		if s.sealer != nil {
			if sealed, err = s.sealer.Seal(project.ID, id, []byte(in.Prompt)); err != nil {
				return err
			}
		}
		var l audit.Log
		if err := insert(ctx, tx, &l, caller, now, id, p, row, sealed, top, check.DedupWindowHit); err != nil {
			return err
		}
		if row.status == domain.IntentActive {
			created, err := sessions.CreateTx(ctx, tx, &l, caller.Actor(), now, project.OrgID, caller.UserID, project.ID, &id)
			if err != nil {
				return err
			}
			if err := sessions.SetSkillsVersionTx(ctx, tx, created.Session.ID, in.SkillsVersion); err != nil {
				return err
			}
			out.Session, out.Token, out.TokenInfo = &created.Session, created.Token, &created.TokenInfo
			if out.Route, err = recordRoute(ctx, tx, created.Session.ID, project.ID, now, route); err != nil {
				return err
			}
		}
		if err := notify(ctx, tx, now, caller, project, id, row, top); err != nil {
			return err
		}
		intent, err := get(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := notifyQueued(ctx, tx, now, caller, project, intent, row); err != nil {
			return err
		}
		out.Intent, out.Registered = &intent, true
		return l.Flush(ctx, tx)
	})
	if errors.Is(err, errUnresolved) {
		return out, nil
	}
	if err != nil {
		return RegisterResult{}, err
	}
	res := domain.ResolutionNone
	if out.Intent.Resolution != nil {
		res = *out.Intent.Resolution
	}
	s.metrics.IntentRegistered(string(out.Intent.Class), string(res))
	return out, nil
}

// resolve picks the resolution a registration applies, or says why there is
// none. A new intent ignores any resolution: nothing matched.
func resolve(check CheckResult, in RegisterInput) (domain.Resolution, string) {
	if check.Classification == domain.ClassNew {
		return domain.ResolutionNone, ""
	}
	r := in.Resolution
	if r == domain.ResolutionNone && in.AcceptDefault && check.DefaultChoice != nil {
		r = *check.DefaultChoice
	}
	switch {
	case r == domain.ResolutionNone:
		return r, ReasonResolutionRequired
	case !slices.Contains(check.Choices, r):
		return r, ReasonResolutionNotAllowed
	}
	return r, ""
}

// ReasonNoTriggerResolution means a trigger's intent matched work that no
// automatic resolution may answer.
const ReasonNoTriggerResolution = "no_trigger_resolution"

// TriggerResolution answers a match for a trigger, which has no person to
// ask (ADR-0021). A duplicate of open work joins it, as a watcher or by a
// merge, so it starts nothing. Overlapping or finished work runs anyway,
// which for a trigger means queued. A trigger never escalates: a schedule
// would page the leads every night. Anything else is skipped.
func TriggerResolution(check CheckResult) (domain.Resolution, string) {
	if check.Classification == domain.ClassNew {
		return domain.ResolutionNone, ""
	}
	for _, r := range []domain.Resolution{domain.ResolutionJoinAsWatcher, domain.ResolutionMerge, domain.ResolutionRunAnyway} {
		if slices.Contains(check.Choices, r) {
			return r, ""
		}
	}
	return domain.ResolutionNone, ReasonNoTriggerResolution
}

// statusFor maps a resolution to the new intent's state. Only an active
// intent runs an agent. A requester never gets one (ADR-0006), and neither
// does a linked Slack user, whatever their role (ADR-0010 section 3.5), a
// trigger (ADR-0021), or a retro (ADR-0023).
func statusFor(r domain.Resolution, caller auth.Principal) domain.IntentStatus {
	run := domain.IntentActive
	if !caller.Role.AtLeast(domain.RoleEngineer) || caller.Via != auth.ViaDirect {
		run = domain.IntentQueued
	}
	switch r {
	case domain.ResolutionMerge:
		return domain.IntentMerged
	case domain.ResolutionQueue:
		return domain.IntentQueued
	case domain.ResolutionJoinAsWatcher:
		return domain.IntentWatching
	case domain.ResolutionEscalate:
		return domain.IntentEscalated
	}
	return run
}

type intentRow struct {
	status     domain.IntentStatus
	class      domain.IntentClass
	resolution *domain.Resolution
	matched    *uuid.UUID
	forkOf     *uuid.UUID
	trigger    *uuid.UUID
	retroOf    *uuid.UUID
}

func insert(ctx context.Context, tx pgx.Tx, l *audit.Log, caller auth.Principal, now time.Time, id uuid.UUID,
	p *prepared, row intentRow, sealed []byte, top *Candidate, windowHit bool) error {
	var ended *time.Time
	if row.status.Terminal() {
		ended = &now
	}
	var model *string
	if p.vec != nil {
		model = &p.model
	}
	var res *string
	if row.resolution != nil {
		r := string(*row.resolution)
		res = &r
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO intents (id, project_id, user_id, status, class, resolution, matched_intent_id, fork_of,
			ticket_ref, touched_areas, normalized_text, summary, embedding, embedding_model, raw_prompt,
			extractor, degraded_steps, created_at, ended_at, trigger_id, retro_of_session_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13::text::vector, $14, $15, $16, $17, $18, $19, $20, $21)`,
		id, p.project.ID, caller.UserID, string(row.status), string(row.class), res, row.matched, row.forkOf,
		p.ex.TicketRef, p.ex.TouchedAreas, p.ex.NormalizedText, p.ex.Summary, p.vec, model, sealed,
		p.ex.Extractor, p.degraded, now, ended, row.trigger, row.retroOf); err != nil {
		return fmt.Errorf("intents: insert: %w", err)
	}
	detail := map[string]any{
		"class": string(row.class), "status": string(row.status), "extractor": p.ex.Extractor,
		"degraded_steps": p.degraded, "dedup_window_hit": windowHit, "raw_prompt_stored": sealed != nil,
	}
	if row.resolution != nil {
		detail["resolution"] = string(*row.resolution)
		detail["matched_intent_id"] = top.IntentID.String()
		// Scores are strings: audit details carry no floats.
		detail["matched_score"] = strconv.FormatFloat(top.Score, 'f', 3, 64)
		detail["matched_reasons"] = top.Reasons
		if *row.resolution == domain.ResolutionRunAnyway {
			detail["ignored_intent_id"] = top.IntentID.String()
		}
	}
	if row.forkOf != nil {
		detail["fork_of"] = row.forkOf.String()
	}
	if row.trigger != nil {
		detail["trigger_id"] = row.trigger.String()
	}
	if row.retroOf != nil {
		detail["retro_of_session_id"] = row.retroOf.String()
	}
	l.Add(audit.Entry{At: now, Actor: caller.Actor(), Action: "intent.register", ProjectID: &p.project.ID,
		TargetKind: "intent", TargetID: id.String(), Detail: detail})
	return nil
}

// notifyQueued tells the leads (or, with none, the admins) that a linked
// Slack user's request is queued and a runner could run it, so the bot can
// offer them a Dispatch button (ADR-0019). It writes nothing for a request
// that waits on other work or joins it, for a project no runner serves, or
// for an intent registered any other way. The requester is never told,
// whatever their role.
func notifyQueued(ctx context.Context, tx pgx.Tx, now time.Time, caller auth.Principal, project projects.Project,
	intent Intent, row intentRow) error {
	if caller.Via != auth.ViaSlack || row.status != domain.IntentQueued ||
		(row.resolution != nil && *row.resolution != domain.ResolutionRunAnyway) {
		return nil
	}
	var served bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM runner_projects rp JOIN runners r ON r.id = rp.runner_id
			WHERE rp.project_id = $1 AND r.retired_at IS NULL)`, project.ID).Scan(&served); err != nil {
		return fmt.Errorf("intents: runner check: %w", err)
	}
	if !served {
		return nil
	}
	ids, err := leads(ctx, tx, project.OrgID)
	if err != nil {
		return err
	}
	payload := map[string]any{"intent_id": intent.ID, "project_id": project.ID, "by": caller.Handle}
	if intent.Summary != nil {
		payload["summary"] = *intent.Summary
	}
	for _, u := range ids {
		if u == caller.UserID {
			continue
		}
		if err := notices.InsertUser(ctx, tx, now, u, domain.NoticeIntentQueued, payload); err != nil {
			return err
		}
	}
	return nil
}

// leads returns the org's leads, or its admins when it has no lead, at most
// maxEscalationRecipients of them.
func leads(ctx context.Context, tx pgx.Tx, orgID uuid.UUID) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `
		SELECT id FROM users WHERE org_id = $1 AND role = (
			SELECT CASE WHEN EXISTS (SELECT 1 FROM users WHERE org_id = $1 AND role = 'lead') THEN 'lead' ELSE 'admin' END)
		ORDER BY created_at, id LIMIT $2`, orgID, maxEscalationRecipients)
	if err != nil {
		return nil, fmt.Errorf("intents: lead recipients: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, fmt.Errorf("intents: lead recipients: %w", err)
	}
	return ids, nil
}

// maxEscalationRecipients bounds the notices one escalation writes.
const maxEscalationRecipients = 50

// notify writes the notices a resolution promises: a watcher tells the
// matched intent's owner and live session, and an escalation tells the
// org's leads (or its admins, when it has no leads).
func notify(ctx context.Context, tx pgx.Tx, now time.Time, caller auth.Principal, project projects.Project,
	id uuid.UUID, row intentRow, top *Candidate) error {
	if row.resolution == nil {
		return nil
	}
	payload := map[string]any{
		"intent_id": id, "matched_intent_id": top.IntentID, "project_id": project.ID,
		"by": caller.Handle, "class": row.class,
	}
	switch *row.resolution {
	case domain.ResolutionJoinAsWatcher:
		if top.SessionID != nil {
			if err := notices.Insert(ctx, tx, now, *top.SessionID, domain.NoticeIntentWatcher, "", payload); err != nil {
				return err
			}
		}
		return notices.InsertUser(ctx, tx, now, top.userID, domain.NoticeIntentWatcher, payload)
	case domain.ResolutionEscalate:
		ids, err := leads(ctx, tx, project.OrgID)
		if err != nil {
			return err
		}
		for _, u := range ids {
			if err := notices.InsertUser(ctx, tx, now, u, domain.NoticeIntentEscalated, payload); err != nil {
				return err
			}
		}
	}
	return nil
}
