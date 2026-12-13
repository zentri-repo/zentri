// SPDX-License-Identifier: Apache-2.0

package auth

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/audit"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/store"
)

// zt join follows the OAuth device flow (RFC 8628) without being OAuth: a
// terminal holds a device code, a person types or confirms a short user code
// in the browser, and the terminal collects its token (ADR-0028).
const (
	JoinTTL = 10 * time.Minute
	// A terminal polls every joinPoll. Each poll that comes too early adds
	// joinPollStep, up to joinPollMax.
	joinPoll     = 5 * time.Second
	joinPollStep = 5 * time.Second
	joinPollMax  = 60 * time.Second
	// joinPollSlack forgives a poll that the network delivered early.
	joinPollSlack = time.Second
	// maxComputer bounds what a terminal says about its computer.
	maxComputer = 64

	// JoinPrefix starts every device code.
	JoinPrefix = "ztjoin_"
	// userCodeLetters has no vowels, so a code spells no word, and no digits,
	// so none is mistaken for a letter. 20 letters in 8 places is 34 bits.
	userCodeLetters = "BCDFGHJKLMNPQRSTVWXZ"
	userCodeLen     = 8
)

// projectName mirrors the join_requests_project_name_check constraint.
var projectName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// errBadJoinCode covers unknown, expired, decided and used codes alike, so a
// guess learns nothing.
var errBadJoinCode = &apperr.Error{Status: http.StatusNotFound, Code: "join_code_not_found",
	Message: "This code is not valid any more. Run zt join again to get a new one."}

// JoinStart is what a terminal says about itself when it asks to join.
type JoinStart struct {
	Project  string
	Computer string
	System   string
	// Address is where the coordinator saw the request come from.
	Address string
}

// JoinStarted is what the terminal gets back. The device code is its proof
// later that it made the request.
type JoinStarted struct {
	DeviceCode string
	UserCode   string
	ExpiresIn  time.Duration
	Interval   time.Duration
}

// JoinRequest is an open request, as the person deciding it sees it.
type JoinRequest struct {
	UserCode  string
	Project   string
	Computer  string
	System    string
	Address   string
	ExpiresAt time.Time
	// ProjectID is nil when the caller's org has no project of that name.
	ProjectID *uuid.UUID

	id uuid.UUID
}

// JoinStatus is the answer to a poll.
type JoinStatus string

// Poll answers. JoinExpired also stands for a code that is unknown or was
// collected already.
const (
	JoinPending  JoinStatus = "pending"
	JoinSlowDown JoinStatus = "slow_down"
	JoinDenied   JoinStatus = "denied"
	JoinExpired  JoinStatus = "expired"
	JoinApproved JoinStatus = "approved"
)

// JoinPoll is the state of a request. Redeemed is set only once, with
// JoinApproved.
type JoinPoll struct {
	Status   JoinStatus
	Interval time.Duration
	Redeemed *Redeemed
}

