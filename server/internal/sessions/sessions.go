// SPDX-License-Identifier: Apache-2.0

// Package sessions runs the session lifecycle: creation with a session
// token, the state machine, heartbeats, and the sweeper that abandons
// sessions whose agent stopped answering (ADR-0005).
package sessions

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/audit"
	"zentri.dev/zentri/server/internal/auth"
	"zentri.dev/zentri/server/internal/claims"
	"zentri.dev/zentri/server/internal/clock"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/notices"
	"zentri.dev/zentri/server/internal/oneline"
	"zentri.dev/zentri/server/internal/store"
	"zentri.dev/zentri/server/internal/telemetry"
)

// transitions is the state machine. Terminal states have no way out.
var transitions = map[domain.SessionStatus][]domain.SessionStatus{
	domain.SessionStarting:     {domain.SessionRunning, domain.SessionFailed, domain.SessionAbandoned},
	domain.SessionRunning:      {domain.SessionWaitingHuman, domain.SessionIdle, domain.SessionDone, domain.SessionFailed, domain.SessionAbandoned},
	domain.SessionWaitingHuman: {domain.SessionRunning, domain.SessionDone, domain.SessionFailed, domain.SessionAbandoned},
	domain.SessionIdle:         {domain.SessionRunning, domain.SessionDone, domain.SessionFailed, domain.SessionAbandoned},
}

// CanTransition reports whether a session may move from one state to
// another.
func CanTransition(from, to domain.SessionStatus) bool {
	return slices.Contains(transitions[from], to)
}

// Session is the full view of a session.
type Session struct {
	ID         uuid.UUID            `json:"id"`
	ProjectID  uuid.UUID            `json:"project_id"`
	UserID     uuid.UUID            `json:"user_id"`
	UserHandle string               `json:"user_handle"`
	IntentID   *uuid.UUID           `json:"intent_id"`
	Status     domain.SessionStatus `json:"status"`
	// Activity is what the agent last said it is doing, one line. It is
	// null until a heartbeat sets it.
	Activity        *string    `json:"activity"`
	CreatedAt       time.Time  `json:"created_at"`
	LastHeartbeatAt time.Time  `json:"last_heartbeat_at"`
	EndedAt         *time.Time `json:"ended_at"`
	// Run is set for a session a runner leased (ADR-0019).
	Run *Run `json:"run,omitempty"`

	orgID uuid.UUID
}

// Run is what a runner session records: the runner, the agent, the
// provider it used, and its wall-clock deadline.
type Run struct {
	RunnerID     uuid.UUID           `json:"runner_id"`
	Agent        domain.AgentKind    `json:"agent"`
	ProviderName string              `json:"provider_name"`
	ProviderKind domain.ProviderKind `json:"provider_kind"`
	DeadlineAt   time.Time           `json:"deadline_at"`
}

// Summary is what one session sees of another session (ADR-0003).
type Summary struct {
	ID         uuid.UUID            `json:"id"`
	ProjectID  uuid.UUID            `json:"project_id"`
	UserHandle string               `json:"user_handle"`
	Status     domain.SessionStatus `json:"status"`
	Activity   *string              `json:"activity"`
}

// Summary returns the reduced view.
func (s Session) Summary() Summary {
	return Summary{ID: s.ID, ProjectID: s.ProjectID, UserHandle: s.UserHandle, Status: s.Status, Activity: s.Activity}
}

// MaxActivity bounds a session's activity line, in characters.
const MaxActivity = 120

// Resource is the session as the authorizer sees it.
func (s Session) Resource() auth.Resource {
	return auth.Resource{OrgID: s.orgID, ProjectID: s.ProjectID, SessionID: s.ID, OwnerUserID: s.UserID}
}

// AbandonAfter is how long a session may go without a heartbeat before the
// sweeper abandons it. Silence counts from the last heartbeat or from when
// the service started, whichever is later, so a coordinator that was down
// does not abandon sessions whose heartbeats it could not receive.
const AbandonAfter = 10 * time.Minute

