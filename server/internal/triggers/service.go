// SPDX-License-Identifier: Apache-2.0

// Package triggers registers intents when something happens: a cron
// schedule comes due, a signed webhook arrives, or a message lands in a
// Slack channel (ADR-0021). Every firing goes through the intents service
// as the trigger's owner, so it is deduplicated like any request, and it is
// always stored queued: nothing a trigger registers starts an agent by
// itself.
package triggers

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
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
	"zentri.dev/zentri/server/internal/store"
)

// Registrar registers an intent. *intents.Service satisfies it.
type Registrar interface {
	Register(ctx context.Context, caller auth.Principal, project projects.Project, in intents.RegisterInput) (intents.RegisterResult, error)
}

// Projects loads a project. *projects.Service satisfies it.
type Projects interface {
	Get(ctx context.Context, id uuid.UUID) (projects.Project, error)
}

// Dispatcher auto-dispatches a trigger's new queued intent when the
// project lists the trigger (ADR-0019). *runners.Service satisfies it.
type Dispatcher interface {
	AutoDispatch(ctx context.Context, in intents.Intent, triggerID uuid.UUID) (bool, error)
}

// Service owns triggers and their events.
type Service struct {
	db       store.DB
	clock    clock.Clock
	intents  Registrar
	projects Projects
	// sealer seals webhook keys. Without it, webhook triggers cannot be
	// created and existing ones refuse every delivery.
	sealer *intents.Sealer
	// dispatcher is nil until SetDispatcher; then new queued intents of
	// listed triggers go to a runner with no person.
	dispatcher Dispatcher
	log        *slog.Logger
}

// SetDispatcher turns on auto-dispatch. Call it before serving.
func (s *Service) SetDispatcher(d Dispatcher) { s.dispatcher = d }

// NewService returns a trigger service. sealer may be nil.
func NewService(db store.DB, c clock.Clock, reg Registrar, ps Projects, sealer *intents.Sealer, log *slog.Logger) *Service {
	return &Service{db: db, clock: c, intents: reg, projects: ps, sealer: sealer, log: log}
}

// Trigger is a stored trigger. It never carries the webhook key.
type Trigger struct {
	ID           uuid.UUID          `json:"id"`
	ProjectID    uuid.UUID          `json:"project_id"`
	Kind         domain.TriggerKind `json:"kind"`
	Name         string             `json:"name"`
	Prompt       string             `json:"prompt"`
	OwnerID      uuid.UUID          `json:"owner_id"`
	OwnerHandle  string             `json:"owner_handle"`
	Enabled      bool               `json:"enabled"`
	MaxPerHour   int                `json:"max_per_hour"`
	Schedule     *string            `json:"schedule,omitempty"`
	NextRunAt    *time.Time         `json:"next_run_at,omitempty"`
	SlackChannel *string            `json:"slack_channel,omitempty"`
	Events       []string           `json:"events"`
	Labels       []string           `json:"labels"`
	// WebhookPath is where a webhook trigger takes deliveries.
	WebhookPath string    `json:"webhook_path,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`

	orgID  uuid.UUID
	sealed []byte
}

// Resource is the trigger as the authorizer sees it.
func (t Trigger) Resource() auth.Resource {
	return auth.Resource{OrgID: t.orgID, ProjectID: t.ProjectID}
}

// Event is one delivery to a trigger and what it did.
type Event struct {
	ID         uuid.UUID             `json:"id"`
	DeliveryID string                `json:"delivery_id"`
	Outcome    domain.TriggerOutcome `json:"outcome"`
	Reason     *string               `json:"reason,omitempty"`
	IntentID   *uuid.UUID            `json:"intent_id,omitempty"`
	CreatedAt  time.Time             `json:"created_at"`
}

