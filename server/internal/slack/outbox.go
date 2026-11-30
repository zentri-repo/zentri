// SPDX-License-Identifier: Apache-2.0

package slack

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/auth"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/store"
)

// Outbox limits (ADR-0010 section 6).
const (
	MaxLease        = 50
	MinLeaseSeconds = 10
	MaxLeaseSeconds = 300
	// MaxAttempts leases make a row dead, whether or not the bot acked them.
	MaxAttempts = 8
	// MaxBackoff caps the delay before a retry.
	MaxBackoff = 15 * time.Minute
	// maxRetryAfter bounds the Retry-After the bot may pass on.
	maxRetryAfter = 24 * 60 * 60
)

// Metric outcomes.
const (
	outcomeDelivered = "delivered"
	outcomeRetried   = "retried"
	outcomeDead      = "dead"
)

// EnqueueUser writes, inside tx, one delivery of a user notice for userID's
// Slack link. A user with no link gets nothing. payload is the notice's
// payload, already a JSON object. notices.InsertUser is its only caller, so
// a user notice and its delivery are written together.
func EnqueueUser(ctx context.Context, tx pgx.Tx, now time.Time, userID uuid.UUID, kind domain.NoticeKind, text string,
	payload json.RawMessage) error {
	if _, err := tx.Exec(ctx, `
		INSERT INTO slack_deliveries (id, org_id, user_id, slack_team_id, slack_user_id, kind, text, payload,
			status, attempts, next_attempt_at, created_at)
		SELECT $1, org_id, user_id, slack_team_id, slack_user_id, $3, $4, $5, 'pending', 0, $6, $6
		FROM slack_links WHERE user_id = $2`, store.NewID(), userID, string(kind), text, []byte(payload), now); err != nil {
		return fmt.Errorf("slack: enqueue: %w", err)
	}
	return nil
}

// dropPending ends userID's pending deliveries when their link goes away.
// Each row names the Slack user it was written for, so without this an
// unlinked Slack user would still get the notices. A row the bot holds now
// may still post once. Its ack then finds the row dead.
func dropPending(ctx context.Context, tx pgx.Tx, orgID, userID uuid.UUID) (int64, error) {
	tag, err := tx.Exec(ctx, `
		UPDATE slack_deliveries SET status = 'dead', leased_until = NULL
		WHERE org_id = $1 AND user_id = $2 AND status = 'pending'`, orgID, userID)
	if err != nil {
		return 0, fmt.Errorf("slack: drop pending deliveries: %w", err)
	}
	return tag.RowsAffected(), nil
}

// Delivery is one leased row, as the bot sees it.
type Delivery struct {
	ID      uuid.UUID `json:"id"`
	LeaseID uuid.UUID `json:"lease_id"`
	// Attempt counts leases, this one included.
	Attempt     int             `json:"attempt"`
	TeamID      string          `json:"team_id"`
	SlackUserID string          `json:"slack_user_id"`
	Kind        string          `json:"kind"`
	Text        string          `json:"text"`
	Payload     json.RawMessage `json:"payload"`
	CreatedAt   time.Time       `json:"created_at"`
	due         time.Time
}

