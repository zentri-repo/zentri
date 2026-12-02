// SPDX-License-Identifier: Apache-2.0

package report

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/notices"
	"zentri.dev/zentri/server/internal/sessions"
	"zentri.dev/zentri/server/internal/store"
)

// overlapKinds are the notices a report shows: other work that touched the
// same files, symbols, or plan.
var overlapKinds = []string{
	string(domain.NoticeUnclaimedEdit), string(domain.NoticeClaimConflict),
	string(domain.NoticeOverlapSymbol), string(domain.NoticeOverlapPlan),
	string(domain.NoticeSymbolNearDuplicate),
}

// Service reads a session's facts. It writes nothing.
type Service struct {
	db store.DB
}

// NewService returns a report service.
func NewService(db store.DB) *Service {
	return &Service{db: db}
}

// Session builds the report of s. The caller has already authorized the
// read. Every read sees one snapshot.
func (s *Service) Session(ctx context.Context, sess sessions.Session) (Report, error) {
	f := Facts{SessionID: sess.ID, UserHandle: sess.UserHandle, Status: sess.Status}
	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET TRANSACTION ISOLATION LEVEL REPEATABLE READ, READ ONLY`); err != nil {
			return fmt.Errorf("report: snapshot: %w", err)
		}
		steps := []func(context.Context, pgx.Tx, *Facts) error{
			readIntent, readPlan, readChanges, readClaims, readDecisions, readQuestions, readOverlaps, readRoute,
		}
		for _, step := range steps {
			if err := step(ctx, tx, &f); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return Report{}, err
	}
	return Build(f), nil
}

func readIntent(ctx context.Context, tx pgx.Tx, f *Facts) error {
	var in Intent
	err := tx.QueryRow(ctx, `
		SELECT i.id, coalesce(i.summary, ''), coalesce(i.ticket_ref, '')
		FROM sessions s JOIN intents i ON i.id = s.intent_id AND i.project_id = s.project_id
		WHERE s.id = $1`, f.SessionID).Scan(&in.ID, &in.Summary, &in.TicketRef)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("report: intent: %w", err)
	}
	f.Intent = &in
	return nil
}

func readPlan(ctx context.Context, tx pgx.Tx, f *Facts) error {
	var p Plan
	var steps []byte
	err := tx.QueryRow(ctx, `
		SELECT summary, steps, files FROM plans
		WHERE session_id = $1 ORDER BY created_at DESC, id DESC LIMIT 1`, f.SessionID).
		Scan(&p.Summary, &steps, &p.Files)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("report: plan: %w", err)
	}
	if err := json.Unmarshal(steps, &p.Steps); err != nil {
		return fmt.Errorf("report: plan steps: %w", err)
	}
	f.Plan = &p
	return nil
}

// readChanges reads the latest snapshot's numstat and symbols.
func readChanges(ctx context.Context, tx pgx.Tx, f *Facts) error {
	var id uuid.UUID
	var numstat []byte
	err := tx.QueryRow(ctx, `
		SELECT id, numstat FROM session_snapshots
		WHERE session_id = $1 ORDER BY created_at DESC, id DESC LIMIT 1`, f.SessionID).
		Scan(&id, &numstat)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("report: snapshot: %w", err)
	}
	if err := json.Unmarshal(numstat, &f.Files); err != nil {
		return fmt.Errorf("report: numstat: %w", err)
	}
	rows, err := tx.Query(ctx, `
		SELECT kind, name, path, signature FROM session_symbols
		WHERE snapshot_id = $1 ORDER BY path, kind, name, id`, id)
	if err != nil {
		return fmt.Errorf("report: symbols: %w", err)
	}
	f.Symbols, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Symbol, error) {
		var s Symbol
		return s, r.Scan(&s.Kind, &s.Name, &s.Path, &s.Signature)
	})
	if err != nil {
		return fmt.Errorf("report: symbols: %w", err)
	}
	return nil
}

// readClaims lists every path the session ever claimed. Claim history is
// never deleted.
func readClaims(ctx context.Context, tx pgx.Tx, f *Facts) error {
	rows, err := tx.Query(ctx, `
		SELECT DISTINCT path FROM file_claims WHERE session_id = $1 ORDER BY path`, f.SessionID)
	if err != nil {
		return fmt.Errorf("report: claims: %w", err)
	}
	if f.Claimed, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
		return fmt.Errorf("report: claims: %w", err)
	}
	return nil
}

// readDecisions lists the session's decisions, oldest first, each with
// whether a later accepted decision of the session replaced it, as the
// merge check counts it.
func readDecisions(ctx context.Context, tx pgx.Tx, f *Facts) error {
	rows, err := tx.Query(ctx, `
		SELECT d.id, d.title, d.risk, coalesce(d.risk_reason, ''), d.status,
		       EXISTS (SELECT 1 FROM decisions n
		               WHERE n.supersedes = d.id AND n.session_id = d.session_id
		                 AND n.status IN ('accepted', 'superseded'))
		FROM decisions d WHERE d.session_id = $1
		ORDER BY d.created_at, d.id`, f.SessionID)
	if err != nil {
		return fmt.Errorf("report: decisions: %w", err)
	}
	f.Decisions, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Decision, error) {
		var d Decision
		var risk, status string
		err := r.Scan(&d.ID, &d.Title, &risk, &d.RiskReason, &status, &d.Replaced)
		d.Risk, d.Status = domain.Risk(risk), domain.DecisionStatus(status)
		return d, err
	})
	if err != nil {
		return fmt.Errorf("report: decisions: %w", err)
	}
	return nil
}

func readQuestions(ctx context.Context, tx pgx.Tx, f *Facts) error {
	rows, err := tx.Query(ctx, `
		SELECT q.id, q.text, q.blocking, q.status, coalesce(a.text, ''), coalesce(a.source = 'reuse', false)
		FROM questions q LEFT JOIN answers a ON a.question_id = q.id
		WHERE q.session_id = $1
		ORDER BY q.created_at, q.id`, f.SessionID)
	if err != nil {
		return fmt.Errorf("report: questions: %w", err)
	}
	f.Questions, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Question, error) {
		var q Question
		var status string
		err := r.Scan(&q.ID, &q.Text, &q.Blocking, &status, &q.Answer, &q.Reused)
		q.Status = domain.QuestionStatus(status)
		return q, err
	})
	if err != nil {
		return fmt.Errorf("report: questions: %w", err)
	}
	return nil
}

// readOverlaps renders the session's overlap notices as the digest words
// them. A notice that arrived more than once counts each time, and
// notices that read the same fold into one line.
func readOverlaps(ctx context.Context, tx pgx.Tx, f *Facts) error {
	rows, err := tx.Query(ctx, `
		SELECT kind, payload, count FROM notices
		WHERE session_id = $1 AND kind = ANY($2)
		ORDER BY created_at, id`, f.SessionID, overlapKinds)
	if err != nil {
		return fmt.Errorf("report: overlaps: %w", err)
	}
	type row struct {
		kind    string
		payload []byte
		count   int
	}
	got, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
		var x row
		return x, r.Scan(&x.kind, &x.payload, &x.count)
	})
	if err != nil {
		return fmt.Errorf("report: overlaps: %w", err)
	}
	index := map[string]int{}
	for _, x := range got {
		kind := domain.NoticeKind(x.kind)
		text := notices.Text(kind, json.RawMessage(x.payload))
		key := x.kind + "\x00" + text
		if i, ok := index[key]; ok {
			f.Overlaps[i].Count += x.count
			continue
		}
		index[key] = len(f.Overlaps)
		f.Overlaps = append(f.Overlaps, Overlap{Kind: kind, Text: text, Count: x.count})
	}
	SortOverlaps(f.Overlaps)
	return nil
}

func readRoute(ctx context.Context, tx pgx.Tx, f *Facts) error {
	var rt Route
	err := tx.QueryRow(ctx, `
		SELECT agent, auth, coalesce(tier, ''), coalesce(model, ''), coalesce(skipped, '')
		FROM session_routes WHERE session_id = $1`, f.SessionID).
		Scan(&rt.Agent, &rt.Auth, &rt.Tier, &rt.Model, &rt.Skipped)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("report: route: %w", err)
	}
	f.Route = &rt
	return nil
}