// Limits on what a lead may store.
const (
	MaxPromptBytes    = 8 << 10
	maxFilterItems    = 20
	maxFilterBytes    = 100
	defaultMaxPerHour = 20
	maxMaxPerHour     = 1000
	secretBytes       = 32
	// recentEvents is how many events a trigger read returns.
	recentEvents = 20
)

// Reasons a firing was skipped. They are fixed words, never text from the
// event.
const (
	ReasonDisabled      = "disabled"
	ReasonFiltered      = "filtered"
	ReasonOwnRun        = "own_run"
	ReasonRateLimited   = "rate_limited"
	ReasonOwnerNotLead  = "owner_not_lead"
	ReasonEmptyText     = "empty_text"
	ReasonPromptInvalid = "prompt_invalid"
)

var (
	nameFormat    = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)
	channelFormat = regexp.MustCompile(`^[CG][A-Z0-9]{2,20}$`)
	tsFormat      = regexp.MustCompile(`^[0-9]{1,12}\.[0-9]{1,8}$`)

	errDataKeyRequired = apperr.Conflict("data_key_required",
		"webhook triggers need the coordinator's data key; set ZENTRI_DATA_KEY_FILE")
	errNameTaken = apperr.Conflict("trigger_name_taken", "the project already has a trigger with this name")
)

// CreateInput is a new trigger as a lead writes it.
type CreateInput struct {
	Kind         domain.TriggerKind `json:"kind"`
	Name         string             `json:"name"`
	Prompt       string             `json:"prompt"`
	Schedule     *string            `json:"schedule"`
	SlackChannel *string            `json:"slack_channel"`
	Events       []string           `json:"events"`
	Labels       []string           `json:"labels"`
	MaxPerHour   *int               `json:"max_per_hour"`
	Enabled      *bool              `json:"enabled"`
}

// UpdateInput changes a trigger. A nil field keeps its value.
type UpdateInput struct {
	Prompt     *string   `json:"prompt"`
	Enabled    *bool     `json:"enabled"`
	Schedule   *string   `json:"schedule"`
	Events     *[]string `json:"events"`
	Labels     *[]string `json:"labels"`
	MaxPerHour *int      `json:"max_per_hour"`
	RotateKey  bool      `json:"rotate_signing_key"`
}

// Saved is a trigger after a write. SigningKey is the webhook key in hex, only
// when the write made one: it is shown once and never again.
type Saved struct {
	Trigger
	SigningKey string `json:"signing_key,omitempty"`
}

func validPrompt(p string) error {
	if len(p) > MaxPromptBytes {
		return apperr.Invalid(fmt.Sprintf("prompt is longer than %d bytes", MaxPromptBytes))
	}
	if err := intents.ValidatePrompt(p); err != nil {
		return apperr.Invalid(err.Error())
	}
	return nil
}

func validFilter(name string, vs []string) ([]string, error) {
	if len(vs) > maxFilterItems {
		return nil, apperr.Invalid(fmt.Sprintf("%s holds more than %d items", name, maxFilterItems))
	}
	out := make([]string, 0, len(vs))
	for _, v := range vs {
		v = strings.TrimSpace(v)
		if v == "" || len(v) > maxFilterBytes || strings.ContainsAny(v, "\x00\n\r") {
			return nil, apperr.Invalid(fmt.Sprintf("%s items must be 1 to %d bytes on one line", name, maxFilterBytes))
		}
		out = append(out, v)
	}
	return out, nil
}

func validMax(n *int) (int, error) {
	if n == nil {
		return defaultMaxPerHour, nil
	}
	if *n < 1 || *n > maxMaxPerHour {
		return 0, apperr.Invalid(fmt.Sprintf("max_per_hour must be from 1 to %d", maxMaxPerHour))
	}
	return *n, nil
}

func (s *Service) nextRun(expr string) (time.Time, error) {
	sched, err := ParseSchedule(expr)
	if err != nil {
		return time.Time{}, apperr.Invalid("schedule: " + err.Error())
	}
	next, _ := sched.Next(s.clock.Now())
	return next, nil
}

