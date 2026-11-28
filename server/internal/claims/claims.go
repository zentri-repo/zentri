// SPDX-License-Identifier: Apache-2.0

// Package claims grants sessions exclusive write claims on paths (ADR-0005).
//
// One rule carries the design: the partial unique index
// file_claims_one_active_idx allows at most one unreleased claim per path in
// a project. Application code never decides that two sessions may hold the
// same path, so a bug here can deny a claim wrongly but cannot double-grant.
//
// Lock order, which every function here keeps to avoid deadlocks:
//  1. the session row (FOR SHARE to claim, FOR UPDATE to end the session),
//  2. claim rows in byte order of path (Go sort order, COLLATE "C" in SQL),
//  3. the audit chain lock, last.
package claims

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/pkg/paths"
	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/audit"
	"zentri.dev/zentri/server/internal/clock"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/notices"
	"zentri.dev/zentri/server/internal/oneline"
	"zentri.dev/zentri/server/internal/ratelimit"
	"zentri.dev/zentri/server/internal/store"
	"zentri.dev/zentri/server/internal/telemetry"
)

// Limits from ADR-0005 (threat T6).
const (
	DefaultTTL          = 30 * time.Minute
	MaxActivePerSession = 500
	MaxPathsPerRequest  = 500
	// conflictRetries bounds how often one path is retried when its holder
	// releases it between our insert and our read.
	conflictRetries = 3
)

// Claim is an active write claim.
type Claim struct {
	ID         uuid.UUID        `json:"id"`
	ProjectID  uuid.UUID        `json:"project_id"`
	SessionID  uuid.UUID        `json:"session_id"`
	Path       string           `json:"path"`
	Mode       domain.ClaimMode `json:"mode"`
	AcquiredAt time.Time        `json:"acquired_at"`
	ExpiresAt  time.Time        `json:"expires_at"`
	// UserHandle is the session owner. Project-wide lists fill it in.
	UserHandle string `json:"user_handle,omitempty"`
}

// Holder describes the session that holds a path another session asked for.
type Holder struct {
	SessionID  uuid.UUID  `json:"session_id"`
	UserID     uuid.UUID  `json:"user_id"`
	UserHandle string     `json:"user_handle"`
	IntentID   *uuid.UUID `json:"intent_id,omitempty"`
	// IntentSummary says what the holder is working on: its intent's summary,
	// else the intent's normalized text, cut to one line.
	IntentSummary string    `json:"intent_summary,omitempty"`
	AcquiredAt    time.Time `json:"acquired_at"`
	ExpiresAt     time.Time `json:"expires_at"`
}

// MaxIntentSummary bounds Holder.IntentSummary, in runes.
const MaxIntentSummary = 160

// Denial is a path the caller did not get.
type Denial struct {
	Path   string `json:"path"`
	Holder Holder `json:"holder"`
}

// Result is the outcome of a claim request. Each path is granted or denied
// on its own (partial grant).
type Result struct {
	Granted []Claim  `json:"granted"`
	Denied  []Denial `json:"denied"`
}

// Options change how a claim request treats denials.
type Options struct {
	// AlreadyEdited says the caller edited the paths before it asked, as an
	// edit hook reports after the fact. A denial then tells both sessions
	// with an unclaimed_edit notice instead of a claim_conflict notice.
	AlreadyEdited bool
}

// Service grants and releases claims.
type Service struct {
	db      store.DB
	clock   clock.Clock
	metrics *telemetry.Metrics
	limiter *ratelimit.Keyed
	ttl     time.Duration
}

// NewService returns a claim service with the default TTL and limits.
func NewService(db store.DB, c clock.Clock, m *telemetry.Metrics) *Service {
	return &Service{db: db, clock: c, metrics: m, limiter: ratelimit.New(ratelimit.ClaimRequests, c), ttl: DefaultTTL}
}

// TTL is how long a claim lives without a heartbeat.
func (s *Service) TTL() time.Duration { return s.ttl }

