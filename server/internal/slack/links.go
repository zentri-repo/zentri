// SPDX-License-Identifier: Apache-2.0

package slack

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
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
	"zentri.dev/zentri/server/internal/store"
	"zentri.dev/zentri/server/internal/telemetry"
)

// HeaderUser names the Slack user the bot acts for, as "<team_id>:<user_id>".
const HeaderUser = "Zentri-Slack-User"

// CodeTTL is how long a link code can be redeemed.
const CodeTTL = 10 * time.Minute

// Identity is a Slack user: a workspace and one of its members.
type Identity struct {
	TeamID string
	UserID string
}

var (
	teamFormat = regexp.MustCompile(`^T[A-Z0-9]{2,20}$`)
	userFormat = regexp.MustCompile(`^[UW][A-Z0-9]{2,20}$`)
)

// ParseIdentity parses a HeaderUser value.
func ParseIdentity(v string) (Identity, bool) {
	team, user, ok := strings.Cut(v, ":")
	if !ok || !teamFormat.MatchString(team) || !userFormat.MatchString(user) {
		return Identity{}, false
	}
	return Identity{TeamID: team, UserID: user}, true
}

// codeAlphabet is Crockford's base32: no I, L, O, or U.
const codeAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

var codeFormat = regexp.MustCompile(`^ZL-[0-9A-HJKMNP-TV-Z]{4}-[0-9A-HJKMNP-TV-Z]{4}-[0-9A-HJKMNP-TV-Z]{4}$`)

// newCode returns "ZL-" and three groups of four Crockford characters, 60
// random bits in all.
func newCode() string {
	var b [12]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read never fails.
	var sb strings.Builder
	sb.WriteString("ZL")
	for i, c := range b {
		if i%4 == 0 {
			sb.WriteByte('-')
		}
		// 256 is a multiple of 32, so the low five bits are uniform.
		sb.WriteByte(codeAlphabet[c&31])
	}
	return sb.String()
}

// normalizeCode reads a code the way a person might type it: any case, with
// the letters Crockford's alphabet folds into digits.
func normalizeCode(code string) (string, bool) {
	c := strings.NewReplacer("I", "1", "L", "1", "O", "0").Replace(strings.ToUpper(strings.TrimSpace(code)))
	// The prefix is fixed text, so the fold must not touch it.
	if rest, ok := strings.CutPrefix(c, "Z1-"); ok {
		c = "ZL-" + rest
	}
	return c, codeFormat.MatchString(c)
}

func hashCode(code string) []byte {
	h := sha256.Sum256([]byte(code))
	return h[:]
}

// errBadCode covers unknown, expired, and used codes alike, so a caller
// cannot tell them apart.
var errBadCode = &apperr.Error{Status: 401, Code: "invalid_link_code", Message: "the link code is invalid, expired, or already used"}

// errLinkedElsewhere refuses a Slack user who is linked to another Zentri
// user. That user, or an admin, unlinks first.
var errLinkedElsewhere = apperr.Conflict("slack_user_linked", "this Slack user is linked to another Zentri user; unlink it first")

// Service links Slack users and runs the delivery outbox.
type Service struct {
	db        store.DB
	clock     clock.Clock
	metrics   *telemetry.Metrics
	log       *slog.Logger
	retryBase time.Duration
}

// DefaultRetryBase is the first retry delay. Each retry doubles it.
const DefaultRetryBase = 10 * time.Second