// Lease hands the bot up to max due rows of its org for leaseSeconds. A row
// is due when it is pending, its next attempt has come, and no lease holds
// it. Each leased row gets a fresh lease ID and one more attempt. A row whose
// last lease ran out without an ack becomes dead here.
func (s *Service) Lease(ctx context.Context, p auth.Principal, maxRows, leaseSeconds int) ([]Delivery, error) {
	if maxRows < 1 || maxRows > MaxLease {
		return nil, apperr.Invalid(fmt.Sprintf("max must be 1-%d", MaxLease))
	}
	if leaseSeconds < MinLeaseSeconds || leaseSeconds > MaxLeaseSeconds {
		return nil, apperr.Invalid(fmt.Sprintf("lease_seconds must be %d-%d", MinLeaseSeconds, MaxLeaseSeconds))
	}
	var out []Delivery
	var dead int64
	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		out = nil
		now := s.clock.Now()
		tag, err := tx.Exec(ctx, `
			UPDATE slack_deliveries SET status = 'dead', leased_until = NULL
			WHERE org_id = $1 AND status = 'pending' AND attempts >= $2 AND leased_until <= $3`,
			p.OrgID, MaxAttempts, now)
		if err != nil {
			return fmt.Errorf("slack: expire deliveries: %w", err)
		}
		dead = tag.RowsAffected()
		rows, err := tx.Query(ctx, `
			WITH due AS (
				SELECT id FROM slack_deliveries
				WHERE org_id = $1 AND status = 'pending' AND attempts < $2 AND next_attempt_at <= $3
					AND (leased_until IS NULL OR leased_until <= $3)
				ORDER BY next_attempt_at, id
				LIMIT $4
				FOR UPDATE SKIP LOCKED
			)
			UPDATE slack_deliveries d
			SET lease_id = gen_random_uuid(), leased_until = $5, attempts = d.attempts + 1
			FROM due
			WHERE d.id = due.id AND d.status = 'pending' AND (d.leased_until IS NULL OR d.leased_until <= $3)
			RETURNING d.id, d.lease_id, d.attempts, d.slack_team_id, d.slack_user_id, d.kind, d.text, d.payload,
				d.created_at, d.next_attempt_at`,
			p.OrgID, MaxAttempts, now, maxRows, now.Add(time.Duration(leaseSeconds)*time.Second))
		if err != nil {
			return fmt.Errorf("slack: lease: %w", err)
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Delivery, error) {
			var d Delivery
			err := r.Scan(&d.ID, &d.LeaseID, &d.Attempt, &d.TeamID, &d.SlackUserID, &d.Kind, &d.Text, &d.Payload,
				&d.CreatedAt, &d.due)
			return d, err
		})
		if err != nil {
			return fmt.Errorf("slack: lease: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.metrics.SlackDelivery(outcomeDead, int(dead))
	// RETURNING has no order.
	slices.SortFunc(out, func(a, b Delivery) int {
		return cmp.Or(a.due.Compare(b.due), cmp.Compare(a.ID.String(), b.ID.String()))
	})
	if out == nil {
		out = []Delivery{}
	}
	return out, nil
}

// Outcome is how one delivery attempt ended, as the bot reports it.
type Outcome string

// The outcomes. retry is for errors that may pass, failed for permanent ones.
const (
	OutcomeDelivered Outcome = "delivered"
	OutcomeRetry     Outcome = "retry"
	OutcomeFailed    Outcome = "failed"
)

// Ack is the bot's report on one leased row.
type Ack struct {
	LeaseID           uuid.UUID                 `json:"lease_id"`
	Outcome           Outcome                   `json:"outcome"`
	ErrorType         *domain.DeliveryErrorType `json:"error_type"`
	RetryAfterSeconds *int                      `json:"retry_after_seconds"`
}

// AckResult is a row's state after an ack.
type AckResult struct {
	Status        domain.DeliveryStatus `json:"status"`
	NextAttemptAt *time.Time            `json:"next_attempt_at,omitempty"`
}

var errLeaseLost = apperr.Conflict("lease_lost", "the lease on this delivery is no longer current")

// DeliveryOrg is the org that owns delivery id. The API authorizes an ack
// against it, so a delivery in another org reads as missing.
func (s *Service) DeliveryOrg(ctx context.Context, id uuid.UUID) (uuid.UUID, error) {
	var org uuid.UUID
	err := s.db.QueryRow(ctx, `SELECT org_id FROM slack_deliveries WHERE id = $1`, id).Scan(&org)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, apperr.NotFound("delivery")
	}
	if err != nil {
		return uuid.Nil, fmt.Errorf("slack: read delivery: %w", err)
	}
	return org, nil
}