// sessionInfo is the claiming session, read under FOR SHARE.
type sessionInfo struct {
	id, projectID, userID uuid.UUID
	status                domain.SessionStatus
	intentID              *uuid.UUID
	handle                string
	caseInsensitive       bool
}

func lockSession(ctx context.Context, tx pgx.Tx, id uuid.UUID) (sessionInfo, error) {
	si := sessionInfo{id: id}
	var status string
	err := tx.QueryRow(ctx, `
		SELECT s.status, s.project_id, s.user_id, s.intent_id, u.handle, p.case_insensitive_paths
		FROM sessions s
		JOIN projects p ON p.id = s.project_id
		JOIN users u ON u.id = s.user_id
		WHERE s.id = $1
		FOR SHARE OF s`, id).Scan(&status, &si.projectID, &si.userID, &si.intentID, &si.handle, &si.caseInsensitive)
	if errors.Is(err, pgx.ErrNoRows) {
		return si, apperr.NotFound("session")
	}
	si.status = domain.SessionStatus(status)
	return si, err
}

// normalize cleans, dedupes, and sorts request paths. Sorting is what keeps
// overlapping requests from deadlocking.
func normalize(raw []string, caseInsensitive bool) ([]string, error) {
	if len(raw) == 0 {
		return nil, apperr.Invalid("paths must not be empty")
	}
	if len(raw) > MaxPathsPerRequest {
		return nil, apperr.Invalid(fmt.Sprintf("at most %d paths per request", MaxPathsPerRequest))
	}
	out := make([]string, 0, len(raw))
	for i, p := range raw {
		n, err := paths.Normalize(p, paths.Options{CaseInsensitive: caseInsensitive})
		if err != nil {
			return nil, apperr.Invalid(fmt.Sprintf("paths[%d]: %v", i, err))
		}
		out = append(out, n)
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

type expiredClaim struct {
	path      string
	sessionID uuid.UUID
}

// Request claims paths for a session. Granted claims expire after the TTL
// unless a heartbeat renews them.
func (s *Service) Request(ctx context.Context, actor audit.Actor, sessionID uuid.UUID, raw []string, opts Options) (Result, error) {
	var res Result
	var renewed, expired int
	// charged survives a retried transaction, so a retry never costs the
	// session a second token.
	charged := false
	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		res = Result{Granted: []Claim{}, Denied: []Denial{}}
		renewed, expired = 0, 0
		now := s.clock.Now()
		until := now.Add(s.ttl)

		si, err := lockSession(ctx, tx, sessionID)
		if err != nil {
			return err
		}
		switch {
		case si.status.Terminal():
			return apperr.Conflict("session_ended", "the session has ended")
		case si.status == domain.SessionWaitingHuman:
			return apperr.Conflict("session_waiting", "a session waiting for a human holds no claims. Set it running first.")
		}
		want, err := normalize(raw, si.caseInsensitive)
		if err != nil {
			return err
		}
		held, err := checkQuota(ctx, tx, sessionID, want, now)
		if err != nil {
			return err
		}
		// Renewing claims the session already holds is free, so an edit hook
		// can renew on every edit. A request with any new path costs a token.
		if held < len(want) && !charged {
			if ok, _ := s.limiter.Allow(sessionID.String()); !ok {
				s.metrics.RateLimited("claims")
				return apperr.TooMany("claim_rate_limited", "at most 60 claim requests a minute per session")
			}
			charged = true
		}

		var expiredList []expiredClaim
		var renewedPaths []string
		for _, path := range want {
			out, err := claimOne(ctx, tx, si, path, now, until)
			if err != nil {
				return err
			}
			expiredList = append(expiredList, out.expired...)
			switch {
			case out.granted != nil:
				res.Granted = append(res.Granted, *out.granted)
				if out.renewed {
					renewedPaths = append(renewedPaths, path)
				}
			case out.denied != nil:
				res.Denied = append(res.Denied, *out.denied)
			}
		}
		renewed, expired = len(renewedPaths), len(expiredList)

		if err := writeConflictNotices(ctx, tx, now, si, res.Denied, opts.AlreadyEdited); err != nil {
			return err
		}
		var l audit.Log
		entry := requestEntry(now, actor, si, res, renewedPaths, expiredList)
		if opts.AlreadyEdited {
			entry.Detail["already_edited"] = true
		}
		l.Add(entry)
		return l.Flush(ctx, tx)
	})
	if err != nil {
		return Result{}, err
	}
	s.metrics.Claims("granted", len(res.Granted)-renewed)
	s.metrics.Claims("renewed", renewed)
	s.metrics.Claims("denied", len(res.Denied))
	s.metrics.Claims("expired", expired)
	return res, nil
}

