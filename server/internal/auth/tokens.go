// SPDX-License-Identifier: Apache-2.0

package auth

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/audit"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/store"
)

// Token lifetimes (ADR-0003).
const (
	UserTokenTTL        = 90 * 24 * time.Hour
	SessionTokenTTL     = 8 * time.Hour
	SessionTokenMaxAge  = 24 * time.Hour
	IntegrationTokenTTL = 365 * 24 * time.Hour
	RunnerTokenTTL      = 365 * 24 * time.Hour
	InviteTTL           = 15 * time.Minute
	// A browser session ends after BrowserTokenIdle without use, and after
	// BrowserTokenTTL in any case (ADR-0028).
	BrowserTokenTTL  = 30 * 24 * time.Hour
	BrowserTokenIdle = 7 * 24 * time.Hour
	// lastUsedEvery throttles last_used_at writes, so a busy token does not
	// write its row on every request.
	lastUsedEvery = time.Minute
)

// TokenInfo describes a stored token. It never holds the secret.
type TokenInfo struct {
	ID            uuid.UUID        `json:"id"`
	Kind          domain.TokenKind `json:"kind"`
	DisplayPrefix string           `json:"display_prefix"`
	Label         string           `json:"label"`
	UserID        *uuid.UUID       `json:"user_id,omitempty"`
	SessionID     *uuid.UUID       `json:"session_id,omitempty"`
	ProjectID     *uuid.UUID       `json:"project_id,omitempty"`
	RunnerID      *uuid.UUID       `json:"runner_id,omitempty"`
	Scopes        []string         `json:"scopes"`
	CreatedAt     time.Time        `json:"created_at"`
	ExpiresAt     *time.Time       `json:"expires_at,omitempty"`
	LastUsedAt    *time.Time       `json:"last_used_at,omitempty"`
	RevokedAt     *time.Time       `json:"revoked_at,omitempty"`
}

//nolint:gosec // Column names, not a credential.
const tokenColumns = `id, kind, display_prefix, label, user_id, session_id, project_id, runner_id, scopes,
	created_at, expires_at, last_used_at, revoked_at`

func scanToken(row pgx.Row) (TokenInfo, error) {
	var t TokenInfo
	var kind string
	err := row.Scan(&t.ID, &kind, &t.DisplayPrefix, &t.Label, &t.UserID, &t.SessionID, &t.ProjectID, &t.RunnerID,
		&t.Scopes, &t.CreatedAt, &t.ExpiresAt, &t.LastUsedAt, &t.RevokedAt)
	t.Kind = domain.TokenKind(kind)
	return t, err
}

// newToken describes a token to insert.
type newToken struct {
	orgID     uuid.UUID
	kind      domain.TokenKind
	label     string
	userID    *uuid.UUID
	sessionID *uuid.UUID
	projectID *uuid.UUID
	runnerID  *uuid.UUID
	scopes    []string
	expiresAt *time.Time
}

// insertToken stores a new token and queues its audit entry.
func insertToken(ctx context.Context, q store.Querier, l *audit.Log, actor audit.Actor, now time.Time, in newToken) (Secret, TokenInfo, error) {
	sec, err := NewToken(in.kind)
	if err != nil {
		return Secret{}, TokenInfo{}, err
	}
	return insertTokenSecret(ctx, q, l, actor, now, in, sec)
}

func insertTokenSecret(ctx context.Context, q store.Querier, l *audit.Log, actor audit.Actor, now time.Time, in newToken, sec Secret) (Secret, TokenInfo, error) {
	info, err := scanToken(q.QueryRow(ctx, `
		INSERT INTO tokens (id, org_id, kind, hash, display_prefix, label, user_id, session_id, project_id, runner_id, scopes, created_at, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
		RETURNING `+tokenColumns,
		store.NewID(), in.orgID, string(in.kind), sec.Hash, sec.DisplayPrefix, in.label,
		in.userID, in.sessionID, in.projectID, in.runnerID, in.scopes, now, in.expiresAt))
	if store.UniqueViolation(err, "tokens_hash_key") {
		return Secret{}, TokenInfo{}, apperr.Conflict("token_exists", "that token is already registered")
	}
	if err != nil {
		return Secret{}, TokenInfo{}, fmt.Errorf("auth: insert token: %w", err)
	}
	l.Add(audit.Entry{
		At: now, Actor: actor, Action: "token.issue", ProjectID: in.projectID,
		TargetKind: "token", TargetID: info.ID.String(),
		Detail: map[string]any{"kind": string(in.kind), "prefix": sec.DisplayPrefix, "label": in.label, "scopes": in.scopes},
	})
	return sec, info, nil
}