func (s *Service) newSecret(projectID, id uuid.UUID) (string, []byte, error) {
	if s.sealer == nil {
		return "", nil, errDataKeyRequired
	}
	key := make([]byte, secretBytes)
	if _, err := rand.Read(key); err != nil {
		return "", nil, err
	}
	text := hex.EncodeToString(key)
	// The sender signs with the hex text as its key, as GitHub does with the
	// secret a person pastes, so the sealed value is that text.
	sealed, err := s.sealer.SealTriggerSecret(projectID, id, []byte(text))
	return text, sealed, err
}

// Create stores a new trigger owned by the caller.
func (s *Service) Create(ctx context.Context, caller auth.Principal, project projects.Project, in CreateInput) (Saved, error) {
	if !in.Kind.Valid() {
		return Saved{}, apperr.Invalid("kind must be schedule, webhook, or slack")
	}
	if !nameFormat.MatchString(in.Name) {
		return Saved{}, apperr.Invalid("name must be 1 to 63 of a-z, 0-9, '.', '_', '-', starting with a letter or digit")
	}
	if err := validPrompt(in.Prompt); err != nil {
		return Saved{}, err
	}
	maxPerHour, err := validMax(in.MaxPerHour)
	if err != nil {
		return Saved{}, err
	}
	enabled := in.Enabled == nil || *in.Enabled
	id := store.NewID()
	out := Saved{}
	var next *time.Time
	var sealed []byte
	if (in.Schedule != nil) != (in.Kind == domain.TriggerSchedule) {
		return Saved{}, apperr.Invalid("schedule is required for a schedule trigger and refused for any other")
	}
	if (in.SlackChannel != nil) != (in.Kind == domain.TriggerSlack) {
		return Saved{}, apperr.Invalid("slack_channel is required for a slack trigger and refused for any other")
	}
	if (len(in.Events) > 0 || len(in.Labels) > 0) && in.Kind != domain.TriggerWebhook {
		return Saved{}, apperr.Invalid("events and labels filter webhook triggers only")
	}
	events, err := validFilter("events", in.Events)
	if err != nil {
		return Saved{}, err
	}
	labels, err := validFilter("labels", in.Labels)
	if err != nil {
		return Saved{}, err
	}
	switch in.Kind {
	case domain.TriggerSchedule:
		n, err := s.nextRun(*in.Schedule)
		if err != nil {
			return Saved{}, err
		}
		next = &n
	case domain.TriggerSlack:
		if !channelFormat.MatchString(*in.SlackChannel) {
			return Saved{}, apperr.Invalid("slack_channel must be a Slack channel ID, such as C0123ABCD")
		}
	case domain.TriggerWebhook:
		if out.SigningKey, sealed, err = s.newSecret(project.ID, id); err != nil {
			return Saved{}, err
		}
	}
	now := s.clock.Now()
	err = store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO triggers (id, project_id, kind, name, prompt, owner_id, enabled, max_per_hour, schedule,
				next_run_at, secret_sealed, slack_channel, events, labels, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $15)`,
			id, project.ID, string(in.Kind), in.Name, in.Prompt, caller.UserID, enabled, maxPerHour, in.Schedule,
			next, sealed, in.SlackChannel, events, labels, now)
		if store.UniqueViolation(err, "triggers_project_name_live") {
			return errNameTaken
		}
		if err != nil {
			return fmt.Errorf("triggers: insert: %w", err)
		}
		var l audit.Log
		l.Add(audit.Entry{At: now, Actor: caller.Actor(), Action: "trigger.create", ProjectID: &project.ID,
			TargetKind: "trigger", TargetID: id.String(),
			Detail: map[string]any{"kind": string(in.Kind), "name": in.Name, "enabled": enabled}})
		if err := l.Flush(ctx, tx); err != nil {
			return err
		}
		out.Trigger, err = get(ctx, tx, id)
		return err
	})
	if err != nil {
		return Saved{}, err
	}
	return out, nil
}

const columns = `t.id, t.project_id, t.kind, t.name, t.prompt, t.owner_id, u.handle, t.enabled, t.max_per_hour,
	t.schedule, t.next_run_at, t.slack_channel, t.events, t.labels, t.created_at, t.updated_at, p.org_id, t.secret_sealed`

const from = ` FROM triggers t JOIN users u ON u.id = t.owner_id JOIN projects p ON p.id = t.project_id `

func scan(row pgx.Row) (Trigger, error) {
	var t Trigger
	var kind string
	err := row.Scan(&t.ID, &t.ProjectID, &kind, &t.Name, &t.Prompt, &t.OwnerID, &t.OwnerHandle, &t.Enabled,
		&t.MaxPerHour, &t.Schedule, &t.NextRunAt, &t.SlackChannel, &t.Events, &t.Labels, &t.CreatedAt, &t.UpdatedAt,
		&t.orgID, &t.sealed)
	t.Kind = domain.TriggerKind(kind)
	if t.Kind == domain.TriggerWebhook {
		t.WebhookPath = "/v1/hooks/" + t.ID.String()
	}
	return t, err
}

func get(ctx context.Context, q store.Querier, id uuid.UUID) (Trigger, error) {
	t, err := scan(q.QueryRow(ctx, `SELECT `+columns+from+`WHERE t.id = $1 AND t.deleted_at IS NULL`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Trigger{}, apperr.NotFound("trigger")
	}
	return t, err
}

// Get returns a live trigger from any org. Callers authorize on Resource().
func (s *Service) Get(ctx context.Context, id uuid.UUID) (Trigger, error) { return get(ctx, s.db, id) }

// List returns a project's live triggers by name.
func (s *Service) List(ctx context.Context, projectID uuid.UUID) ([]Trigger, error) {
	rows, err := s.db.Query(ctx, `SELECT `+columns+from+`WHERE t.project_id = $1 AND t.deleted_at IS NULL ORDER BY t.name`, projectID)
	if err != nil {
		return nil, fmt.Errorf("triggers: list: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Trigger, error) { return scan(r) })
	if err != nil {
		return nil, fmt.Errorf("triggers: list: %w", err)
	}
	return out, nil
}

// Events returns a trigger's latest events, newest first.
func (s *Service) Events(ctx context.Context, id uuid.UUID) ([]Event, error) {
	rows, err := s.db.Query(ctx, `
		SELECT id, delivery_id, outcome, reason, intent_id, created_at FROM trigger_events
		WHERE trigger_id = $1 ORDER BY created_at DESC, id DESC LIMIT $2`, id, recentEvents)
	if err != nil {
		return nil, fmt.Errorf("triggers: events: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Event, error) {
		var e Event
		var outcome string
		err := r.Scan(&e.ID, &e.DeliveryID, &outcome, &e.Reason, &e.IntentID, &e.CreatedAt)
		e.Outcome = domain.TriggerOutcome(outcome)
		return e, err
	})
	if err != nil {
		return nil, fmt.Errorf("triggers: events: %w", err)
	}
	return out, nil
}

// Update changes a trigger. The caller becomes its owner, so the intents it
// registers from now on name the last person who changed what it does.
func (s *Service) Update(ctx context.Context, caller auth.Principal, t Trigger, in UpdateInput) (Saved, error) {
	out := Saved{}
	prompt, enabled, maxPerHour := t.Prompt, t.Enabled, t.MaxPerHour
	events, labels, schedule, next, sealed := t.Events, t.Labels, t.Schedule, t.NextRunAt, t.sealed
	changed := []string{}
	if in.Prompt != nil {
		if err := validPrompt(*in.Prompt); err != nil {
			return Saved{}, err
		}
		prompt, changed = *in.Prompt, append(changed, "prompt")
	}
	if in.MaxPerHour != nil {
		n, err := validMax(in.MaxPerHour)
		if err != nil {
			return Saved{}, err
		}
		maxPerHour, changed = n, append(changed, "max_per_hour")
	}
	if (in.Events != nil || in.Labels != nil) && t.Kind != domain.TriggerWebhook {
		return Saved{}, apperr.Invalid("events and labels filter webhook triggers only")
	}
	var err error
	if in.Events != nil {
		if events, err = validFilter("events", *in.Events); err != nil {
			return Saved{}, err
		}
		changed = append(changed, "events")
	}
	if in.Labels != nil {
		if labels, err = validFilter("labels", *in.Labels); err != nil {
			return Saved{}, err
		}
		changed = append(changed, "labels")
	}
	if in.Schedule != nil && t.Kind != domain.TriggerSchedule {
		return Saved{}, apperr.Invalid("only a schedule trigger has a schedule")
	}
	if in.Enabled != nil {
		enabled, changed = *in.Enabled, append(changed, "enabled")
	}
	if t.Kind == domain.TriggerSchedule && (in.Schedule != nil || (in.Enabled != nil && *in.Enabled && !t.Enabled)) {
		// A new schedule, or one turned back on, runs next from now: a
		// trigger never catches up on runs it missed.
		if in.Schedule != nil {
			schedule, changed = in.Schedule, append(changed, "schedule")
		}
		n, err := s.nextRun(*schedule)
		if err != nil {
			return Saved{}, err
		}
		next = &n
	}
	if in.RotateKey {
		if t.Kind != domain.TriggerWebhook {
			return Saved{}, apperr.Invalid("only a webhook trigger has a signing key")
		}
		if out.SigningKey, sealed, err = s.newSecret(t.ProjectID, t.ID); err != nil {
			return Saved{}, err
		}
		changed = append(changed, "signing_key")
	}
	now := s.clock.Now()
	err = store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE triggers SET prompt = $2, owner_id = $3, enabled = $4, max_per_hour = $5, schedule = $6,
				next_run_at = $7, secret_sealed = $8, events = $9, labels = $10, updated_at = $11
			WHERE id = $1 AND deleted_at IS NULL`,
			t.ID, prompt, caller.UserID, enabled, maxPerHour, schedule, next, sealed, events, labels, now)
		if err != nil {
			return fmt.Errorf("triggers: update: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return apperr.NotFound("trigger")
		}
		var l audit.Log
		l.Add(audit.Entry{At: now, Actor: caller.Actor(), Action: "trigger.update", ProjectID: &t.ProjectID,
			TargetKind: "trigger", TargetID: t.ID.String(),
			Detail: map[string]any{"changed": changed, "previous_owner_id": t.OwnerID.String()}})
		if err := l.Flush(ctx, tx); err != nil {
			return err
		}
		out.Trigger, err = get(ctx, tx, t.ID)
		return err
	})
	if err != nil {
		return Saved{}, err
	}
	return out, nil
}