func checkQuota(ctx context.Context, tx pgx.Tx, sessionID uuid.UUID, want []string, now time.Time) (held int, err error) {
	var active int
	err = tx.QueryRow(ctx, `
		SELECT count(*), count(*) FILTER (WHERE path = ANY($2))
		FROM file_claims
		WHERE session_id = $1 AND released_at IS NULL AND expires_at > $3`, sessionID, want, now).Scan(&active, &held)
	if err != nil {
		return 0, fmt.Errorf("claims: count: %w", err)
	}
	if active+len(want)-held > MaxActivePerSession {
		return 0, apperr.TooMany("claim_quota_exceeded",
			fmt.Sprintf("a session may hold at most %d claims. It holds %d.", MaxActivePerSession, active))
	}
	return held, nil
}

type oneResult struct {
	granted *Claim
	renewed bool
	denied  *Denial
	expired []expiredClaim
}

// claimOne runs the per-path steps of ADR-0005: expire a stale holder, try
// the insert, and on conflict either renew our own claim or report the
// holder.
func claimOne(ctx context.Context, tx pgx.Tx, si sessionInfo, path string, now, until time.Time) (oneResult, error) {
	var out oneResult
	for range conflictRetries {
		rows, err := tx.Query(ctx, `
			UPDATE file_claims SET released_at = $3, release_reason = 'expired'
			WHERE project_id = $1 AND path = $2 AND released_at IS NULL AND expires_at <= $3
			RETURNING session_id`, si.projectID, path, now)
		if err != nil {
			return out, fmt.Errorf("claims: expire: %w", err)
		}
		gone, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return out, fmt.Errorf("claims: expire: %w", err)
		}
		for _, sid := range gone {
			out.expired = append(out.expired, expiredClaim{path: path, sessionID: sid})
		}

		c := Claim{ID: store.NewID(), ProjectID: si.projectID, SessionID: si.id, Path: path,
			Mode: domain.ClaimWrite, AcquiredAt: now, ExpiresAt: until}
		tag, err := tx.Exec(ctx, `
			INSERT INTO file_claims (id, project_id, session_id, path, mode, acquired_at, expires_at)
			VALUES ($1, $2, $3, $4, 'write', $5, $6)
			ON CONFLICT (project_id, path) WHERE released_at IS NULL DO NOTHING`,
			c.ID, c.ProjectID, c.SessionID, c.Path, now, until)
		if err != nil {
			return out, fmt.Errorf("claims: insert: %w", err)
		}
		if tag.RowsAffected() == 1 {
			out.granted = &c
			return out, nil
		}

		var h Holder
		var claimID uuid.UUID
		var summary *string
		err = tx.QueryRow(ctx, `
			SELECT c.id, c.session_id, c.acquired_at, c.expires_at, s.user_id, u.handle, s.intent_id,
			       COALESCE(i.summary, i.normalized_text)
			FROM file_claims c
			JOIN sessions s ON s.id = c.session_id
			JOIN users u ON u.id = s.user_id
			LEFT JOIN intents i ON i.id = s.intent_id
			WHERE c.project_id = $1 AND c.path = $2 AND c.released_at IS NULL
			FOR UPDATE OF c`, si.projectID, path).Scan(
			&claimID, &h.SessionID, &h.AcquiredAt, &h.ExpiresAt, &h.UserID, &h.UserHandle, &h.IntentID, &summary)
		if summary != nil {
			h.IntentSummary = oneline.Truncate(oneline.Clean(*summary), MaxIntentSummary)
		}
		if errors.Is(err, pgx.ErrNoRows) {
			continue // The holder released it after our insert. Try again.
		}
		if err != nil {
			return out, fmt.Errorf("claims: read holder: %w", err)
		}
		if !now.Before(h.ExpiresAt) {
			continue // It expired after our first step. The next pass expires it.
		}
		if h.SessionID == si.id {
			c.ID, c.AcquiredAt = claimID, h.AcquiredAt
			if err := tx.QueryRow(ctx, `
				UPDATE file_claims SET expires_at = GREATEST(expires_at, $2) WHERE id = $1
				RETURNING expires_at`, claimID, until).Scan(&c.ExpiresAt); err != nil {
				return out, fmt.Errorf("claims: renew: %w", err)
			}
			out.granted, out.renewed = &c, true
			return out, nil
		}
		out.denied = &Denial{Path: path, Holder: h}
		return out, nil
	}
	return out, apperr.Conflict("claim_contended", "the path "+path+" changed hands repeatedly. Try again.")
}