// Authenticate turns a bearer token into a principal. Every failure returns
// the same unauthenticated error, so callers cannot probe which tokens exist.
// It refuses a browser session, which only the pages accept.
func (s *Service) Authenticate(ctx context.Context, bearer string) (Principal, error) {
	kind, ok := TokenKindOf(bearer)
	if !ok || kind == domain.TokenBrowser {
		return Principal{}, apperr.Unauthenticated()
	}
	return s.principal(ctx, bearer, kind)
}

// AuthenticateBrowser turns a session cookie into a principal. It accepts
// only a browser session, so no other token works as a cookie.
func (s *Service) AuthenticateBrowser(ctx context.Context, cookie string) (Principal, error) {
	kind, ok := TokenKindOf(cookie)
	if !ok || kind != domain.TokenBrowser {
		return Principal{}, apperr.Unauthenticated()
	}
	return s.principal(ctx, cookie, kind)
}

// principal looks up a well-formed token that claims to be of kind.
func (s *Service) principal(ctx context.Context, token string, kind domain.TokenKind) (Principal, error) {
	hash := Hash(token)
	now := s.clock.Now()

	var p Principal
	var storedKind string
	var userID, sessionID, projectID, runnerID *uuid.UUID
	var createdAt time.Time
	var expiresAt, lastUsedAt, revokedAt, sessionEnded *time.Time
	var role, handle *string
	err := s.db.QueryRow(ctx, `
		SELECT t.id, t.kind, t.org_id, t.user_id, t.session_id, t.project_id, t.runner_id, t.scopes,
		       t.created_at, t.expires_at, t.last_used_at, t.revoked_at, u.role, u.handle, s.ended_at
		FROM tokens t
		LEFT JOIN users u ON u.id = t.user_id
		LEFT JOIN sessions s ON s.id = t.session_id
		WHERE t.hash = $1`, hash).Scan(
		&p.TokenID, &storedKind, &p.OrgID, &userID, &sessionID, &projectID, &runnerID, &p.Scopes,
		&createdAt, &expiresAt, &lastUsedAt, &revokedAt, &role, &handle, &sessionEnded)
	if errors.Is(err, pgx.ErrNoRows) {
		return Principal{}, apperr.Unauthenticated()
	}
	if err != nil {
		return Principal{}, fmt.Errorf("auth: look up token: %w", err)
	}
	switch {
	case domain.TokenKind(storedKind) != kind,
		revokedAt != nil,
		expiresAt != nil && !now.Before(*expiresAt),
		sessionEnded != nil,
		kind == domain.TokenBrowser && idleSince(createdAt, lastUsedAt, now) >= BrowserTokenIdle:
		return Principal{}, apperr.Unauthenticated()
	}

	p.Kind, p.TokenHash = kind, hash
	if userID != nil {
		p.UserID = *userID
	}
	if sessionID != nil {
		p.SessionID = *sessionID
	}
	if projectID != nil {
		p.ProjectID = *projectID
	}
	if runnerID != nil {
		p.RunnerID = *runnerID
	}
	if handle != nil {
		p.Handle = *handle
	}
	switch kind {
	case domain.TokenAdmin:
		p.Role = domain.RoleAdmin
	case domain.TokenUser, domain.TokenBrowser:
		if role != nil {
			p.Role = domain.Role(*role)
		}
	}

	if lastUsedAt == nil || now.Sub(*lastUsedAt) >= lastUsedEvery {
		if _, err := s.db.Exec(ctx, `UPDATE tokens SET last_used_at = $2 WHERE id = $1`, p.TokenID, now); err != nil {
			s.log.Warn("could not record token use", "token_id", p.TokenID, "err", err)
		}
	}
	return p, nil
}

// idleSince is how long ago a token was last used, or made if it never was.
func idleSince(createdAt time.Time, lastUsedAt *time.Time, now time.Time) time.Duration {
	if lastUsedAt != nil {
		return now.Sub(*lastUsedAt)
	}
	return now.Sub(createdAt)
}