// Delete retires a trigger. Its row and events stay, for the audit trail,
// and its name is free again.
func (s *Service) Delete(ctx context.Context, caller auth.Principal, t Trigger) error {
	now := s.clock.Now()
	return store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE triggers SET deleted_at = $2, enabled = false, updated_at = $2
			WHERE id = $1 AND deleted_at IS NULL`, t.ID, now)
		if err != nil {
			return fmt.Errorf("triggers: delete: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return apperr.NotFound("trigger")
		}
		var l audit.Log
		l.Add(audit.Entry{At: now, Actor: caller.Actor(), Action: "trigger.delete", ProjectID: &t.ProjectID,
			TargetKind: "trigger", TargetID: t.ID.String(), Detail: map[string]any{"name": t.Name}})
		return l.Flush(ctx, tx)
	})
}

// Fired is what one delivery did to one trigger.
type Fired struct {
	TriggerID uuid.UUID             `json:"trigger_id"`
	Outcome   domain.TriggerOutcome `json:"outcome"`
	Reason    string                `json:"reason,omitempty"`
	IntentID  *uuid.UUID            `json:"intent_id,omitempty"`
	// Duplicate is true when this delivery was handled before, and Outcome
	// is then what that first handling did.
	Duplicate bool `json:"duplicate,omitempty"`
}

// fire handles one delivery: it claims the delivery ID, applies skip (a
// reason found before firing) and the hourly cap, and registers the
// intent. A delivery seen before does nothing, unless it failed, and then
// it runs again.
func (s *Service) fire(ctx context.Context, t Trigger, deliveryID, text, skip string) (Fired, error) {
	out := Fired{TriggerID: t.ID}
	now := s.clock.Now()
	eventID := store.NewID()
	var claimed uuid.UUID
	err := s.db.QueryRow(ctx, `
		INSERT INTO trigger_events (id, trigger_id, delivery_id, outcome, created_at, updated_at)
		VALUES ($1, $2, $3, 'pending', $4, $4)
		ON CONFLICT ON CONSTRAINT trigger_events_delivery_unique DO UPDATE
			SET outcome = 'pending', reason = NULL, updated_at = EXCLUDED.updated_at
			WHERE trigger_events.outcome = 'failed'
		RETURNING id`, eventID, t.ID, deliveryID, now).Scan(&claimed)
	if errors.Is(err, pgx.ErrNoRows) {
		var outcome string
		var reason *string
		if err := s.db.QueryRow(ctx, `SELECT outcome, reason, intent_id FROM trigger_events
			WHERE trigger_id = $1 AND delivery_id = $2`, t.ID, deliveryID).Scan(&outcome, &reason, &out.IntentID); err != nil {
			return Fired{}, fmt.Errorf("triggers: read delivery: %w", err)
		}
		out.Outcome, out.Duplicate = domain.TriggerOutcome(outcome), true
		if reason != nil {
			out.Reason = *reason
		}
		return out, nil
	}
	if err != nil {
		return Fired{}, fmt.Errorf("triggers: claim delivery: %w", err)
	}

	out.Outcome, out.Reason = s.register(ctx, t, claimed, text, skip, now, &out.IntentID)
	var reason *string
	if out.Reason != "" {
		reason = &out.Reason
	}
	if _, err := s.db.Exec(ctx, `UPDATE trigger_events SET outcome = $2, reason = $3, intent_id = $4, updated_at = $5
		WHERE id = $1`, claimed, string(out.Outcome), reason, out.IntentID, s.clock.Now()); err != nil {
		return Fired{}, fmt.Errorf("triggers: record delivery: %w", err)
	}
	if out.Outcome == domain.TriggerFailed {
		s.log.Warn("trigger failed", "trigger_id", t.ID, "event_id", claimed, "reason", out.Reason)
	}
	return out, nil
}

// register decides one claimed delivery, and returns its outcome and the
// reason, both fixed words.
func (s *Service) register(ctx context.Context, t Trigger, eventID uuid.UUID, text, skip string, now time.Time,
	intentID **uuid.UUID) (domain.TriggerOutcome, string) {
	if skip != "" {
		return domain.TriggerSkipped, skip
	}
	if !t.Enabled {
		return domain.TriggerSkipped, ReasonDisabled
	}
	var recent int
	if err := s.db.QueryRow(ctx, `
		SELECT count(*) FROM trigger_events
		WHERE trigger_id = $1 AND id <> $2 AND created_at > $3 AND outcome IN ('pending', 'registered', 'joined')`,
		t.ID, eventID, now.Add(-time.Hour)).Scan(&recent); err != nil {
		return domain.TriggerFailed, "store"
	}
	if recent >= t.MaxPerHour {
		return domain.TriggerSkipped, ReasonRateLimited
	}
	var handle, role string
	if err := s.db.QueryRow(ctx, `SELECT handle, role FROM users WHERE id = $1`, t.OwnerID).Scan(&handle, &role); err != nil {
		return domain.TriggerFailed, "store"
	}
	// The owner must still be allowed to define the trigger.
	if !domain.Role(role).AtLeast(domain.RoleLead) {
		return domain.TriggerSkipped, ReasonOwnerNotLead
	}
	project, err := s.projects.Get(ctx, t.ProjectID)
	if err != nil {
		return domain.TriggerFailed, "store"
	}
	p := prompt(t.Prompt, string(t.Kind), text)
	if t.Kind == domain.TriggerSlack && strings.TrimSpace(text) == "" {
		return domain.TriggerSkipped, ReasonEmptyText
	}
	if intents.ValidatePrompt(p) != nil {
		return domain.TriggerSkipped, ReasonPromptInvalid
	}
	owner := auth.Principal{Kind: domain.TokenUser, OrgID: project.OrgID, UserID: t.OwnerID, Handle: handle,
		Role: domain.Role(role), Via: auth.ViaTrigger}
	id := t.ID
	res, err := s.intents.Register(ctx, owner, project, intents.RegisterInput{Input: intents.Input{Prompt: p}, TriggerID: &id})
	if err != nil {
		if ae, ok := apperr.As(err); ok {
			return domain.TriggerFailed, ae.Code
		}
		return domain.TriggerFailed, "register"
	}
	if !res.Registered {
		return domain.TriggerSkipped, res.Reason
	}
	*intentID = &res.Intent.ID
	if s.dispatcher != nil && res.Intent.Status == domain.IntentQueued {
		// A failed auto-dispatch leaves the intent queued for a person.
		if _, err := s.dispatcher.AutoDispatch(ctx, *res.Intent, t.ID); err != nil {
			s.log.Warn("trigger auto-dispatch", "trigger_id", t.ID, "intent_id", res.Intent.ID, "error", err)
		}
	}
	switch res.Intent.Status {
	case domain.IntentMerged, domain.IntentWatching:
		return domain.TriggerJoined, ""
	}
	return domain.TriggerRegistered, ""
}

// Webhook errors. Each is the same for every trigger, so a sender learns
// nothing about triggers it holds no key for.
var (
	errDeliveryID = apperr.Invalid("a webhook needs an X-GitHub-Delivery or X-Zentri-Delivery header of 1 to 200 bytes")
	errNoKey      = apperr.Conflict("trigger_secret_unavailable", "the coordinator cannot open this trigger's secret")
)

// Webhook handles one delivery to a webhook trigger. The body must carry a
// valid HMAC-SHA256 signature under the trigger's key, and a delivery ID
// that the trigger has not taken before.
func (s *Service) Webhook(ctx context.Context, id uuid.UUID, h http.Header, body []byte) (Fired, error) {
	t, err := get(ctx, s.db, id)
	if err != nil {
		return Fired{}, err
	}
	if t.Kind != domain.TriggerWebhook {
		return Fired{}, apperr.NotFound("trigger")
	}
	if s.sealer == nil {
		return Fired{}, errNoKey
	}
	key, err := s.sealer.OpenTriggerSecret(t.ProjectID, t.ID, t.sealed)
	if err != nil {
		s.log.Warn("trigger secret does not decrypt", "trigger_id", t.ID)
		return Fired{}, errNoKey
	}
	if !VerifySignature(key, body, header(h, signatureHeaders)) {
		return Fired{}, apperr.Unauthenticated()
	}
	delivery := header(h, deliveryHeaders)
	if delivery == "" || len(delivery) > 200 {
		return Fired{}, errDeliveryID
	}
	name := clip(header(h, eventHeaders), maxFilterBytes)
	e := parseEvent(name, body)
	skip := ""
	switch {
	case e.ownRun != "":
		skip = ReasonOwnRun
	case !matches(t.Events, t.Labels, e):
		skip = ReasonFiltered
	}
	return s.fire(ctx, t, "webhook:"+delivery, e.text, skip)
}

// SlackMessage is a message the bot saw in a channel.
type SlackMessage struct {
	Channel string `json:"channel"`
	TS      string `json:"ts"`
	Text    string `json:"text"`
}

// Slack fires every Slack trigger of the org on the message's channel. A
// channel with none fires nothing.
func (s *Service) Slack(ctx context.Context, orgID uuid.UUID, m SlackMessage) ([]Fired, error) {
	if !channelFormat.MatchString(m.Channel) || !tsFormat.MatchString(m.TS) {
		return nil, apperr.Invalid("channel must be a Slack channel ID and ts a Slack message timestamp")
	}
	rows, err := s.db.Query(ctx, `SELECT `+columns+from+`
		WHERE p.org_id = $1 AND t.kind = 'slack' AND t.slack_channel = $2 AND t.deleted_at IS NULL
		ORDER BY t.id`, orgID, m.Channel)
	if err != nil {
		return nil, fmt.Errorf("triggers: slack: %w", err)
	}
	ts, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Trigger, error) { return scan(r) })
	if err != nil {
		return nil, fmt.Errorf("triggers: slack: %w", err)
	}
	text := clip(m.Text, maxEventTextBytes)
	skip := ""
	if strings.Contains(m.Text, ReportMarker) {
		skip = ReasonOwnRun
	}
	out := make([]Fired, 0, len(ts))
	for _, t := range ts {
		f, err := s.fire(ctx, t, "slack:"+m.TS, text, skip)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, nil
}

// dueBatch bounds the schedules one pass fires.
const dueBatch = 50

// RunOnce fires every schedule that is due. Each due trigger first moves its
// next run past now with a guarded update, so when several coordinators
// share the database only one of them fires it, and a missed run is not
// made up. It returns how many it fired.
func (s *Service) RunOnce(ctx context.Context) (int, error) {
	now := s.clock.Now()
	rows, err := s.db.Query(ctx, `SELECT `+columns+from+`
		WHERE t.kind = 'schedule' AND t.enabled AND t.deleted_at IS NULL AND t.next_run_at <= $1
		ORDER BY t.next_run_at LIMIT $2`, now, dueBatch)
	if err != nil {
		return 0, fmt.Errorf("triggers: due: %w", err)
	}
	due, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Trigger, error) { return scan(r) })
	if err != nil {
		return 0, fmt.Errorf("triggers: due: %w", err)
	}
	fired := 0
	for _, t := range due {
		sched, err := ParseSchedule(*t.Schedule)
		if err != nil {
			s.log.Error("stored schedule does not parse", "trigger_id", t.ID)
			continue
		}
		next, _ := sched.Next(now)
		tag, err := s.db.Exec(ctx, `UPDATE triggers SET next_run_at = $3
			WHERE id = $1 AND next_run_at = $2 AND enabled AND deleted_at IS NULL`, t.ID, *t.NextRunAt, next)
		if err != nil {
			return fired, fmt.Errorf("triggers: advance: %w", err)
		}
		if tag.RowsAffected() == 0 {
			continue // Another coordinator took it, or a lead changed it.
		}
		if _, err := s.fire(ctx, t, "schedule:"+t.NextRunAt.UTC().Format(time.RFC3339), "", ""); err != nil {
			return fired, err
		}
		fired++
	}
	return fired, nil
}

// Run fires due schedules every interval until ctx ends.
func (s *Service) Run(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			n, err := s.RunOnce(ctx)
			if err != nil && ctx.Err() == nil {
				s.log.Error("trigger schedules", "error", err)
			}
			if n > 0 {
				s.log.Info("trigger schedules", "fired", n)
			}
		}
	}
}
