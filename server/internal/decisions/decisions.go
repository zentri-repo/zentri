// SPDX-License-Identifier: Apache-2.0

package decisions

import (
	"log/slog"
	"time"

	"github.com/google/uuid"

	"zentri.dev/zentri/server/internal/clock"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/intents"
	"zentri.dev/zentri/server/internal/notify"
	"zentri.dev/zentri/server/internal/store"
)

// Limits on a decision and on search.
const (
	MaxTitleBytes   = 200
	MaxFieldBytes   = 4 << 10
	MaxCommentBytes = 1 << 10
	MaxQueryBytes   = 1 << 10
	// MaxPendingPerSession bounds the high-risk decisions one session may
	// have waiting for review, so one agent cannot flood the leads.
	MaxPendingPerSession = 10
	DefaultSearchLimit   = 10
	MaxSearchLimit       = 50
	// RemindAfter is how long a proposed decision waits before the leads
	// are reminded, once.
	RemindAfter = 24 * time.Hour
)

// Config holds the services a decision service uses.
type Config struct {
	// Intents embeds decisions and queries with the intent pipeline's model.
	Intents *intents.Service
	// Notifier hands committed notices to the external channels. Nil sends
	// nothing beyond the in-app notices.
	Notifier *notify.Notifier
}

// Service proposes, reviews, searches, and reminds decisions.
type Service struct {
	db       store.DB
	clock    clock.Clock
	intents  *intents.Service
	notifier *notify.Notifier
	log      *slog.Logger
}

// NewService returns a decision service. A nil log discards.
func NewService(db store.DB, c clock.Clock, cfg Config, log *slog.Logger) *Service {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Service{db: db, clock: c, intents: cfg.Intents, notifier: cfg.Notifier, log: log}
}

// UserRef names a user.
type UserRef struct {
	ID     uuid.UUID `json:"id"`
	Handle string    `json:"handle"`
}

// Review is the one review a decision takes. It never changes.
type Review struct {
	ID        uuid.UUID      `json:"id"`
	Reviewer  UserRef        `json:"reviewer"`
	Verdict   domain.Verdict `json:"verdict"`
	Comment   string         `json:"comment,omitempty"`
	Redacted  bool           `json:"redacted"`
	CreatedAt time.Time      `json:"created_at"`
}

// Decision is a decision record with its review.
type Decision struct {
	ID        uuid.UUID  `json:"id"`
	OrgID     uuid.UUID  `json:"-"`
	ProjectID uuid.UUID  `json:"project_id"`
	SessionID uuid.UUID  `json:"session_id"`
	IntentID  *uuid.UUID `json:"intent_id"`
	// ProposedBy owns the proposing session. They never review it.
	ProposedBy   UserRef               `json:"proposed_by"`
	Title        string                `json:"title"`
	Context      string                `json:"context"`
	Decision     string                `json:"decision"`
	Consequences string                `json:"consequences"`
	Alternatives string                `json:"alternatives,omitempty"`
	Risk         domain.Risk           `json:"risk"`
	RiskStated   domain.Risk           `json:"risk_stated"`
	RiskReason   string                `json:"risk_reason,omitempty"`
	Status       domain.DecisionStatus `json:"status"`
	Supersedes   *uuid.UUID            `json:"supersedes"`
	Redacted     bool                  `json:"redacted"`
	CreatedAt    time.Time             `json:"created_at"`
	DecidedAt    *time.Time            `json:"decided_at,omitempty"`
	Review       *Review               `json:"review,omitempty"`
	// Score is the search similarity to the query. Search only.
	Score *float64 `json:"score,omitempty"`
}