// TokenResource returns what Authorize needs to decide on a token.
func (s *Service) TokenResource(ctx context.Context, id uuid.UUID) (Resource, error) {
	var r Resource
	var owner *uuid.UUID
	err := s.db.QueryRow(ctx, `SELECT org_id, user_id FROM tokens WHERE id = $1`, id).Scan(&r.OrgID, &owner)
	if errors.Is(err, pgx.ErrNoRows) {
		return Resource{}, apperr.NotFound("token")
	}
	if err != nil {
		return Resource{}, fmt.Errorf("auth: load token: %w", err)
	}
	if owner != nil {
		r.OwnerUserID = *owner
	}
	return r, nil
}

// ListTokens lists the caller's tokens. An admin sees every token in the org.
func (s *Service) ListTokens(ctx context.Context, p Principal) ([]TokenInfo, error) {
	q := `SELECT ` + tokenColumns + ` FROM tokens WHERE org_id = $1 AND user_id = $2 ORDER BY created_at DESC LIMIT 1000`
	args := []any{p.OrgID, p.UserID}
	if p.Role.AtLeast(domain.RoleAdmin) {
		q = `SELECT ` + tokenColumns + ` FROM tokens WHERE org_id = $1 ORDER BY created_at DESC LIMIT 1000`
		args = args[:1]
	}
	rows, err := s.db.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("auth: list tokens: %w", err)
	}
	defer rows.Close()
	out := []TokenInfo{}
	for rows.Next() {
		t, err := scanToken(rows)
		if err != nil {
			return nil, fmt.Errorf("auth: scan token: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// RevokeToken revokes a token. Revoking a revoked token changes nothing.
func (s *Service) RevokeToken(ctx context.Context, p Principal, id uuid.UUID) (TokenInfo, error) {
	var info TokenInfo
	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		now := s.clock.Now()
		var err error
		info, err = scanToken(tx.QueryRow(ctx, `
			UPDATE tokens SET revoked_at = $2 WHERE id = $1 AND revoked_at IS NULL
			RETURNING `+tokenColumns, id, now))
		if errors.Is(err, pgx.ErrNoRows) {
			info, err = scanToken(tx.QueryRow(ctx, `SELECT `+tokenColumns+` FROM tokens WHERE id = $1`, id))
			return err
		}
		if err != nil {
			return err
		}
		var l audit.Log
		l.Add(audit.Entry{At: now, Actor: p.Actor(), Action: "token.revoke", ProjectID: info.ProjectID,
			TargetKind: "token", TargetID: id.String(), Detail: map[string]any{"kind": string(info.Kind), "prefix": info.DisplayPrefix}})
		return l.Flush(ctx, tx)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return TokenInfo{}, apperr.NotFound("token")
	}
	return info, err
}

// CreateIntegrationToken issues a token for the Slack bot or the GitHub App
// service, with exactly one fixed scope.
func (s *Service) CreateIntegrationToken(ctx context.Context, p Principal, label, scope string) (Secret, TokenInfo, error) {
	if !validScope(scope) {
		return Secret{}, TokenInfo{}, apperr.Invalid("scope must be one of " + fmt.Sprint(IntegrationScopes))
	}
	if label == "" || len(label) > 100 {
		return Secret{}, TokenInfo{}, apperr.Invalid("label must be 1 to 100 characters")
	}
	var sec Secret
	var info TokenInfo
	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		now := s.clock.Now()
		exp := now.Add(IntegrationTokenTTL)
		var l audit.Log
		var err error
		sec, info, err = insertToken(ctx, tx, &l, p.Actor(), now, newToken{
			orgID: p.OrgID, kind: domain.TokenIntegration, label: label, scopes: []string{scope}, expiresAt: &exp,
		})
		if err != nil {
			return err
		}
		return l.Flush(ctx, tx)
	})
	return sec, info, err
}

func validScope(scope string) bool {
	for _, s := range IntegrationScopes {
		if s == scope {
			return true
		}
	}
	return false
}

// IssueSessionToken mints the token for a new session inside the
// session's creating transaction.
func IssueSessionToken(ctx context.Context, tx pgx.Tx, l *audit.Log, actor audit.Actor, now time.Time,
	orgID, userID, sessionID, projectID uuid.UUID) (Secret, TokenInfo, error) {
	exp := now.Add(SessionTokenTTL)
	return insertToken(ctx, tx, l, actor, now, newToken{
		orgID: orgID, kind: domain.TokenSession, label: "session " + sessionID.String(),
		userID: &userID, sessionID: &sessionID, projectID: &projectID,
		scopes: SessionScopes, expiresAt: &exp,
	})
}