// NewService returns a Slack service. A retryBase of zero means
// DefaultRetryBase, and a nil log discards.
func NewService(db store.DB, c clock.Clock, m *telemetry.Metrics, log *slog.Logger, retryBase time.Duration) *Service {
	if retryBase <= 0 {
		retryBase = DefaultRetryBase
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Service{db: db, clock: c, metrics: m, log: log, retryBase: retryBase}
}

// LinkCode is a freshly minted code. Code is shown once and never stored.
type LinkCode struct {
	Code      string    `json:"code"`
	ExpiresAt time.Time `json:"expires_at"`
}

// CreateLinkCode mints a code that links userID. The caller p is that user,
// or an admin who hands the code over privately.
func (s *Service) CreateLinkCode(ctx context.Context, p auth.Principal, userID uuid.UUID) (LinkCode, error) {
	code := newCode()
	var out LinkCode
	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		if err := userExists(ctx, tx, p.OrgID, userID); err != nil {
			return err
		}
		now := s.clock.Now()
		id := store.NewID()
		out = LinkCode{Code: code, ExpiresAt: now.Add(CodeTTL)}
		if _, err := tx.Exec(ctx, `
			INSERT INTO slack_link_codes (id, org_id, user_id, code_hash, created_by, created_at, expires_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`, id, p.OrgID, userID, hashCode(code), p.UserID, now, out.ExpiresAt); err != nil {
			return fmt.Errorf("slack: insert link code: %w", err)
		}
		var l audit.Log
		l.Add(audit.Entry{At: now, Actor: p.Actor(), Action: "slack.link_code.create", TargetKind: "user",
			TargetID: userID.String(), Detail: map[string]any{"link_code_id": id.String(),
				"expires_at": out.ExpiresAt.Format(time.RFC3339Nano)}})
		return l.Flush(ctx, tx)
	})
	return out, err
}

// User is the Zentri user a link names, with the role they hold now.
type User struct {
	ID     uuid.UUID   `json:"id"`
	Handle string      `json:"handle"`
	Role   domain.Role `json:"role"`
}

// Linked is the result of redeeming a link code.
type Linked struct {
	User User `json:"user"`
	// Replaced reports whether the Zentri user had another link, which this
	// one replaced.
	Replaced bool `json:"replaced"`
}

// Link redeems code for the Slack user who, as the bot's integration
// principal p vouches. It replaces the Zentri user's old link. A Slack user
// linked to someone else is refused, and the code stays unused.
func (s *Service) Link(ctx context.Context, p auth.Principal, who Identity, code string) (Linked, error) {
	code, ok := normalizeCode(code)
	if !ok {
		return Linked{}, errBadCode
	}
	var out Linked
	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		out = Linked{}
		now := s.clock.Now()
		var codeID, createdBy uuid.UUID
		err := tx.QueryRow(ctx, `
			UPDATE slack_link_codes SET used_at = $3
			WHERE code_hash = $1 AND org_id = $2 AND used_at IS NULL AND expires_at > $3
			RETURNING id, user_id, created_by`, hashCode(code), p.OrgID, now).Scan(&codeID, &out.User.ID, &createdBy)
		if errors.Is(err, pgx.ErrNoRows) {
			return errBadCode
		}
		if err != nil {
			return fmt.Errorf("slack: redeem link code: %w", err)
		}
		var role string
		if err := tx.QueryRow(ctx, `SELECT handle, role FROM users WHERE org_id = $1 AND id = $2`,
			p.OrgID, out.User.ID).Scan(&out.User.Handle, &role); err != nil {
			return fmt.Errorf("slack: link code user: %w", err)
		}
		out.User.Role = domain.Role(role)

		// There is no row lock, because zentri_app may not update
		// slack_links. Two redemptions that race for one Slack user meet at
		// the unique key on insert instead, and the loser gets
		// errLinkedElsewhere.
		var holder uuid.UUID
		err = tx.QueryRow(ctx, `
			SELECT user_id FROM slack_links WHERE org_id = $1 AND slack_team_id = $2 AND slack_user_id = $3`,
			p.OrgID, who.TeamID, who.UserID).Scan(&holder)
		switch {
		case err == nil && holder == out.User.ID:
			// Already linked this way. The code is spent, and nothing else
			// changes.
			return nil
		case err == nil:
			return errLinkedElsewhere
		case !errors.Is(err, pgx.ErrNoRows):
			return fmt.Errorf("slack: read link: %w", err)
		}

		detail := map[string]any{"link_code_id": codeID.String(), "slack_team_id": who.TeamID, "slack_user_id": who.UserID}
		var oldTeam, oldUser string
		err = tx.QueryRow(ctx, `DELETE FROM slack_links WHERE user_id = $1 RETURNING slack_team_id, slack_user_id`,
			out.User.ID).Scan(&oldTeam, &oldUser)
		switch {
		case err == nil:
			out.Replaced = true
			detail["replaced_slack_team_id"], detail["replaced_slack_user_id"] = oldTeam, oldUser
			dropped, err := dropPending(ctx, tx, p.OrgID, out.User.ID)
			if err != nil {
				return err
			}
			detail["dropped_deliveries"] = dropped
		case !errors.Is(err, pgx.ErrNoRows):
			return fmt.Errorf("slack: drop old link: %w", err)
		}
		detail["replaced"] = out.Replaced
		if _, err := tx.Exec(ctx, `
			INSERT INTO slack_links (user_id, org_id, slack_team_id, slack_user_id, linked_at, linked_by)
			VALUES ($1, $2, $3, $4, $5, $6)`, out.User.ID, p.OrgID, who.TeamID, who.UserID, now, createdBy); err != nil {
			if store.UniqueViolation(err, "slack_links_slack_user_unique") || store.UniqueViolation(err, "slack_links_pkey") {
				return errLinkedElsewhere
			}
			return fmt.Errorf("slack: insert link: %w", err)
		}
		var l audit.Log
		l.Add(audit.Entry{At: now, Actor: p.Actor(), Action: "slack.link", TargetKind: "user",
			TargetID: out.User.ID.String(), Detail: detail})
		return l.Flush(ctx, tx)
	})
	return out, err
}