// RunnerAbandonAfter is the silence that abandons a runner session, which
// heartbeats every minute. A runner session past its deadline is abandoned
// too (ADR-0019, section 4).
const RunnerAbandonAfter = 3 * time.Minute

// Service runs sessions.
type Service struct {
	db      store.DB
	clock   clock.Clock
	claims  *claims.Service
	metrics *telemetry.Metrics
	log     *slog.Logger
	// startedAt is when this service started, read from the clock.
	startedAt time.Time
}

// NewService returns a session service. Its start time is the clock's now.
func NewService(db store.DB, c clock.Clock, cl *claims.Service, m *telemetry.Metrics, log *slog.Logger) *Service {
	return &Service{db: db, clock: c, claims: cl, metrics: m, log: log, startedAt: c.Now()}
}

const columns = `s.id, s.project_id, s.user_id, u.handle, s.intent_id, s.status, s.activity,
	s.created_at, s.last_heartbeat_at, s.ended_at, p.org_id,
	s.runner_id, s.agent, s.provider_name, s.provider_kind, s.deadline_at`

const from = ` FROM sessions s JOIN users u ON u.id = s.user_id JOIN projects p ON p.id = s.project_id `

func scan(row pgx.Row) (Session, error) {
	var s Session
	var status string
	var runnerID *uuid.UUID
	var agent, provider, kind *string
	var deadline *time.Time
	err := row.Scan(&s.ID, &s.ProjectID, &s.UserID, &s.UserHandle, &s.IntentID, &status, &s.Activity,
		&s.CreatedAt, &s.LastHeartbeatAt, &s.EndedAt, &s.orgID,
		&runnerID, &agent, &provider, &kind, &deadline)
	s.Status = domain.SessionStatus(status)
	if err == nil && runnerID != nil && agent != nil && provider != nil && kind != nil && deadline != nil {
		s.Run = &Run{RunnerID: *runnerID, Agent: domain.AgentKind(*agent), ProviderName: *provider,
			ProviderKind: domain.ProviderKind(*kind), DeadlineAt: *deadline}
	}
	return s, err
}

// Created is a new session and its token. The token is shown only here.
type Created struct {
	Session   Session        `json:"session"`
	Token     string         `json:"token"`
	TokenInfo auth.TokenInfo `json:"token_info"`
}

// Create starts a session for a user in a project and issues its token.
func (s *Service) Create(ctx context.Context, actor audit.Actor, orgID, userID, projectID uuid.UUID) (Created, error) {
	var out Created
	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		var l audit.Log
		var err error
		if out, err = CreateTx(ctx, tx, &l, actor, s.clock.Now(), orgID, userID, projectID, nil); err != nil {
			return err
		}
		return l.Flush(ctx, tx)
	})
	return out, err
}

// CreateTx starts a session inside tx, optionally for an intent. The intents
// service calls it in the transaction that registers the intent, so a
// registration that wins gets its session and one that loses gets none.
func CreateTx(ctx context.Context, tx pgx.Tx, l *audit.Log, actor audit.Actor, now time.Time, orgID, userID, projectID uuid.UUID, intentID *uuid.UUID) (Created, error) {
	id := store.NewID()
	if _, err := tx.Exec(ctx, `
		INSERT INTO sessions (id, project_id, user_id, intent_id, status, created_at, last_heartbeat_at)
		VALUES ($1, $2, $3, $4, 'starting', $5, $5)`, id, projectID, userID, intentID, now); err != nil {
		return Created{}, fmt.Errorf("sessions: insert: %w", err)
	}
	detail := map[string]any{"user_id": userID.String()}
	if intentID != nil {
		detail["intent_id"] = intentID.String()
	}
	l.Add(audit.Entry{At: now, Actor: actor, Action: "session.create", ProjectID: &projectID,
		TargetKind: "session", TargetID: id.String(), Detail: detail})
	sec, info, err := auth.IssueSessionToken(ctx, tx, l, actor, now, orgID, userID, id, projectID)
	if err != nil {
		return Created{}, err
	}
	sess, err := scan(tx.QueryRow(ctx, `SELECT `+columns+from+`WHERE s.id = $1`, id))
	if err != nil {
		return Created{}, fmt.Errorf("sessions: read back: %w", err)
	}
	return Created{Session: sess, Token: sec.Value, TokenInfo: info}, nil
}