// IssueRunnerToken mints a runner's token inside tx (ADR-0019). It is
// owned by no user and bound to one runner.
func IssueRunnerToken(ctx context.Context, tx pgx.Tx, l *audit.Log, actor audit.Actor, now time.Time,
	orgID, runnerID uuid.UUID, label string) (Secret, TokenInfo, error) {
	exp := now.Add(RunnerTokenTTL)
	sec, err := NewToken(domain.TokenRunner)
	if err != nil {
		return Secret{}, TokenInfo{}, err
	}
	return insertTokenSecret(ctx, tx, l, actor, now, newToken{
		orgID: orgID, kind: domain.TokenRunner, label: label, runnerID: &runnerID,
		scopes: []string{}, expiresAt: &exp,
	}, sec)
}

// RevokeSessionTokens revokes every live token of a session inside the
// transaction that ends it.
func RevokeSessionTokens(ctx context.Context, tx pgx.Tx, l *audit.Log, actor audit.Actor, now time.Time, sessionID, projectID uuid.UUID) error {
	rows, err := tx.Query(ctx, `
		UPDATE tokens SET revoked_at = $2
		WHERE session_id = $1 AND revoked_at IS NULL
		RETURNING id, display_prefix`, sessionID, now)
	if err != nil {
		return fmt.Errorf("auth: revoke session tokens: %w", err)
	}
	type revoked struct {
		id     uuid.UUID
		prefix string
	}
	var done []revoked
	for rows.Next() {
		var r revoked
		if err := rows.Scan(&r.id, &r.prefix); err != nil {
			rows.Close()
			return err
		}
		done = append(done, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, r := range done {
		l.Add(audit.Entry{At: now, Actor: actor, Action: "token.revoke", ProjectID: &projectID,
			TargetKind: "token", TargetID: r.id.String(),
			Detail: map[string]any{"kind": string(domain.TokenSession), "prefix": r.prefix, "reason": "session_end"}})
	}
	return nil
}

// RevokeRunnerTokens revokes every live token of a runner inside tx, when
// an admin retires it (ADR-0019).
func RevokeRunnerTokens(ctx context.Context, tx pgx.Tx, l *audit.Log, actor audit.Actor, now time.Time, runnerID uuid.UUID) error {
	rows, err := tx.Query(ctx, `
		UPDATE tokens SET revoked_at = $2
		WHERE runner_id = $1 AND revoked_at IS NULL
		RETURNING id, display_prefix`, runnerID, now)
	if err != nil {
		return fmt.Errorf("auth: revoke runner tokens: %w", err)
	}
	type revoked struct {
		id     uuid.UUID
		prefix string
	}
	done, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (revoked, error) {
		var v revoked
		return v, r.Scan(&v.id, &v.prefix)
	})
	if err != nil {
		return fmt.Errorf("auth: revoke runner tokens: %w", err)
	}
	for _, r := range done {
		l.Add(audit.Entry{At: now, Actor: actor, Action: "token.revoke",
			TargetKind: "token", TargetID: r.id.String(),
			Detail: map[string]any{"kind": string(domain.TokenRunner), "prefix": r.prefix, "reason": "runner_retired"}})
	}
	return nil
}

// RefreshSessionToken extends the caller's session token by SessionTokenTTL,
// capped at SessionTokenMaxAge after it was issued.
func (s *Service) RefreshSessionToken(ctx context.Context, p Principal) (TokenInfo, error) {
	if p.Kind != domain.TokenSession {
		return TokenInfo{}, apperr.Forbidden()
	}
	var info TokenInfo
	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		now := s.clock.Now()
		var err error
		info, err = scanToken(tx.QueryRow(ctx, `
			UPDATE tokens SET expires_at = LEAST($2::timestamptz + $3::interval, created_at + $4::interval)
			WHERE id = $1 AND revoked_at IS NULL AND expires_at > $2
			RETURNING `+tokenColumns,
			p.TokenID, now, SessionTokenTTL, SessionTokenMaxAge))
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.Unauthenticated()
		}
		if err != nil {
			return fmt.Errorf("auth: refresh: %w", err)
		}
		var l audit.Log
		l.Add(audit.Entry{At: now, Actor: p.Actor(), Action: "token.refresh", ProjectID: &p.ProjectID,
			TargetKind: "token", TargetID: p.TokenID.String(), Detail: map[string]any{"expires_at": info.ExpiresAt.UTC().Format(time.RFC3339Nano)}})
		return l.Flush(ctx, tx)
	})
	return info, err
}
