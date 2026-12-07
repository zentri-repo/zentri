// SPDX-License-Identifier: Apache-2.0

package intents

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/audit"
	"zentri.dev/zentri/server/internal/auth"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/notices"
	"zentri.dev/zentri/server/internal/store"
)

// Each match query looks at no more than this many rows per signal.
const (
	vectorCandidates = 20
	signalCandidates = 50
)

// matchable is the SQL form of IntentStatus.Matchable.
const matchable = `('active', 'queued', 'done')`

// notFamily excludes the fork family rooted at $2 when $2 is not NULL.
const notFamily = ` AND ($2::uuid IS NULL OR (i.id <> $2 AND (i.fork_of IS NULL OR i.fork_of <> $2)))`

// match finds and classifies the candidates for a prepared intent. It runs
// inside tx, so a registration sees the world as of its lock.
func (s *Service) match(ctx context.Context, tx pgx.Tx, p *prepared, caller auth.Principal, now time.Time) (CheckResult, *Candidate, error) {
	ids := map[uuid.UUID]bool{}
	collect := func(q string, args ...any) error {
		rows, err := tx.Query(ctx, q, args...)
		if err != nil {
			return fmt.Errorf("intents: match: %w", err)
		}
		got, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return fmt.Errorf("intents: match: %w", err)
		}
		for _, id := range got {
			ids[id] = true
		}
		return nil
	}
	if p.vec != nil {
		// Filtered HNSW scans stop early by default. Strict ordering keeps
		// scanning until enough rows pass the filters.
		if _, err := tx.Exec(ctx, `SET LOCAL hnsw.iterative_scan = strict_order`); err != nil {
			return CheckResult{}, nil, fmt.Errorf("intents: hnsw setting: %w", err)
		}
		if err := collect(`
			SELECT i.id FROM intents i
			WHERE i.project_id = $1 AND i.embedding IS NOT NULL AND i.embedding_model = $3
			  AND i.status IN `+matchable+notFamily+`
			ORDER BY i.embedding <=> $4::text::vector LIMIT $5`,
			p.project.ID, p.forkRoot, p.model, *p.vec, vectorCandidates); err != nil {
			return CheckResult{}, nil, err
		}
	}
	tickets := p.ex.weakTickets
	if p.ex.TicketRef != nil {
		tickets = []string{*p.ex.TicketRef}
	}
	if len(tickets) > 0 {
		if err := collect(`
			SELECT i.id FROM intents i
			WHERE i.project_id = $1 AND i.ticket_ref = ANY($3) AND i.status IN `+matchable+notFamily+`
			ORDER BY i.created_at DESC LIMIT $4`,
			p.project.ID, p.forkRoot, tickets, signalCandidates); err != nil {
			return CheckResult{}, nil, err
		}
	}
	if len(p.ex.TouchedAreas) > 0 {
		if err := collect(`
			SELECT i.id FROM intents i
			WHERE i.project_id = $1 AND i.status IN `+matchable+notFamily+`
			  AND EXISTS (SELECT 1 FROM unnest(i.touched_areas) a, unnest($3::text[]) b
			              WHERE a = b OR starts_with(a, b || '/') OR starts_with(b, a || '/'))
			ORDER BY i.created_at DESC LIMIT $4`,
			p.project.ID, p.forkRoot, p.ex.TouchedAreas, signalCandidates); err != nil {
			return CheckResult{}, nil, err
		}
	}
	// The dedup window: a near copy registered moments ago is a duplicate
	// whatever the caller chose (ADR-0006).
	window := map[uuid.UUID]bool{}
	if p.th.DedupWindowMS > 0 && p.ex.NormalizedText != "" {
		rows, err := tx.Query(ctx, `
			SELECT i.id FROM intents i
			WHERE i.project_id = $1 AND i.status IN ('active', 'queued') AND i.created_at > $3`+notFamily+`
			  AND (i.normalized_text = $4 OR ($5::text IS NOT NULL AND i.embedding_model = $6
			       AND 1 - (i.embedding <=> $5::text::vector) >= $7))
			LIMIT $8`,
			p.project.ID, p.forkRoot, now.Add(-p.th.DedupWindow()), p.ex.NormalizedText, p.vec, p.model,
			p.th.DedupCosine, signalCandidates)
		if err != nil {
			return CheckResult{}, nil, fmt.Errorf("intents: dedup window: %w", err)
		}
		got, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return CheckResult{}, nil, fmt.Errorf("intents: dedup window: %w", err)
		}
		for _, id := range got {
			ids[id], window[id] = true, true
		}
	}

	cands, err := s.details(ctx, tx, p, caller, ids)
	if err != nil {
		return CheckResult{}, nil, err
	}
	windowHit := false
	for i := range cands {
		if window[cands[i].IntentID] {
			c := &cands[i]
			c.Class, c.Score, c.judged, windowHit = domain.ClassActiveDuplicate, 1, false, true
			c.Reasons = append(c.Reasons, fmt.Sprintf("registered %s ago with the same text", now.Sub(c.CreatedAt).Round(time.Millisecond)))
		}
	}
	cands = rank(cands)
	out := CheckResult{
		Classification: domain.ClassNew, Candidates: cands, Degraded: len(p.degraded) > 0,
		DegradedSteps: p.degraded, Extraction: p.ex, EmbeddingModel: p.model, DedupWindowHit: windowHit,
	}
	var top *Candidate
	if len(cands) > 0 {
		top = &cands[0]
		out.Classification = top.Class
	}
	requester := !caller.Role.AtLeast(domain.RoleEngineer)
	out.Choices, out.DefaultChoice = Choices(out.Classification, top != nil && top.userID == caller.UserID, requester, windowHit,
		top != nil && top.judged)
	return out, top, nil
}

