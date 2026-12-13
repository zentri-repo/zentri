// SPDX-License-Identifier: Apache-2.0

package auth

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/audit"
	"zentri.dev/zentri/server/internal/clock"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/store"
)

// Service stores users, invites, and tokens.
type Service struct {
	db    store.DB
	clock clock.Clock
	log   *slog.Logger
}

// NewService returns an auth service.
func NewService(db store.DB, c clock.Clock, log *slog.Logger) *Service {
	return &Service{db: db, clock: c, log: log}
}

// handleFormat mirrors the users_handle_format constraint.
var handleFormat = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)

// User is a person who can hold user tokens.
type User struct {
	ID          uuid.UUID   `json:"id"`
	OrgID       uuid.UUID   `json:"org_id"`
	Handle      string      `json:"handle"`
	Role        domain.Role `json:"role"`
	DisplayName string      `json:"display_name"`
	Email       *string     `json:"email,omitempty"`
	// SkillLevel is how questions read for the user. Nil means the role
	// decides (ADR-0009, section 2).
	SkillLevel *domain.SkillLevel `json:"skill_level,omitempty"`
	CreatedAt  time.Time          `json:"created_at"`
}

// NewUser is the input to CreateUser.
type NewUser struct {
	Handle      string             `json:"handle"`
	Role        domain.Role        `json:"role"`
	DisplayName string             `json:"display_name,omitempty"`
	Email       *string            `json:"email,omitempty"`
	SkillLevel  *domain.SkillLevel `json:"skill_level,omitempty"`
}

const userColumns = `u.id, u.org_id, u.handle, u.role, p.display_name, p.email, u.skill_level, u.created_at`

func scanUser(row pgx.Row) (User, error) {
	var u User
	var role string
	var skill *string
	err := row.Scan(&u.ID, &u.OrgID, &u.Handle, &role, &u.DisplayName, &u.Email, &skill, &u.CreatedAt)
	u.Role = domain.Role(role)
	if skill != nil {
		l := domain.SkillLevel(*skill)
		u.SkillLevel = &l
	}
	return u, err
}

// CreateUser adds a user to the caller's org.
func (s *Service) CreateUser(ctx context.Context, p Principal, in NewUser) (User, error) {
	if !handleFormat.MatchString(in.Handle) {
		return User{}, apperr.Invalid("handle must match " + handleFormat.String())
	}
	if !in.Role.Valid() {
		return User{}, apperr.Invalid(fmt.Sprintf("role must be one of %v", domain.Roles))
	}
	if in.DisplayName == "" {
		in.DisplayName = in.Handle
	}
	if utf8.RuneCountInString(in.DisplayName) > 200 {
		return User{}, apperr.Invalid("display_name must be at most 200 characters")
	}
	if in.Email != nil && (len(*in.Email) > 320 || !strings.Contains(*in.Email, "@")) {
		return User{}, apperr.Invalid("email is not an email address")
	}
	if in.SkillLevel != nil && !in.SkillLevel.Valid() {
		return User{}, apperr.Invalid(fmt.Sprintf("skill_level must be one of %v", domain.SkillLevels))
	}
	var u User
	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		var l audit.Log
		var err error
		u, err = insertUser(ctx, tx, &l, p.Actor(), s.clock.Now(), p.OrgID, in)
		if err != nil {
			return err
		}
		return l.Flush(ctx, tx)
	})
	return u, err
}

