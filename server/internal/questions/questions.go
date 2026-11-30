// SPDX-License-Identifier: Apache-2.0

package questions

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"zentri.dev/zentri/server/internal/clock"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/intents"
	"zentri.dev/zentri/server/internal/notify"
	"zentri.dev/zentri/server/internal/store"
)

// Limits from ADR-0009, section 1.
const (
	MaxTextBytes      = 1 << 10
	MaxContextBytes   = 2 << 10
	MaxOptions        = 6
	MaxOptionBytes    = 200
	MaxAnswerBytes    = 2 << 10
	MaxOpenPerSession = 10
	DefaultListLimit  = 50
	MaxListLimit      = 200
)

// Deadlines are how long after the ask each sweep step falls due.
type Deadlines struct {
	Remind, Escalate, Expire time.Duration
}

// The deadlines by blocking (ADR-0009, section 1.4).
var (
	BlockingDeadlines = Deadlines{Remind: 15 * time.Minute, Escalate: time.Hour, Expire: 24 * time.Hour}
	WaitingDeadlines  = Deadlines{Remind: 4 * time.Hour, Escalate: 24 * time.Hour, Expire: 7 * 24 * time.Hour}
)

// DeadlinesFor returns the deadlines of a blocking or non-blocking question.
func DeadlinesFor(blocking bool) Deadlines {
	if blocking {
		return BlockingDeadlines
	}
	return WaitingDeadlines
}

// Phraser rewrites a question for a plain reader. modelclient.LLM satisfies
// it. Any error keeps the template.
type Phraser interface {
	Phrase(ctx context.Context, question, background string) (string, error)
}

// DefaultPhraseTimeout bounds the phrase call, so an ask stays far inside
// the server's 30 s write timeout.
const DefaultPhraseTimeout = 5 * time.Second

// Config wires the service.
type Config struct {
	// Intents embeds questions and holds each project's thresholds. It is
	// required.
	Intents *intents.Service
	// Phraser is optional. Without one every question uses the template.
	Phraser Phraser
	// Notifier hands committed notices to external channels. It is optional.
	Notifier *notify.Notifier
	// PhraseTimeout bounds one phrase call. Zero means DefaultPhraseTimeout.
	PhraseTimeout time.Duration
}

// Service asks, answers, lists, and sweeps questions.
type Service struct {
	db            store.DB
	clock         clock.Clock
	intents       *intents.Service
	phraser       Phraser
	notifier      *notify.Notifier
	phraseTimeout time.Duration
	log           *slog.Logger
}

// NewService returns a questions service.
func NewService(db store.DB, c clock.Clock, cfg Config, log *slog.Logger) *Service {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	if cfg.PhraseTimeout <= 0 {
		cfg.PhraseTimeout = DefaultPhraseTimeout
	}
	return &Service{db: db, clock: c, intents: cfg.Intents, phraser: cfg.Phraser, notifier: cfg.Notifier,
		phraseTimeout: cfg.PhraseTimeout, log: log}
}

// UserRef names a person.
type UserRef struct {
	ID     uuid.UUID `json:"id"`
	Handle string    `json:"handle"`
}

// ReusedFrom is the person's answer a reused answer copies.
type ReusedFrom struct {
	AnswerID   uuid.UUID `json:"answer_id"`
	QuestionID uuid.UUID `json:"question_id"`
	Similarity float64   `json:"similarity"`
}

// Answer is the one answer a question takes.
type Answer struct {
	ID         uuid.UUID           `json:"id"`
	Source     domain.AnswerSource `json:"source"`
	AnsweredBy *UserRef            `json:"answered_by,omitempty"`
	// Option is the chosen option, numbered from 1.
	Option     *int        `json:"option,omitempty"`
	Text       string      `json:"text"`
	Redacted   bool        `json:"redacted"`
	ReusedFrom *ReusedFrom `json:"reused_from,omitempty"`
	CreatedAt  time.Time   `json:"created_at"`
}

// Question is a question with its answer, if any.
type Question struct {
	ID        uuid.UUID             `json:"id"`
	OrgID     uuid.UUID             `json:"-"`
	ProjectID uuid.UUID             `json:"project_id"`
	SessionID uuid.UUID             `json:"session_id"`
	IntentID  *uuid.UUID            `json:"intent_id"`
	Kind      domain.QuestionKind   `json:"kind"`
	Status    domain.QuestionStatus `json:"status"`
	Blocking  bool                  `json:"blocking"`
	// Text, Context, and Options are the agent's words after the secret
	// scan. They are the record.
	Text    string   `json:"text"`
	Context string   `json:"context,omitempty"`
	Options []string `json:"options"`
	// PhrasedText is what the recipient reads first. It is never the record.
	PhrasedText string            `json:"phrased_text"`
	PhrasedFor  domain.SkillLevel `json:"phrased_for"`
	PhrasedBy   domain.PhrasedBy  `json:"phrased_by"`
	Redacted    bool              `json:"redacted"`
	AskedBy     UserRef           `json:"asked_by"`
	Recipient   UserRef           `json:"recipient"`
	AnswerFloor domain.Role       `json:"answer_floor"`
	CreatedAt   time.Time         `json:"created_at"`
	RemindAt    time.Time         `json:"remind_at"`
	EscalateAt  time.Time         `json:"escalate_at"`
	ExpireAt    time.Time         `json:"expire_at"`
	ClosedAt    *time.Time        `json:"closed_at,omitempty"`
	Answer      *Answer           `json:"answer,omitempty"`
}