// writeConflictNotices tells both sides of every denial, one notice per
// pair of sessions. A denial of a path the requester already edited is an
// unclaimed edit, which both sessions need to hear about first.
func writeConflictNotices(ctx context.Context, tx pgx.Tx, now time.Time, si sessionInfo, denied []Denial, edited bool) error {
	type group struct {
		holder Holder
		paths  []string
	}
	var order []uuid.UUID
	groups := map[uuid.UUID]*group{}
	for _, d := range denied {
		g, ok := groups[d.Holder.SessionID]
		if !ok {
			g = &group{holder: d.Holder}
			groups[d.Holder.SessionID] = g
			order = append(order, d.Holder.SessionID)
		}
		g.paths = append(g.paths, d.Path)
	}
	kind, role, asked := domain.NoticeClaimConflict, "requester", "asked for"
	if edited {
		kind, role, asked = domain.NoticeUnclaimedEdit, "editor", "edited"
	}
	requester := map[string]any{"session_id": si.id, "user_id": si.userID, "user_handle": si.handle, "intent_id": si.intentID}
	for _, sid := range order {
		g := groups[sid]
		holder := map[string]any{"session_id": g.holder.SessionID, "user_id": g.holder.UserID,
			"user_handle": g.holder.UserHandle, "intent_id": g.holder.IntentID}
		if err := notices.Insert(ctx, tx, now, si.id, kind, notices.DedupKey(role, sid, g.paths), map[string]any{
			"role": role, "paths": g.paths, "holder": holder,
			"message": fmt.Sprintf("%d path(s) are held by %s's session", len(g.paths), g.holder.UserHandle),
		}); err != nil {
			return err
		}
		if err := notices.Insert(ctx, tx, now, sid, kind, notices.DedupKey("holder", si.id, g.paths), map[string]any{
			"role": "holder", "paths": g.paths, role: requester,
			"message": fmt.Sprintf("%s's session %s %d path(s) you hold", si.handle, asked, len(g.paths)),
		}); err != nil {
			return err
		}
	}
	return nil
}

func requestEntry(now time.Time, actor audit.Actor, si sessionInfo, res Result, renewed []string, expired []expiredClaim) audit.Entry {
	granted := []string{}
	for _, c := range res.Granted {
		granted = append(granted, c.Path)
	}
	denied := []any{}
	for _, d := range res.Denied {
		denied = append(denied, map[string]any{"path": d.Path, "holder_session_id": d.Holder.SessionID.String()})
	}
	exp := []any{}
	for _, e := range expired {
		exp = append(exp, map[string]any{"path": e.path, "session_id": e.sessionID.String()})
	}
	if renewed == nil {
		renewed = []string{}
	}
	pid := si.projectID
	return audit.Entry{At: now, Actor: actor, Action: "claim.request", ProjectID: &pid,
		TargetKind: "session", TargetID: si.id.String(),
		Detail: map[string]any{"granted": granted, "renewed": renewed, "denied": denied, "expired": exp}}
}