// Unlink removes userID's link and reports whether there was one. Unlinking
// twice changes nothing the second time.
func (s *Service) Unlink(ctx context.Context, p auth.Principal, userID uuid.UUID) (bool, error) {
	var removed bool
	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		removed = false
		if err := userExists(ctx, tx, p.OrgID, userID); err != nil {
			return err
		}
		var team, user string
		err := tx.QueryRow(ctx, `DELETE FROM slack_links WHERE org_id = $1 AND user_id = $2
			RETURNING slack_team_id, slack_user_id`, p.OrgID, userID).Scan(&team, &user)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("slack: unlink: %w", err)
		}
		removed = true
		dropped, err := dropPending(ctx, tx, p.OrgID, userID)
		if err != nil {
			return err
		}
		var l audit.Log
		l.Add(audit.Entry{At: s.clock.Now(), Actor: p.Actor(), Action: "slack.unlink", TargetKind: "user",
			TargetID: userID.String(), Detail: map[string]any{"slack_team_id": team, "slack_user_id": user,
				"dropped_deliveries": dropped}})
		return l.Flush(ctx, tx)
	})
	return removed, err
}

// Status is a user's link, as GET /v1/me/slack-link shows it.
type Status struct {
	Linked   bool       `json:"linked"`
	TeamID   string     `json:"slack_team_id,omitempty"`
	UserID   string     `json:"slack_user_id,omitempty"`
	LinkedAt *time.Time `json:"linked_at,omitempty"`
}

// Status returns userID's link.
func (s *Service) Status(ctx context.Context, orgID, userID uuid.UUID) (Status, error) {
	var st Status
	var at time.Time
	err := s.db.QueryRow(ctx, `SELECT slack_team_id, slack_user_id, linked_at FROM slack_links
		WHERE org_id = $1 AND user_id = $2`, orgID, userID).Scan(&st.TeamID, &st.UserID, &at)
	if errors.Is(err, pgx.ErrNoRows) {
		return Status{}, nil
	}
	if err != nil {
		return Status{}, fmt.Errorf("slack: link status: %w", err)
	}
	st.Linked, st.LinkedAt = true, &at
	return st, nil
}

// Resolve returns the Zentri user who is linked to who in orgID, with their
// role now. ok is false for an unlinked Slack user.
func (s *Service) Resolve(ctx context.Context, orgID uuid.UUID, who Identity) (u User, ok bool, err error) {
	var role string
	err = s.db.QueryRow(ctx, `
		SELECT u.id, u.handle, u.role FROM slack_links l JOIN users u ON u.id = l.user_id
		WHERE l.org_id = $1 AND l.slack_team_id = $2 AND l.slack_user_id = $3 AND u.org_id = $1`,
		orgID, who.TeamID, who.UserID).Scan(&u.ID, &u.Handle, &role)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, false, nil
	}
	if err != nil {
		return User{}, false, fmt.Errorf("slack: resolve: %w", err)
	}
	u.Role = domain.Role(role)
	return u, true, nil
}

func userExists(ctx context.Context, q store.Querier, orgID, userID uuid.UUID) error {
	var one int
	err := q.QueryRow(ctx, `SELECT 1 FROM users WHERE org_id = $1 AND id = $2`, orgID, userID).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return apperr.NotFound("user")
	}
	if err != nil {
		return fmt.Errorf("slack: read user: %w", err)
	}
	return nil
}
