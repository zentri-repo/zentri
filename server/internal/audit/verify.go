// SPDX-License-Identifier: Apache-2.0

package audit

import (
	"bytes"
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/server/internal/domain"
)

// Querier runs a query. *pgxpool.Pool and pgx.Tx satisfy it.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// Report is the result of walking the chain.
type Report struct {
	// Rows is how many rows checked out before the walk stopped.
	Rows int64
	// BrokenSeq is the seq of the first bad row, or 0 when the chain is intact.
	BrokenSeq int64
	// Reason says what is wrong with BrokenSeq.
	Reason string
	// Head is the hash of the last good row. Export it to detect a truncated
	// tail, which the chain alone cannot show.
	Head []byte
}

// OK reports whether the whole chain verified.
func (r Report) OK() bool { return r.BrokenSeq == 0 }

// chain checks rows one at a time, in seq order.
type chain struct {
	report  Report
	nextSeq int64
	prev    []byte
}

func newChain() *chain { return &chain{nextSeq: 1, prev: genesis} }

// check returns false at the first broken row.
func (c *chain) check(r Row) bool {
	fail := func(reason string) bool {
		c.report.BrokenSeq, c.report.Reason = r.Seq, reason
		return false
	}
	if r.Seq != c.nextSeq {
		// Name the seq the chain expected, since that row is missing.
		c.report.BrokenSeq = c.nextSeq
		c.report.Reason = fmt.Sprintf("expected seq %d, found %d: rows are missing", c.nextSeq, r.Seq)
		return false
	}
	if !bytes.Equal(r.PrevHash, c.prev) {
		return fail("prev_hash does not match the previous row's hash")
	}
	want, err := HashRow(r)
	if err != nil {
		return fail(err.Error())
	}
	if !bytes.Equal(want, r.Hash) {
		return fail("hash does not match the row's contents")
	}
	c.report.Rows++
	c.report.Head = r.Hash
	c.nextSeq++
	c.prev = r.Hash
	return true
}

// Verify walks the whole chain in seq order and stops at the first broken
// row. A database error returns err. A broken chain returns a Report whose
// OK is false.
func Verify(ctx context.Context, q Querier) (Report, error) {
	rows, err := q.Query(ctx, `
		SELECT seq, at, actor_kind, actor_id, action, project_id, target_kind, target_id, detail, prev_hash, hash
		FROM audit_log ORDER BY seq`)
	if err != nil {
		return Report{}, fmt.Errorf("audit: query: %w", err)
	}
	defer rows.Close()

	c := newChain()
	for rows.Next() {
		var r Row
		var actorKind string
		var detail []byte
		if err := rows.Scan(&r.Seq, &r.At, &actorKind, &r.ActorID, &r.Action, &r.ProjectID,
			&r.TargetKind, &r.TargetID, &detail, &r.PrevHash, &r.Hash); err != nil {
			return Report{}, fmt.Errorf("audit: scan: %w", err)
		}
		r.ActorKind = domain.ActorKind(actorKind)
		canon, err := canonicalJSON(detail)
		if err != nil {
			c.report.BrokenSeq, c.report.Reason = r.Seq, "detail is not valid JSON"
			return c.report, nil
		}
		r.Detail = canon
		if !c.check(r) {
			return c.report, nil
		}
	}
	if err := rows.Err(); err != nil {
		return Report{}, fmt.Errorf("audit: read: %w", err)
	}
	return c.report, nil
}