// details loads and judges the candidates.
func (s *Service) details(ctx context.Context, tx pgx.Tx, p *prepared, caller auth.Principal, ids map[uuid.UUID]bool) ([]Candidate, error) {
	if len(ids) == 0 {
		return []Candidate{}, nil
	}
	list := make([]uuid.UUID, 0, len(ids))
	for id := range ids {
		list = append(list, id)
	}
	rows, err := tx.Query(ctx, `
		SELECT i.id, i.user_id, u.handle, i.status, i.ticket_ref, i.touched_areas,
		       COALESCE(i.summary, i.normalized_text), i.fork_of, i.created_at,
		       CASE WHEN $2::text IS NOT NULL AND i.embedding_model = $3 THEN 1 - (i.embedding <=> $2::text::vector) END,
		       (SELECT s.id FROM sessions s WHERE s.intent_id = i.id AND s.ended_at IS NULL ORDER BY s.created_at DESC LIMIT 1)
		FROM intents i JOIN users u ON u.id = i.user_id
		WHERE i.id = ANY($1)`, list, p.vec, p.model)
	if err != nil {
		return nil, fmt.Errorf("intents: candidates: %w", err)
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Candidate, error) {
		var c Candidate
		var status string
		var areas []string
		if err := r.Scan(&c.IntentID, &c.userID, &c.UserHandle, &status, &c.TicketRef, &areas,
			&c.Summary, &c.forkOf, &c.CreatedAt, &c.Cosine, &c.SessionID); err != nil {
			return c, err
		}
		c.Status = domain.IntentStatus(status)
		c.Own = c.userID == caller.UserID
		if c.Cosine != nil {
			r := round3(*c.Cosine)
			c.Cosine = &r
		}
		sig := signalsFor(p.ex, c.Cosine, c.TicketRef, areas)
		v := Judge(sig, c.Status, p.th)
		if rel, ok := p.judged[c.IntentID]; ok && Judgeable(sig, p.th) {
			v, c.judged = Fuse(v, sig, c.Status, rel, p.th), true
		}
		c.Class, c.Score, c.Reasons = v.Class, v.Score, v.Reasons
		c.SameTicket, c.AreaOverlap = sig.SameTicket, sig.AreaOverlap
		if c.Reasons == nil {
			c.Reasons = []string{}
		}
		if c.AreaOverlap == nil {
			c.AreaOverlap = []string{}
		}
		return c, nil
	})
}