func insertUser(ctx context.Context, tx pgx.Tx, l *audit.Log, actor audit.Actor, now time.Time, orgID uuid.UUID, in NewUser) (User, error) {
	u := User{ID: store.NewID(), OrgID: orgID, Handle: in.Handle, Role: in.Role,
		DisplayName: in.DisplayName, Email: in.Email, SkillLevel: in.SkillLevel, CreatedAt: now}
	var skill *string
	if in.SkillLevel != nil {
		v := string(*in.SkillLevel)
		skill = &v
	}
	_, err := tx.Exec(ctx, `INSERT INTO users (id, org_id, handle, role, skill_level, created_at) VALUES ($1, $2, $3, $4, $5, $6)`,
		u.ID, u.OrgID, u.Handle, string(u.Role), skill, now)
	if store.UniqueViolation(err, "users_handle_unique") {
		return User{}, apperr.Conflict("handle_taken", "a user with that handle already exists")
	}
	if err != nil {
		return User{}, fmt.Errorf("auth: insert user: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO user_profiles (user_id, display_name, email, updated_at) VALUES ($1, $2, $3, $4)`,
		u.ID, u.DisplayName, u.Email, now); err != nil {
		return User{}, fmt.Errorf("auth: insert profile: %w", err)
	}
	l.Add(audit.Entry{At: now, Actor: actor, Action: "user.create", TargetKind: "user", TargetID: u.ID.String(),
		Detail: map[string]any{"handle": u.Handle, "role": string(u.Role)}})
	return u, nil
}

// GetUser returns one user of an org.
func (s *Service) GetUser(ctx context.Context, orgID, id uuid.UUID) (User, error) {
	u, err := scanUser(s.db.QueryRow(ctx, `SELECT `+userColumns+`
		FROM users u JOIN user_profiles p ON p.user_id = u.id WHERE u.org_id = $1 AND u.id = $2`, orgID, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, apperr.NotFound("user")
	}
	return u, err
}

// SetSkillLevel sets the skill level of a user in p's org, and audits it in
// the same transaction. A nil level clears it, so the user's role decides
// again (domain.SkillFor).
func (s *Service) SetSkillLevel(ctx context.Context, p Principal, id uuid.UUID, level *domain.SkillLevel) (User, error) {
	if level != nil && !level.Valid() {
		return User{}, apperr.Invalid(fmt.Sprintf("skill_level must be one of %v or null", domain.SkillLevels))
	}
	var skill *string
	if level != nil {
		v := string(*level)
		skill = &v
	}
	var u User
	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE users SET skill_level = $3 WHERE org_id = $1 AND id = $2`, p.OrgID, id, skill)
		if err != nil {
			return fmt.Errorf("auth: set skill level: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return apperr.NotFound("user")
		}
		if u, err = scanUser(tx.QueryRow(ctx, `SELECT `+userColumns+`
			FROM users u JOIN user_profiles p ON p.user_id = u.id WHERE u.id = $1`, id)); err != nil {
			return err
		}
		var l audit.Log
		l.Add(audit.Entry{At: s.clock.Now(), Actor: p.Actor(), Action: "user.skill_level.set", TargetKind: "user",
			TargetID: id.String(), Detail: map[string]any{"handle": u.Handle, "skill_level": skill}})
		return l.Flush(ctx, tx)
	})
	return u, err
}

// ListUsers lists the users of an org by handle.
func (s *Service) ListUsers(ctx context.Context, orgID uuid.UUID) ([]User, error) {
	rows, err := s.db.Query(ctx, `SELECT `+userColumns+`
		FROM users u JOIN user_profiles p ON p.user_id = u.id WHERE u.org_id = $1 ORDER BY u.handle LIMIT 1000`, orgID)
	if err != nil {
		return nil, fmt.Errorf("auth: list users: %w", err)
	}
	defer rows.Close()
	out := []User{}
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// Invite is a one-time code that a user exchanges for a user token.
type Invite struct {
	ID        uuid.UUID `json:"id"`
	UserID    uuid.UUID `json:"user_id"`
	Code      string    `json:"code"`
	ExpiresAt time.Time `json:"expires_at"`
}

// CreateInvite issues an invite code for an existing user. The code is
// returned once. Only its hash is stored.
func (s *Service) CreateInvite(ctx context.Context, p Principal, userID uuid.UUID) (Invite, error) {
	if _, err := s.GetUser(ctx, p.OrgID, userID); err != nil {
		return Invite{}, err
	}
	sec, err := NewInviteCode()
	if err != nil {
		return Invite{}, err
	}
	var inv Invite
	err = store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		now := s.clock.Now()
		inv = Invite{ID: store.NewID(), UserID: userID, Code: sec.Value, ExpiresAt: now.Add(InviteTTL)}
		if _, err := tx.Exec(ctx, `
			INSERT INTO invites (id, user_id, code_hash, created_by, created_at, expires_at)
			VALUES ($1, $2, $3, $4, $5, $6)`, inv.ID, userID, sec.Hash, p.UserID, now, inv.ExpiresAt); err != nil {
			return fmt.Errorf("auth: insert invite: %w", err)
		}
		var l audit.Log
		l.Add(audit.Entry{At: now, Actor: p.Actor(), Action: "invite.create", TargetKind: "user", TargetID: userID.String(),
			Detail: map[string]any{"invite_id": inv.ID.String(), "prefix": sec.DisplayPrefix, "expires_at": inv.ExpiresAt.Format(time.RFC3339Nano)}})
		return l.Flush(ctx, tx)
	})
	return inv, err
}

// Redeemed is the result of exchanging an invite code.
type Redeemed struct {
	Token     string    `json:"token"`
	TokenInfo TokenInfo `json:"token_info"`
	User      User      `json:"user"`
}

// errBadInvite covers unknown, expired, and used codes alike.
var errBadInvite = &apperr.Error{Status: 401, Code: "invalid_invite", Message: "the invite code is invalid, expired, or already used"}

// RedeemInvite exchanges a one-time invite code for a user token.
func (s *Service) RedeemInvite(ctx context.Context, code, label string) (Redeemed, error) {
	if !ValidInviteCode(code) {
		return Redeemed{}, errBadInvite
	}
	if label == "" {
		label = "cli"
	}
	if len(label) > 100 {
		return Redeemed{}, apperr.Invalid("label must be at most 100 characters")
	}
	var out Redeemed
	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		var err error
		out, err = s.redeem(ctx, tx, code, domain.TokenUser, label, UserTokenTTL)
		return err
	})
	return out, err
}

// SignInWithInvite exchanges a one-time invite code for a browser session
// (ADR-0028). The token goes into a cookie and nowhere else.
func (s *Service) SignInWithInvite(ctx context.Context, code string) (Redeemed, error) {
	if !ValidInviteCode(code) {
		return Redeemed{}, errBadInvite
	}
	var out Redeemed
	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		var err error
		out, err = s.redeem(ctx, tx, code, domain.TokenBrowser, "browser", BrowserTokenTTL)
		return err
	})
	return out, err
}

// redeem spends an invite code and issues its user one token of kind.
func (s *Service) redeem(ctx context.Context, tx pgx.Tx, code string, kind domain.TokenKind, label string, ttl time.Duration) (Redeemed, error) {
	now := s.clock.Now()
	var inviteID, userID uuid.UUID
	err := tx.QueryRow(ctx, `
		UPDATE invites SET redeemed_at = $2
		WHERE code_hash = $1 AND redeemed_at IS NULL AND expires_at > $2
		RETURNING id, user_id`, Hash(code), now).Scan(&inviteID, &userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Redeemed{}, errBadInvite
	}
	if err != nil {
		return Redeemed{}, fmt.Errorf("auth: redeem: %w", err)
	}
	var l audit.Log
	l.Add(audit.Entry{At: now, Actor: audit.Actor{Kind: domain.ActorUser, ID: &userID}, Action: "invite.redeem",
		TargetKind: "user", TargetID: userID.String(), Detail: map[string]any{"invite_id": inviteID.String()}})
	out, err := issueUserToken(ctx, tx, &l, now, userID, kind, label, ttl)
	if err != nil {
		return Redeemed{}, err
	}
	return out, l.Flush(ctx, tx)
}

// issueUserToken gives a user one token of kind, under the role they have
// now.
func issueUserToken(ctx context.Context, tx pgx.Tx, l *audit.Log, now time.Time, userID uuid.UUID, kind domain.TokenKind,
	label string, ttl time.Duration) (Redeemed, error) {
	u, err := scanUser(tx.QueryRow(ctx, `SELECT `+userColumns+`
		FROM users u JOIN user_profiles p ON p.user_id = u.id WHERE u.id = $1`, userID))
	if err != nil {
		return Redeemed{}, fmt.Errorf("auth: load user: %w", err)
	}
	exp := now.Add(ttl)
	sec, info, err := insertToken(ctx, tx, l, audit.Actor{Kind: domain.ActorUser, ID: &userID}, now, newToken{
		orgID: u.OrgID, kind: kind, label: label, userID: &userID,
		scopes: []string{userScope(u.Role)}, expiresAt: &exp,
	})
	if err != nil {
		return Redeemed{}, err
	}
	return Redeemed{Token: sec.Value, TokenInfo: info, User: u}, nil
}

// bootstrapLockKey serializes bootstrap across coordinators ("zentri" + 2).
const bootstrapLockKey int64 = 0x7a656e7472690002

// BootstrapResult says what Bootstrap did.
type BootstrapResult struct {
	// Created is true when this call created the first admin.
	Created bool
	// Generated is true when the coordinator generated the token, which
	// Bootstrap then printed.
	Generated bool
}

// Bootstrap creates the default org, an "admin" user, and an admin token
// while no admin user exists (ADR-0003). With tokenFile set, the token is
// read from that file. Otherwise a token is generated and written to out
// exactly once. The token never goes to the logger.
func (s *Service) Bootstrap(ctx context.Context, tokenFile string, out io.Writer) (BootstrapResult, error) {
	var res BootstrapResult
	var sec Secret
	if tokenFile != "" {
		b, err := os.ReadFile(tokenFile) //nolint:gosec // The operator names this file.
		if err != nil {
			return res, fmt.Errorf("auth: read ZENTRI_BOOTSTRAP_ADMIN_TOKEN_FILE: %w", err)
		}
		v := strings.TrimSpace(string(b))
		if k, ok := TokenKindOf(v); !ok || k != domain.TokenAdmin {
			return res, errors.New("auth: ZENTRI_BOOTSTRAP_ADMIN_TOKEN_FILE must hold one zt_a_ token (zt_a_ plus 43 base62 characters)")
		}
		sec = Secret{Value: v, Hash: Hash(v), DisplayPrefix: display(v)}
	} else {
		var err error
		if sec, err = NewToken(domain.TokenAdmin); err != nil {
			return res, err
		}
		res.Generated = true
	}

	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		res.Created = false
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, bootstrapLockKey); err != nil {
			return err
		}
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE role = 'admin')`).Scan(&exists); err != nil {
			return err
		}
		if exists {
			return nil
		}
		now := s.clock.Now()
		var l audit.Log
		var orgID uuid.UUID
		err := tx.QueryRow(ctx, `SELECT id FROM orgs WHERE name = 'default'`).Scan(&orgID)
		if errors.Is(err, pgx.ErrNoRows) {
			orgID = store.NewID()
			if _, err := tx.Exec(ctx, `INSERT INTO orgs (id, name, created_at) VALUES ($1, 'default', $2)`, orgID, now); err != nil {
				return err
			}
			l.Add(audit.Entry{At: now, Actor: audit.System, Action: "org.create", TargetKind: "org", TargetID: orgID.String(),
				Detail: map[string]any{"name": "default"}})
		} else if err != nil {
			return err
		}
		u, err := insertUser(ctx, tx, &l, audit.System, now, orgID, NewUser{Handle: "admin", Role: domain.RoleAdmin, DisplayName: "Administrator"})
		if err != nil {
			return err
		}
		uid := u.ID
		if _, _, err := insertTokenSecret(ctx, tx, &l, audit.System, now, newToken{
			orgID: orgID, kind: domain.TokenAdmin, label: "bootstrap", userID: &uid, scopes: []string{ScopeAll},
		}, sec); err != nil {
			return err
		}
		res.Created = true
		return l.Flush(ctx, tx)
	})
	if err != nil {
		return BootstrapResult{}, err
	}
	switch {
	case !res.Created:
		res.Generated = false
		if tokenFile != "" {
			s.log.Warn("ignoring ZENTRI_BOOTSTRAP_ADMIN_TOKEN_FILE because an admin user already exists")
		}
	case res.Generated:
		// Printed with fmt, not the logger, and only on the run that created it.
		_, _ = fmt.Fprintf(out, "\nZentri bootstrap admin token (shown once, store it now):\n%s\n\n", sec.Value)
		s.log.Info("created the bootstrap admin and printed its token to stdout", "handle", "admin")
	default:
		s.log.Info("created the bootstrap admin from ZENTRI_BOOTSTRAP_ADMIN_TOKEN_FILE", "handle", "admin")
	}
	return res, nil
}