// Acknowledge records the outcome of one attempt. The lease ID must be the
// row's current one, or the ack is refused with 409 lease_lost. An ack of a
// closed row, or a repeated ack of the same lease, changes nothing and
// returns the row's state.
func (s *Service) Acknowledge(ctx context.Context, p auth.Principal, id uuid.UUID, in Ack) (AckResult, error) {
	if in.LeaseID == uuid.Nil {
		return AckResult{}, apperr.Invalid("lease_id is required")
	}
	if in.Outcome != OutcomeDelivered && in.Outcome != OutcomeRetry && in.Outcome != OutcomeFailed {
		return AckResult{}, apperr.Invalid("outcome must be delivered, retry, or failed")
	}
	if in.ErrorType != nil && !in.ErrorType.Valid() {
		return AckResult{}, apperr.Invalid("unknown error_type")
	}
	retryAfter := time.Duration(0)
	if in.RetryAfterSeconds != nil {
		if *in.RetryAfterSeconds < 0 || *in.RetryAfterSeconds > maxRetryAfter {
			return AckResult{}, apperr.Invalid(fmt.Sprintf("retry_after_seconds must be 0-%d", maxRetryAfter))
		}
		retryAfter = time.Duration(*in.RetryAfterSeconds) * time.Second
	}
	var res AckResult
	var outcome string
	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		outcome = ""
		now := s.clock.Now()
		var status string
		var attempts int
		var lease *uuid.UUID
		var leasedUntil *time.Time
		var next time.Time
		err := tx.QueryRow(ctx, `
			SELECT status, attempts, lease_id, leased_until, next_attempt_at FROM slack_deliveries
			WHERE org_id = $1 AND id = $2 FOR UPDATE`, p.OrgID, id).Scan(&status, &attempts, &lease, &leasedUntil, &next)
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.NotFound("delivery")
		}
		if err != nil {
			return fmt.Errorf("slack: read delivery: %w", err)
		}
		res = AckResult{Status: domain.DeliveryStatus(status)}
		if res.Status != domain.DeliveryPending {
			return nil
		}
		if lease == nil || *lease != in.LeaseID {
			return errLeaseLost
		}
		if leasedUntil == nil {
			// This lease was already acked with retry.
			res.NextAttemptAt = &next
			return nil
		}
		var errType *string
		if in.ErrorType != nil {
			t := string(*in.ErrorType)
			errType = &t
		}
		switch {
		case in.Outcome == OutcomeDelivered:
			res.Status, outcome = domain.DeliveryDelivered, outcomeDelivered
			_, err = tx.Exec(ctx, `
				UPDATE slack_deliveries SET status = 'delivered', delivered_at = $3, leased_until = NULL
				WHERE id = $1 AND status = 'pending' AND lease_id = $2`, id, in.LeaseID, now)
		case in.Outcome == OutcomeFailed || attempts >= MaxAttempts:
			res.Status, outcome = domain.DeliveryDead, outcomeDead
			_, err = tx.Exec(ctx, `
				UPDATE slack_deliveries SET status = 'dead', leased_until = NULL,
					last_error_type = coalesce($3, last_error_type)
				WHERE id = $1 AND status = 'pending' AND lease_id = $2`, id, in.LeaseID, errType)
		default:
			next = now.Add(backoff(s.retryBase, attempts, retryAfter))
			res.NextAttemptAt, outcome = &next, outcomeRetried
			_, err = tx.Exec(ctx, `
				UPDATE slack_deliveries SET next_attempt_at = $3, leased_until = NULL,
					last_error_type = coalesce($4, last_error_type)
				WHERE id = $1 AND status = 'pending' AND lease_id = $2 AND leased_until IS NOT NULL`,
				id, in.LeaseID, next, errType)
		}
		if err != nil {
			return fmt.Errorf("slack: ack: %w", err)
		}
		return nil
	})
	if err != nil {
		return AckResult{}, err
	}
	if outcome != "" {
		s.metrics.SlackDelivery(outcome, 1)
	}
	return res, nil
}

// backoff is the delay before the next attempt after attempts tries: the
// larger of retryAfter and base doubled per earlier attempt, at most
// MaxBackoff.
func backoff(base time.Duration, attempts int, retryAfter time.Duration) time.Duration {
	d := base
	for i := 1; i < attempts && d < MaxBackoff; i++ {
		d *= 2
	}
	return min(max(d, retryAfter), MaxBackoff)
}