// StartJoin opens a join request. Nobody has signed in yet, so it does not
// say whether the project exists.
func (s *Service) StartJoin(ctx context.Context, in JoinStart) (JoinStarted, error) {
	if !projectName.MatchString(in.Project) {
		return JoinStarted{}, apperr.Invalid("project must match " + projectName.String())
	}
	device, err := newSecret(JoinPrefix)
	if err != nil {
		return JoinStarted{}, err
	}
	now := s.clock.Now()
	// Two open requests share a user code about once in 25 billion.
	for range 3 {
		code, err := newUserCode()
		if err != nil {
			return JoinStarted{}, err
		}
		_, err = s.db.Exec(ctx, `
			INSERT INTO join_requests (id, device_code_hash, user_code_hash, project_name, computer_name, computer_system,
				address, poll_seconds, created_at, expires_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
			store.NewID(), device.Hash, Hash(code), in.Project, plainText(in.Computer), plainText(in.System),
			in.Address, int(joinPoll/time.Second), now, now.Add(JoinTTL))
		if store.UniqueViolation(err, "join_requests_user_code_key") {
			continue
		}
		if err != nil {
			return JoinStarted{}, fmt.Errorf("auth: start join: %w", err)
		}
		return JoinStarted{DeviceCode: device.Value, UserCode: FormatUserCode(code), ExpiresIn: JoinTTL, Interval: joinPoll}, nil
	}
	return JoinStarted{}, errors.New("auth: start join: no free user code")
}

// LookupJoin finds the open request behind a user code, for the person
// about to decide it.
func (s *Service) LookupJoin(ctx context.Context, p Principal, userCode string) (JoinRequest, error) {
	return lookupJoin(ctx, s.db, p, userCode, s.clock.Now())
}

func lookupJoin(ctx context.Context, q store.Querier, p Principal, userCode string, now time.Time) (JoinRequest, error) {
	code, ok := normalizeUserCode(userCode)
	if !ok {
		return JoinRequest{}, errBadJoinCode
	}
	r := JoinRequest{UserCode: FormatUserCode(code)}
	err := q.QueryRow(ctx, `
		SELECT j.id, j.project_name, j.computer_name, j.computer_system, j.address, j.expires_at, p.id
		FROM join_requests j LEFT JOIN projects p ON p.org_id = $2 AND p.name = j.project_name
		WHERE j.user_code_hash = $1 AND j.expires_at > $3 AND j.approved_at IS NULL AND j.denied_at IS NULL`,
		Hash(code), p.OrgID, now).Scan(&r.id, &r.Project, &r.Computer, &r.System, &r.Address, &r.ExpiresAt, &r.ProjectID)
	if errors.Is(err, pgx.ErrNoRows) {
		return JoinRequest{}, errBadJoinCode
	}
	if err != nil {
		return JoinRequest{}, fmt.Errorf("auth: look up join: %w", err)
	}
	return r, nil
}

// DecideJoin approves or denies the request behind a user code, as the
// signed-in person. An approval makes no token: the terminal collects it.
func (s *Service) DecideJoin(ctx context.Context, p Principal, userCode string, approve bool) (JoinRequest, error) {
	var out JoinRequest
	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		now := s.clock.Now()
		r, err := lookupJoin(ctx, tx, p, userCode, now)
		if err != nil {
			return err
		}
		action, column := "join.deny", "denied_at"
		if approve {
			if r.ProjectID == nil {
				return apperr.NotFound("project " + r.Project)
			}
			action, column = "join.approve", "approved_at"
		}
		tag, err := tx.Exec(ctx, `UPDATE join_requests SET user_id = $2, `+column+` = $3
			WHERE id = $1 AND approved_at IS NULL AND denied_at IS NULL`, r.id, p.UserID, now)
		if err != nil {
			return fmt.Errorf("auth: decide join: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return errBadJoinCode // Decided in another tab meanwhile.
		}
		var l audit.Log
		l.Add(audit.Entry{At: now, Actor: p.Actor(), Action: action, ProjectID: r.ProjectID,
			TargetKind: "join_request", TargetID: r.id.String(), Detail: joinDetail(r)})
		out = r
		return l.Flush(ctx, tx)
	})
	return out, err
}

func joinDetail(r JoinRequest) map[string]any {
	return map[string]any{"project": r.Project, "computer": r.Computer, "system": r.System, "address": r.Address}
}

// PollJoin tells the terminal that holds deviceCode how its request stands.
// The first poll after an approval issues the user token, under the role the
// person has at that moment, and spends the request.
func (s *Service) PollJoin(ctx context.Context, deviceCode string) (JoinPoll, error) {
	var out JoinPoll
	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		now := s.clock.Now()
		var r JoinRequest
		var seconds int
		var lastPolled, approvedAt, deniedAt, claimedAt *time.Time
		var userID *uuid.UUID
		err := tx.QueryRow(ctx, `
			SELECT id, project_name, computer_name, computer_system, address, expires_at,
			       poll_seconds, last_polled_at, user_id, approved_at, denied_at, claimed_at
			FROM join_requests WHERE device_code_hash = $1 FOR UPDATE`, Hash(deviceCode)).
			Scan(&r.id, &r.Project, &r.Computer, &r.System, &r.Address, &r.ExpiresAt,
				&seconds, &lastPolled, &userID, &approvedAt, &deniedAt, &claimedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			out = JoinPoll{Status: JoinExpired}
			return nil
		}
		if err != nil {
			return fmt.Errorf("auth: poll join: %w", err)
		}
		switch {
		case claimedAt != nil || !now.Before(r.ExpiresAt):
			out = JoinPoll{Status: JoinExpired}
			return nil
		case deniedAt != nil:
			out = JoinPoll{Status: JoinDenied}
			return nil
		case approvedAt != nil:
			red, err := claimJoin(ctx, tx, now, r, *userID)
			out = JoinPoll{Status: JoinApproved, Redeemed: &red}
			return err
		}
		interval := time.Duration(seconds) * time.Second
		out = JoinPoll{Status: JoinPending}
		if lastPolled != nil && now.Sub(*lastPolled) < interval-joinPollSlack {
			out.Status = JoinSlowDown
			interval = min(interval+joinPollStep, joinPollMax)
		}
		out.Interval = interval
		_, err = tx.Exec(ctx, `UPDATE join_requests SET last_polled_at = $2, poll_seconds = $3 WHERE id = $1`,
			r.id, now, int(interval/time.Second))
		if err != nil {
			return fmt.Errorf("auth: poll join: %w", err)
		}
		return nil
	})
	if err != nil {
		return JoinPoll{}, err
	}
	return out, nil
}

// claimJoin spends an approved request, whose row the caller has locked, and
// issues the token.
func claimJoin(ctx context.Context, tx pgx.Tx, now time.Time, r JoinRequest, userID uuid.UUID) (Redeemed, error) {
	if _, err := tx.Exec(ctx, `UPDATE join_requests SET claimed_at = $2 WHERE id = $1`, r.id, now); err != nil {
		return Redeemed{}, fmt.Errorf("auth: claim join: %w", err)
	}
	var l audit.Log
	l.Add(audit.Entry{At: now, Actor: audit.Actor{Kind: domain.ActorUser, ID: &userID}, Action: "join.redeem",
		TargetKind: "join_request", TargetID: r.id.String(), Detail: joinDetail(r)})
	out, err := issueUserToken(ctx, tx, &l, now, userID, domain.TokenUser, "zt@"+r.Computer, UserTokenTTL)
	if err != nil {
		return Redeemed{}, err
	}
	return out, l.Flush(ctx, tx)
}

// PruneJoins deletes the requests that expired more than an hour ago
// (migration 00029) and returns how many it deleted.
func (s *Service) PruneJoins(ctx context.Context) (int64, error) {
	var n int64
	if err := s.db.QueryRow(ctx, `SELECT prune_join_requests()`).Scan(&n); err != nil {
		return 0, fmt.Errorf("auth: prune join requests: %w", err)
	}
	return n, nil
}

// RunJoinPrune prunes join requests every interval until ctx ends.
func (s *Service) RunJoinPrune(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if _, err := s.PruneJoins(ctx); err != nil && ctx.Err() == nil {
				s.log.Error("prune join requests", "error", err)
			}
		}
	}
}

// newUserCode returns userCodeLen random letters, without the dash.
func newUserCode() (string, error) {
	b := make([]byte, userCodeLen)
	for i := range b {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(userCodeLetters))))
		if err != nil {
			return "", err
		}
		b[i] = userCodeLetters[n.Int64()]
	}
	return string(b), nil
}

// FormatUserCode shows a user code as two groups of four.
func FormatUserCode(code string) string { return code[:userCodeLen/2] + "-" + code[userCodeLen/2:] }

// normalizeUserCode accepts a user code in any case and with any spacing.
func normalizeUserCode(s string) (string, bool) {
	if len(s) > maxComputer {
		return "", false
	}
	var b strings.Builder
	for _, r := range strings.ToUpper(s) {
		switch {
		case strings.ContainsRune(userCodeLetters, r):
			b.WriteRune(r)
		case r == '-' || unicode.IsSpace(r):
		default:
			return "", false
		}
	}
	return b.String(), b.Len() == userCodeLen
}

// plainText makes what a terminal says about itself safe to show: no
// control, formatting or direction characters, and at most maxComputer
// characters.
func plainText(s string) string {
	var out []rune
	for _, r := range strings.ToValidUTF8(s, "") {
		if unicode.IsPrint(r) && len(out) < maxComputer {
			out = append(out, r)
		}
	}
	if t := strings.TrimSpace(string(out)); t != "" {
		return t
	}
	return "unknown"
}
