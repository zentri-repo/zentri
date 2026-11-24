// SPDX-License-Identifier: Apache-2.0

// Package audit writes and verifies the coordinator's hash-chained audit log
// (ADR-0005, threats T13 and T14).
//
// Each row stores prev_hash and hash = SHA-256(prev_hash ‖ canonical JSON of
// the row without hash). Canonical JSON has sorted keys, no insignificant
// whitespace, no HTML escaping, and timestamps in RFC 3339 UTC with nine
// fractional digits. Appends serialize on a transaction-scoped advisory lock,
// so an audit row commits or rolls back with the change it records.
//
// The coordinator's database role may only SELECT and INSERT on audit_log.
// A database superuser can still rewrite rows, which Verify then reports.
package audit

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/server/internal/domain"
)

// lockKey is the advisory lock that serializes appends ("zentri" + 1).
const lockKey int64 = 0x7a656e7472690001

// timeFormat is RFC 3339 in UTC with nanoseconds, always nine digits.
const timeFormat = "2006-01-02T15:04:05.000000000Z"

// genesis is the prev_hash of the first row.
var genesis = make([]byte, sha256.Size)

// Actor is who made a change.
type Actor struct {
	Kind domain.ActorKind
	// ID is the user, session, or token ID. It is nil for ActorSystem.
	ID *uuid.UUID
}

// System is the coordinator acting on its own, for example the sweeper.
var System = Actor{Kind: domain.ActorSystem}

// Entry is one change to record.
type Entry struct {
	At         time.Time
	Actor      Actor
	Action     string
	ProjectID  *uuid.UUID
	TargetKind string
	TargetID   string
	// Detail must marshal to a JSON object. Use strings, booleans, integers,
	// slices, and maps. Append rejects values that change on a jsonb round
	// trip, such as large floats.
	Detail map[string]any
}

// Row is a stored audit row.
type Row struct {
	Seq        int64
	At         time.Time
	ActorKind  domain.ActorKind
	ActorID    *uuid.UUID
	Action     string
	ProjectID  *uuid.UUID
	TargetKind string
	TargetID   string
	Detail     json.RawMessage
	PrevHash   []byte
	Hash       []byte
}

// Append records e inside tx. Call it after the change it describes, as the
// last statements of the transaction, so the advisory lock is held briefly.
func Append(ctx context.Context, tx pgx.Tx, e Entry) (Row, error) {
	if e.Action == "" || e.TargetKind == "" {
		return Row{}, errors.New("audit: entry needs an action and a target kind")
	}
	if e.Detail == nil {
		e.Detail = map[string]any{}
	}
	detail, err := canonicalValue(e.Detail)
	if err != nil {
		return Row{}, fmt.Errorf("audit: detail: %w", err)
	}

	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", lockKey); err != nil {
		return Row{}, fmt.Errorf("audit: lock: %w", err)
	}
	row := Row{
		At: e.At.UTC(), ActorKind: e.Actor.Kind, ActorID: e.Actor.ID, Action: e.Action,
		ProjectID: e.ProjectID, TargetKind: e.TargetKind, TargetID: e.TargetID, Detail: detail,
	}
	err = tx.QueryRow(ctx, "SELECT seq, hash FROM audit_log ORDER BY seq DESC LIMIT 1").Scan(&row.Seq, &row.PrevHash)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		row.Seq, row.PrevHash = 0, genesis
	case err != nil:
		return Row{}, fmt.Errorf("audit: read chain head: %w", err)
	}
	row.Seq++
	if row.Hash, err = HashRow(row); err != nil {
		return Row{}, err
	}

	var stored []byte
	err = tx.QueryRow(ctx, `
		INSERT INTO audit_log (seq, at, actor_kind, actor_id, action, project_id, target_kind, target_id, detail, prev_hash, hash)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		RETURNING detail`,
		row.Seq, row.At, string(row.ActorKind), row.ActorID, row.Action, row.ProjectID,
		row.TargetKind, row.TargetID, []byte(row.Detail), row.PrevHash, row.Hash,
	).Scan(&stored)
	if err != nil {
		return Row{}, fmt.Errorf("audit: insert: %w", err)
	}
	// jsonb normalizes what it stores. Verify recomputes the hash from the
	// stored form, so the two must canonicalize to the same bytes.
	back, err := canonicalJSON(stored)
	if err != nil || !bytes.Equal(back, row.Detail) {
		return Row{}, errors.New("audit: detail does not survive a jsonb round trip")
	}
	return row, nil
}

// HashRow returns SHA-256(prev_hash ‖ canonical JSON of r without hash).
func HashRow(r Row) ([]byte, error) {
	doc := map[string]any{
		"seq":         r.Seq,
		"at":          r.At.UTC().Format(timeFormat),
		"actor_kind":  string(r.ActorKind),
		"actor_id":    uuidOrNil(r.ActorID),
		"action":      r.Action,
		"project_id":  uuidOrNil(r.ProjectID),
		"target_kind": r.TargetKind,
		"target_id":   r.TargetID,
		"detail":      json.RawMessage(r.Detail),
		"prev_hash":   hex.EncodeToString(r.PrevHash),
	}
	body, err := canonicalValue(doc)
	if err != nil {
		return nil, fmt.Errorf("audit: canonical row: %w", err)
	}
	h := sha256.New()
	h.Write(r.PrevHash)
	h.Write(body)
	return h.Sum(nil), nil
}

func uuidOrNil(id *uuid.UUID) any {
	if id == nil {
		return nil
	}
	return id.String()
}

// canonicalValue marshals v, then canonicalizes the result.
func canonicalValue(v any) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return canonicalJSON(b)
}

// canonicalJSON re-encodes a JSON document with sorted object keys, no
// insignificant whitespace, and no HTML escaping. Numbers keep their literal
// text.
func canonicalJSON(b []byte) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if dec.More() {
		return nil, errors.New("trailing data after JSON value")
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}