// Intent is a stored intent.
type Intent struct {
	ID              uuid.UUID           `json:"id"`
	ProjectID       uuid.UUID           `json:"project_id"`
	UserID          uuid.UUID           `json:"user_id"`
	UserHandle      string              `json:"user_handle"`
	Status          domain.IntentStatus `json:"status"`
	Class           domain.IntentClass  `json:"class"`
	Resolution      *domain.Resolution  `json:"resolution"`
	MatchedIntentID *uuid.UUID          `json:"matched_intent_id"`
	ForkOf          *uuid.UUID          `json:"fork_of"`
	TicketRef       *string             `json:"ticket_ref"`
	TouchedAreas    []string            `json:"touched_areas"`
	NormalizedText  string              `json:"normalized_text"`
	Summary         *string             `json:"summary"`
	EmbeddingModel  *string             `json:"embedding_model"`
	Extractor       string              `json:"extractor"`
	DegradedSteps   []string            `json:"degraded_steps"`
	// SessionID is the intent's live session, if it has one.
	SessionID       *uuid.UUID `json:"session_id"`
	CreatedAt       time.Time  `json:"created_at"`
	EndedAt         *time.Time `json:"ended_at"`
	RawPromptStored bool       `json:"raw_prompt_stored"`
	// RawPrompt is set only for a full read when the coordinator holds the
	// data key and the ciphertext opens under this intent and project.
	RawPrompt *string `json:"raw_prompt,omitempty"`
	// TriggerID is the trigger that registered the intent, if one did
	// (ADR-0021).
	TriggerID *uuid.UUID `json:"trigger_id,omitempty"`
	// RetroOfSessionID is the session a retro intent reviews, if this is
	// one (ADR-0023, E2).
	RetroOfSessionID *uuid.UUID `json:"retro_of_session_id,omitempty"`
	// Dispatch is where the intent stands with the runners (ADR-0019).
	Dispatch domain.DispatchState `json:"dispatch"`

	orgID  uuid.UUID
	sealed []byte
}

// Resource is the intent as the authorizer sees it.
func (i Intent) Resource() auth.Resource {
	return auth.Resource{OrgID: i.orgID, ProjectID: i.ProjectID, OwnerUserID: i.UserID}
}

const intentColumns = `i.id, i.project_id, i.user_id, u.handle, i.status, i.class, i.resolution,
	i.matched_intent_id, i.fork_of, i.ticket_ref, i.touched_areas, i.normalized_text, i.summary,
	i.embedding_model, i.extractor, i.degraded_steps, i.created_at, i.ended_at, i.raw_prompt, p.org_id, i.trigger_id, i.retro_of_session_id, i.dispatch,
	(SELECT s.id FROM sessions s WHERE s.intent_id = i.id AND s.ended_at IS NULL ORDER BY s.created_at DESC LIMIT 1)`

const intentFrom = ` FROM intents i JOIN users u ON u.id = i.user_id JOIN projects p ON p.id = i.project_id `

func scanIntent(row pgx.Row) (Intent, error) {
	var i Intent
	var status, class string
	var res *string
	var dispatch string
	err := row.Scan(&i.ID, &i.ProjectID, &i.UserID, &i.UserHandle, &status, &class, &res,
		&i.MatchedIntentID, &i.ForkOf, &i.TicketRef, &i.TouchedAreas, &i.NormalizedText, &i.Summary,
		&i.EmbeddingModel, &i.Extractor, &i.DegradedSteps, &i.CreatedAt, &i.EndedAt, &i.sealed, &i.orgID,
		&i.TriggerID, &i.RetroOfSessionID, &dispatch, &i.SessionID)
	i.Status, i.Class, i.Dispatch = domain.IntentStatus(status), domain.IntentClass(class), domain.DispatchState(dispatch)
	if res != nil {
		r := domain.Resolution(*res)
		i.Resolution = &r
	}
	i.RawPromptStored = i.sealed != nil
	return i, err
}

