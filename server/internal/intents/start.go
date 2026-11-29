// SPDX-License-Identifier: Apache-2.0

package intents

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/audit"
	"zentri.dev/zentri/server/internal/auth"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/sessions"
	"zentri.dev/zentri/server/internal/store"
)

// StartResult is a started queued intent: the shape of an active
// registration, plus the intent it waited on when it had one.
type StartResult struct {
	Registered bool              `json:"registered"`
	Intent     *Intent           `json:"intent"`
	Session    *sessions.Session `json:"session"`
	Token      string            `json:"token,omitempty"`
	TokenInfo  *auth.TokenInfo   `json:"token_info,omitempty"`
	WaitedOn   *WaitedOn         `json:"waited_on,omitempty"`
}

// WaitedOn is the intent a queued intent waited on, as it is now.
type WaitedOn struct {
	IntentID uuid.UUID           `json:"intent_id"`
	Status   domain.IntentStatus `json:"status"`
}

// Start runs a queued intent now. The caller has been authorized on in. In
// one transaction it makes the intent active and creates its session for the
// caller. It does not require the intent it waited on to have ended: the
// caller decides.
func (s *Service) Start(ctx context.Context, caller auth.Principal, in Intent) (StartResult, error) {
	id := in.ID
	var out StartResult
	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		out = StartResult{}
		var status string
		var matched *uuid.UUID
		err := tx.QueryRow(ctx, `SELECT status, matched_intent_id FROM intents WHERE id = $1 FOR NO KEY UPDATE`,
			id).Scan(&status, &matched)
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.NotFound("intent")
		}
		if err != nil {
			return fmt.Errorf("intents: lock: %w", err)
		}
		if domain.IntentStatus(status) != domain.IntentQueued {
			return apperr.Conflict("intent_not_queued", fmt.Sprintf("the intent is %s, not queued", status))
		}
		now := s.clock.Now()
		if _, err := tx.Exec(ctx, `UPDATE intents SET status = 'active' WHERE id = $1`, id); err != nil {
			return fmt.Errorf("intents: start: %w", err)
		}
		var l audit.Log
		created, err := sessions.CreateTx(ctx, tx, &l, caller.Actor(), now, in.orgID, caller.UserID, in.ProjectID, &id)
		if err != nil {
			return err
		}
		detail := map[string]any{"session_id": created.Session.ID.String()}
		if matched != nil {
			var ws string
			if err := tx.QueryRow(ctx, `SELECT status FROM intents WHERE id = $1`, *matched).Scan(&ws); err != nil {
				return fmt.Errorf("intents: waited-on intent: %w", err)
			}
			out.WaitedOn = &WaitedOn{IntentID: *matched, Status: domain.IntentStatus(ws)}
			detail["waited_on"] = matched.String()
		}
		l.Add(audit.Entry{At: now, Actor: caller.Actor(), Action: "intent.start", ProjectID: &in.ProjectID,
			TargetKind: "intent", TargetID: id.String(), Detail: detail})
		intent, err := get(ctx, tx, id)
		if err != nil {
			return err
		}
		out.Intent, out.Registered = &intent, true
		out.Session, out.Token, out.TokenInfo = &created.Session, created.Token, &created.TokenInfo
		return l.Flush(ctx, tx)
	})
	if err != nil {
		return StartResult{}, err
	}
	return out, nil
}

// EmbedText embeds one text with the configured embedder under the model
// call timeout. It returns the pgvector text literal and the model's name.
// Plans use it for their summaries, so plan and intent embeddings share a
// model and its thresholds.
func (s *Service) EmbedText(ctx context.Context, text string) (vec, model string, err error) {
	vec, err = s.embed(ctx, text)
	return vec, s.emb.Model(), err
}
