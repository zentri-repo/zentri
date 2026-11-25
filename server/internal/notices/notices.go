// SPDX-License-Identifier: Apache-2.0

// Package notices stores messages for a session, such as "another session
// holds a path you asked for", or for a user, such as "someone escalated a
// duplicate of your task". Agents read session notices through the API now,
// and through MCP responses from M3. People read theirs through /v1/me.
package notices

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/server/internal/clock"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/store"
)

// Notice is one message to a session.
type Notice struct {
	ID        uuid.UUID         `json:"id"`
	SessionID uuid.UUID         `json:"session_id"`
	Kind      domain.NoticeKind `json:"kind"`
	Payload   json.RawMessage   `json:"payload"`
	CreatedAt time.Time         `json:"created_at"`
	AckedAt   *time.Time        `json:"acked_at,omitempty"`
}

// Insert adds a notice inside tx.
func Insert(ctx context.Context, tx pgx.Tx, now time.Time, sessionID uuid.UUID, kind domain.NoticeKind, payload any) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("notices: payload: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO notices (id, session_id, kind, payload, created_at) VALUES ($1, $2, $3, $4, $5)`,
		store.NewID(), sessionID, string(kind), b, now); err != nil {
		return fmt.Errorf("notices: insert: %w", err)
	}
	return nil
}

// UserNotice is one message to a user.
type UserNotice struct {
	ID        uuid.UUID         `json:"id"`
	Kind      domain.NoticeKind `json:"kind"`
	Payload   json.RawMessage   `json:"payload"`
	CreatedAt time.Time         `json:"created_at"`
	AckedAt   *time.Time        `json:"acked_at,omitempty"`
}

// InsertUser adds a notice for a user inside tx.
func InsertUser(ctx context.Context, tx pgx.Tx, now time.Time, userID uuid.UUID, kind domain.NoticeKind, payload any) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("notices: payload: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO notices (id, user_id, kind, payload, created_at) VALUES ($1, $2, $3, $4, $5)`,
		store.NewID(), userID, string(kind), b, now); err != nil {
		return fmt.Errorf("notices: insert: %w", err)
	}
	return nil
}

// Service reads and acknowledges notices.
type Service struct {
	db    store.DB
	clock clock.Clock
}

// NewService returns a notice service.
func NewService(db store.DB, c clock.Clock) *Service { return &Service{db: db, clock: c} }

// maxList bounds one page of notices.
const maxList = 500

// List returns a session's notices, oldest first. With unackedOnly it skips
// notices the session already acknowledged.
func (s *Service) List(ctx context.Context, sessionID uuid.UUID, unackedOnly bool) ([]Notice, error) {
	rows, err := s.db.Query(ctx, `
		SELECT id, session_id, kind, payload, created_at, acked_at FROM notices
		WHERE session_id = $1 AND (NOT $2 OR acked_at IS NULL)
		ORDER BY created_at, id LIMIT $3`, sessionID, unackedOnly, maxList)
	if err != nil {
		return nil, fmt.Errorf("notices: list: %w", err)
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Notice, error) {
		var n Notice
		var kind string
		var payload []byte
		err := r.Scan(&n.ID, &n.SessionID, &kind, &payload, &n.CreatedAt, &n.AckedAt)
		n.Kind, n.Payload = domain.NoticeKind(kind), payload
		return n, err
	})
}

// Ack marks notices of a session as read and returns how many changed. IDs
// that belong to another session are ignored.
func (s *Service) Ack(ctx context.Context, sessionID uuid.UUID, ids []uuid.UUID) (int64, error) {
	tag, err := s.db.Exec(ctx, `
		UPDATE notices SET acked_at = $3
		WHERE session_id = $1 AND id = ANY($2) AND acked_at IS NULL`, sessionID, ids, s.clock.Now())
	if err != nil {
		return 0, fmt.Errorf("notices: ack: %w", err)
	}
	return tag.RowsAffected(), nil
}

// ListUser returns a user's notices, oldest first. With unackedOnly it skips
// notices the user already acknowledged.
func (s *Service) ListUser(ctx context.Context, userID uuid.UUID, unackedOnly bool) ([]UserNotice, error) {
	rows, err := s.db.Query(ctx, `
		SELECT id, kind, payload, created_at, acked_at FROM notices
		WHERE user_id = $1 AND (NOT $2 OR acked_at IS NULL)
		ORDER BY created_at, id LIMIT $3`, userID, unackedOnly, maxList)
	if err != nil {
		return nil, fmt.Errorf("notices: list: %w", err)
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (UserNotice, error) {
		var n UserNotice
		var kind string
		var payload []byte
		err := r.Scan(&n.ID, &kind, &payload, &n.CreatedAt, &n.AckedAt)
		n.Kind, n.Payload = domain.NoticeKind(kind), payload
		return n, err
	})
}

// AckUser marks a user's notices as read and returns how many changed. IDs
// that belong to someone else are ignored.
func (s *Service) AckUser(ctx context.Context, userID uuid.UUID, ids []uuid.UUID) (int64, error) {
	tag, err := s.db.Exec(ctx, `
		UPDATE notices SET acked_at = $3
		WHERE user_id = $1 AND id = ANY($2) AND acked_at IS NULL`, userID, ids, s.clock.Now())
	if err != nil {
		return 0, fmt.Errorf("notices: ack: %w", err)
	}
	return tag.RowsAffected(), nil
}