// Get returns a session from any org. Callers authorize on Resource().
func (s *Service) Get(ctx context.Context, id uuid.UUID) (Session, error) {
	sess, err := scan(s.db.QueryRow(ctx, `SELECT `+columns+from+`WHERE s.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Session{}, apperr.NotFound("session")
	}
	return sess, err
}

// List returns a project's sessions, newest first.
func (s *Service) List(ctx context.Context, projectID uuid.UUID) ([]Session, error) {
	rows, err := s.db.Query(ctx, `SELECT `+columns+from+`WHERE s.project_id = $1 ORDER BY s.created_at DESC, s.id DESC LIMIT 1000`, projectID)
	if err != nil {
		return nil, fmt.Errorf("sessions: list: %w", err)
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Session, error) { return scan(r) })
}

// lock reads a session under FOR NO KEY UPDATE. That lock blocks claim
// requests on the session (they take FOR SHARE) but not inserts that only
// reference it, such as notices from other sessions.
func lock(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Session, error) {
	sess, err := scan(tx.QueryRow(ctx, `SELECT `+columns+from+`WHERE s.id = $1 FOR NO KEY UPDATE OF s`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Session{}, apperr.NotFound("session")
	}
	return sess, err
}

// Transition moves a session to a new state. Moving to the state it is
// already in changes nothing. Ending a session releases its claims and
// revokes its token. Waiting for a human releases its claims.
func (s *Service) Transition(ctx context.Context, actor audit.Actor, id uuid.UUID, to domain.SessionStatus) (Session, error) {
	if !to.Valid() {
		return Session{}, apperr.Invalid("unknown status " + string(to))
	}
	var out Session
	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		sess, err := lock(ctx, tx, id)
		if err != nil {
			return err
		}
		if sess.Status == to && !to.Terminal() {
			out = sess
			return nil
		}
		var l audit.Log
		if out, err = transitionTx(ctx, tx, &l, actor, s.clock.Now(), sess, to); err != nil {
			return err
		}
		return l.Flush(ctx, tx)
	})
	return out, err
}

func transitionTx(ctx context.Context, tx pgx.Tx, l *audit.Log, actor audit.Actor, now time.Time, sess Session, to domain.SessionStatus) (Session, error) {
	if !CanTransition(sess.Status, to) {
		return Session{}, apperr.Conflict("invalid_transition",
			fmt.Sprintf("a session cannot go from %s to %s", sess.Status, to))
	}
	var endedAt *time.Time
	if to.Terminal() {
		endedAt = &now
	}
	if _, err := tx.Exec(ctx, `UPDATE sessions SET status = $2, ended_at = $3 WHERE id = $1`, sess.ID, string(to), endedAt); err != nil {
		return Session{}, fmt.Errorf("sessions: update status: %w", err)
	}
	l.Add(audit.Entry{At: now, Actor: actor, Action: "session.transition", ProjectID: &sess.ProjectID,
		TargetKind: "session", TargetID: sess.ID.String(),
		Detail: map[string]any{"from": string(sess.Status), "to": string(to)}})
	switch {
	case to.Terminal():
		if _, err := claims.ReleaseSessionTx(ctx, tx, l, actor, now, sess.ID, sess.ProjectID, domain.ReleaseSessionEnd); err != nil {
			return Session{}, err
		}
		if err := auth.RevokeSessionTokens(ctx, tx, l, actor, now, sess.ID, sess.ProjectID); err != nil {
			return Session{}, err
		}
		if err := settleIntent(ctx, tx, l, actor, now, sess, to); err != nil {
			return Session{}, err
		}
	case to == domain.SessionWaitingHuman:
		if _, err := claims.ReleaseSessionTx(ctx, tx, l, actor, now, sess.ID, sess.ProjectID, domain.ReleaseWaitingHuman); err != nil {
			return Session{}, err
		}
	}
	sess.Status, sess.EndedAt = to, endedAt
	return sess, nil
}

// settleIntent ends the active intent a session ran for when the session
// ends: done becomes done, and failed or abandoned becomes abandoned, so a
// dead session stops blocking duplicates of its task (ADR-0006), and the
// intents queued behind it learn they may start. An intent already ended
// some other way is left alone.
func settleIntent(ctx context.Context, tx pgx.Tx, l *audit.Log, actor audit.Actor, now time.Time, sess Session, to domain.SessionStatus) error {
	if sess.IntentID == nil {
		return nil
	}
	if sess.Run != nil && to == domain.SessionAbandoned {
		reason := "silent"
		if !now.Before(sess.Run.DeadlineAt) {
			reason = "deadline"
		}
		return requeueRun(ctx, tx, l, actor, now, sess, reason, true)
	}
	status := domain.IntentAbandoned
	if to == domain.SessionDone {
		status = domain.IntentDone
	}
	tag, err := tx.Exec(ctx, `UPDATE intents SET status = $2, ended_at = $3 WHERE id = $1 AND status = 'active'`,
		*sess.IntentID, string(status), now)
	if err != nil {
		return fmt.Errorf("sessions: settle intent: %w", err)
	}
	if tag.RowsAffected() == 1 {
		l.Add(audit.Entry{At: now, Actor: actor, Action: "intent.transition", ProjectID: &sess.ProjectID,
			TargetKind: "intent", TargetID: sess.IntentID.String(),
			Detail: map[string]any{"from": string(domain.IntentActive), "to": string(status), "session_id": sess.ID.String()}})
		return notices.UnblockQueued(ctx, tx, now, *sess.IntentID, status)
	}
	return nil
}

// requeueRun puts the intent of a runner session back in the queue,
// undispatched (ADR-0019, section 4). Nobody starts it again without a new
// dispatch. lost tells the owner the run was lost.
func requeueRun(ctx context.Context, tx pgx.Tx, l *audit.Log, actor audit.Actor, now time.Time, sess Session, reason string, lost bool) error {
	tag, err := tx.Exec(ctx, `
		UPDATE intents SET status = 'queued', dispatch = 'none', dispatch_agent = NULL, dispatch_provider = NULL,
		       dispatch_provider_kind = NULL, dispatch_runner_id = NULL, dispatched_by = NULL,
		       dispatched_at = NULL, dispatch_expires_at = NULL
		WHERE id = $1 AND status = 'active'`, *sess.IntentID)
	if err != nil {
		return fmt.Errorf("sessions: requeue intent: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return nil
	}
	l.Add(audit.Entry{At: now, Actor: actor, Action: "intent.transition", ProjectID: &sess.ProjectID,
		TargetKind: "intent", TargetID: sess.IntentID.String(),
		Detail: map[string]any{"from": string(domain.IntentActive), "to": string(domain.IntentQueued),
			"session_id": sess.ID.String(), "runner_id": sess.Run.RunnerID.String(), "reason": reason}})
	if !lost {
		return nil
	}
	return notices.InsertUser(ctx, tx, now, sess.UserID, domain.NoticeRunLost, map[string]any{
		"intent_id": sess.IntentID.String(), "session_id": sess.ID.String(),
		"project_id": sess.ProjectID.String(), "reason": reason,
	})
}

// EndRunTx ends a runner session inside tx with the status its runner
// reported. requeue puts the intent back in the queue, undispatched, in
// place of ending it: a run that needs a person leaves the task for one.
func EndRunTx(ctx context.Context, tx pgx.Tx, l *audit.Log, actor audit.Actor, now time.Time, id uuid.UUID, to domain.SessionStatus, requeue bool) (Session, error) {
	sess, err := lock(ctx, tx, id)
	if err != nil {
		return Session{}, err
	}
	if sess.Run == nil {
		return Session{}, apperr.NotFound("session")
	}
	if sess.Status.Terminal() {
		return Session{}, apperr.Conflict("session_ended", "the session has ended")
	}
	if requeue {
		// Requeue first: settleIntent then finds the intent no longer active.
		if err := requeueRun(ctx, tx, l, actor, now, sess, "needs_human", false); err != nil {
			return Session{}, err
		}
	}
	if sess.Status == domain.SessionStarting && to == domain.SessionDone {
		// A run that finished before its first heartbeat still ran.
		if sess, err = transitionTx(ctx, tx, l, actor, now, sess, domain.SessionRunning); err != nil {
			return Session{}, err
		}
	}
	return transitionTx(ctx, tx, l, actor, now, sess, to)
}

// StartRunTx marks a runner session running at its first heartbeat. A
// session already running, or waiting, is left as it is.
func StartRunTx(ctx context.Context, tx pgx.Tx, l *audit.Log, actor audit.Actor, now time.Time, id uuid.UUID) error {
	sess, err := lock(ctx, tx, id)
	if err != nil {
		return err
	}
	if sess.Run == nil {
		return apperr.NotFound("session")
	}
	if sess.Status != domain.SessionStarting {
		return nil
	}
	_, err = transitionTx(ctx, tx, l, actor, now, sess, domain.SessionRunning)
	return err
}

// Heartbeat records that a session's agent is alive and extends its live
// claims by the claim TTL. It returns the session and how many claims it
// extended. A non-nil activity replaces the session's activity line, and an
// empty one clears it. Heartbeats are not audited. They change no ownership.
func (s *Service) Heartbeat(ctx context.Context, id uuid.UUID, activity *string) (Session, int64, error) {
	set, line, err := cleanActivity(activity)
	if err != nil {
		return Session{}, 0, err
	}
	var out Session
	var extended int64
	err = store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		now := s.clock.Now()
		tag, err := tx.Exec(ctx, `
			UPDATE sessions SET last_heartbeat_at = GREATEST(last_heartbeat_at, $2),
			       activity = CASE WHEN $3::boolean THEN $4::text ELSE activity END
			WHERE id = $1 AND ended_at IS NULL`, id, now, set, line)
		if err != nil {
			return fmt.Errorf("sessions: heartbeat: %w", err)
		}
		if tag.RowsAffected() == 0 {
			if _, err := lock(ctx, tx, id); err != nil {
				return err
			}
			return apperr.Conflict("session_ended", "the session has ended")
		}
		if extended, err = s.claims.ExtendSessionTx(ctx, tx, now, id); err != nil {
			return err
		}
		out, err = scan(tx.QueryRow(ctx, `SELECT `+columns+from+`WHERE s.id = $1`, id))
		return err
	})
	return out, extended, err
}

// cleanActivity checks an activity line and cuts it to one line. It says
// whether to set the column at all: nil keeps the current line, and a line
// with nothing left clears it.
func cleanActivity(a *string) (set bool, line *string, err error) {
	if a == nil {
		return false, nil, nil
	}
	if utf8.RuneCountInString(*a) > MaxActivity {
		return false, nil, apperr.Invalid(fmt.Sprintf("activity is at most %d characters", MaxActivity))
	}
	if c := oneline.Clean(*a); c != "" {
		return true, &c, nil
	}
	return true, nil, nil
}