func get(ctx context.Context, q store.Querier, id uuid.UUID) (Intent, error) {
	i, err := scanIntent(q.QueryRow(ctx, `SELECT `+intentColumns+intentFrom+`WHERE i.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Intent{}, apperr.NotFound("intent")
	}
	return i, err
}

// Get returns an intent from any org. Callers authorize on Resource() and
// then call Reveal for a full read.
func (s *Service) Get(ctx context.Context, id uuid.UUID) (Intent, error) { return get(ctx, s.db, id) }

// Reveal decrypts the raw prompt into i, when there is one and the
// coordinator holds the key. A ciphertext that does not open, for example
// one copied from another intent or project, is left out and logged.
func (s *Service) Reveal(i Intent) Intent {
	if i.sealed == nil || s.sealer == nil {
		return i
	}
	b, err := s.sealer.Open(i.ProjectID, i.ID, i.sealed)
	if err != nil {
		s.log.Warn("intents: raw prompt does not decrypt", "intent_id", i.ID)
		return i
	}
	p := string(b)
	i.RawPrompt = &p
	return i
}

// Filter narrows a list.
type Filter struct {
	Statuses []domain.IntentStatus
	UserID   *uuid.UUID
	Limit    int
}

// MaxList bounds one list.
const MaxList = 500

// List returns a project's intents, newest first.
func (s *Service) List(ctx context.Context, projectID uuid.UUID, f Filter) ([]Intent, error) {
	if f.Limit <= 0 || f.Limit > MaxList {
		f.Limit = MaxList
	}
	statuses := make([]string, 0, len(f.Statuses))
	for _, st := range f.Statuses {
		statuses = append(statuses, string(st))
	}
	rows, err := s.db.Query(ctx, `SELECT `+intentColumns+intentFrom+`
		WHERE i.project_id = $1 AND (cardinality($2::text[]) = 0 OR i.status = ANY($2))
		  AND ($3::uuid IS NULL OR i.user_id = $3)
		ORDER BY i.created_at DESC, i.id DESC LIMIT $4`, projectID, statuses, f.UserID, f.Limit)
	if err != nil {
		return nil, fmt.Errorf("intents: list: %w", err)
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Intent, error) { return scanIntent(r) })
}

// SetStatus ends an intent that has no live session: done or abandoned. An
// intent with a live session ends with its session instead.
func (s *Service) SetStatus(ctx context.Context, caller auth.Principal, id uuid.UUID, to domain.IntentStatus) (Intent, error) {
	if to != domain.IntentDone && to != domain.IntentAbandoned {
		return Intent{}, apperr.Invalid("status must be done or abandoned")
	}
	var out Intent
	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		var cur string
		err := tx.QueryRow(ctx, `SELECT status FROM intents WHERE id = $1 FOR NO KEY UPDATE`, id).Scan(&cur)
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.NotFound("intent")
		}
		if err != nil {
			return fmt.Errorf("intents: lock: %w", err)
		}
		from := domain.IntentStatus(cur)
		if from == to {
			out, err = get(ctx, tx, id)
			return err
		}
		if from.Terminal() {
			return apperr.Conflict("invalid_transition", fmt.Sprintf("an intent cannot go from %s to %s", from, to))
		}
		var live bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM sessions WHERE intent_id = $1 AND ended_at IS NULL)`, id).Scan(&live); err != nil {
			return fmt.Errorf("intents: live session: %w", err)
		}
		if live {
			return apperr.Conflict("session_live", "the intent has a live session; end the session instead")
		}
		now := s.clock.Now()
		if _, err := tx.Exec(ctx, `UPDATE intents SET status = $2, ended_at = $3 WHERE id = $1`, id, string(to), now); err != nil {
			return fmt.Errorf("intents: update status: %w", err)
		}
		if err := notices.UnblockQueued(ctx, tx, now, id, to); err != nil {
			return err
		}
		if out, err = get(ctx, tx, id); err != nil {
			return err
		}
		var l audit.Log
		l.Add(audit.Entry{At: now, Actor: caller.Actor(), Action: "intent.transition", ProjectID: &out.ProjectID,
			TargetKind: "intent", TargetID: id.String(), Detail: map[string]any{"from": string(from), "to": string(to)}})
		return l.Flush(ctx, tx)
	})
	return out, err
}

// ParseStatuses reads a comma-separated status filter.
func ParseStatuses(list []string) ([]domain.IntentStatus, error) {
	var out []domain.IntentStatus
	for _, s := range list {
		st := domain.IntentStatus(s)
		if !st.Valid() {
			return nil, apperr.Invalid("unknown status " + s)
		}
		if !slices.Contains(out, st) {
			out = append(out, st)
		}
	}
	return out, nil
}
