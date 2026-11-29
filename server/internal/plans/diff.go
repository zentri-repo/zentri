// SPDX-License-Identifier: Apache-2.0

package plans

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/pkg/symbols"
	"zentri.dev/zentri/server/internal/store"
)

// MaxDiffSlice bounds the patch bytes one diff read returns.
const MaxDiffSlice = 24 << 10

// DiffQuery picks the part of a session's diff to read. Path limits the
// patch to one file's section, and Offset is a byte offset into that patch.
type DiffQuery struct {
	Path   string
	Offset int
}

// Diff is a slice of a session's latest snapshot. With no snapshot yet,
// SnapshotID, BaseCommit, and CreatedAt are nil and the lists are empty.
// NextOffset is nil on the last slice.
type Diff struct {
	SessionID      uuid.UUID        `json:"session_id"`
	SnapshotID     *uuid.UUID       `json:"snapshot_id"`
	BaseCommit     *string          `json:"base_commit"`
	CreatedAt      *time.Time       `json:"created_at"`
	Numstat        []NumstatEntry   `json:"numstat"`
	Symbols        []symbols.Symbol `json:"symbols"`
	Patch          string           `json:"patch"`
	Offset         int              `json:"offset"`
	NextOffset     *int             `json:"next_offset"`
	PatchBytes     int              `json:"patch_bytes"`
	PatchTruncated bool             `json:"patch_truncated"`
}

// Diff reads a slice of a session's latest snapshot. The caller has already
// authorized the read.
func (s *Service) Diff(ctx context.Context, sessionID uuid.UUID, q DiffQuery) (Diff, error) {
	if q.Path != "" && !canonical(q.Path) {
		return Diff{}, unprocessable("path must be a canonical repository path")
	}
	if q.Offset < 0 {
		return Diff{}, unprocessable("offset must not be negative")
	}
	d := Diff{SessionID: sessionID, Numstat: []NumstatEntry{}, Symbols: []symbols.Symbol{}}
	var (
		id              uuid.UUID
		base, patch     string
		at              time.Time
		numstat         []byte
		caseInsensitive bool
	)
	err := s.db.QueryRow(ctx, `
		SELECT ss.id, ss.base_commit, ss.created_at, ss.numstat, ss.patch, ss.patch_truncated, p.case_insensitive_paths
		FROM session_snapshots ss JOIN projects p ON p.id = ss.project_id
		WHERE ss.session_id = $1
		ORDER BY ss.created_at DESC, ss.id DESC LIMIT 1`, sessionID).
		Scan(&id, &base, &at, &numstat, &patch, &d.PatchTruncated, &caseInsensitive)
	if errors.Is(err, pgx.ErrNoRows) {
		if q.Offset > 0 {
			return Diff{}, unprocessable("offset is past the end of the patch")
		}
		return d, nil
	}
	if err != nil {
		return Diff{}, fmt.Errorf("plans: snapshot: %w", err)
	}
	d.SnapshotID, d.BaseCommit, d.CreatedAt = &id, &base, &at
	if err := json.Unmarshal(numstat, &d.Numstat); err != nil {
		return Diff{}, fmt.Errorf("plans: numstat: %w", err)
	}
	if d.Symbols, err = snapshotSymbols(ctx, s.db, id); err != nil {
		return Diff{}, err
	}
	if q.Path != "" {
		patch = fileSection(patch, q.Path, caseInsensitive)
	}
	d.PatchBytes = len(patch)
	if q.Offset > len(patch) {
		return Diff{}, unprocessable("offset is past the end of the patch")
	}
	var next int
	d.Patch, d.Offset, next = slicePatch(patch, q.Offset, MaxDiffSlice)
	if next < len(patch) {
		d.NextOffset = &next
	}
	return d, nil
}

func snapshotSymbols(ctx context.Context, q store.Querier, snapshotID uuid.UUID) ([]symbols.Symbol, error) {
	rows, err := q.Query(ctx, `
		SELECT kind, name, normalized, path, lang, signature, doc FROM session_symbols
		WHERE snapshot_id = $1 ORDER BY path, kind, name, id`, snapshotID)
	if err != nil {
		return nil, fmt.Errorf("plans: symbols: %w", err)
	}
	defer rows.Close()
	out := []symbols.Symbol{}
	for rows.Next() {
		var sy symbols.Symbol
		var kind string
		if err := rows.Scan(&kind, &sy.Name, &sy.Normalized, &sy.Path, &sy.Lang, &sy.Signature, &sy.Doc); err != nil {
			return nil, fmt.Errorf("plans: scan symbol: %w", err)
		}
		sy.Kind = symbols.Kind(kind)
		out = append(out, sy)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("plans: symbols: %w", err)
	}
	return out, nil
}

// slicePatch returns at most n bytes of patch from offset, cut so that it
// starts and ends on a UTF-8 boundary. An offset inside a character moves
// back to its start. It returns the slice, its start, and its end.
func slicePatch(patch string, offset, n int) (slice string, start, end int) {
	start = offset
	for start > 0 && start < len(patch) && !utf8.RuneStart(patch[start]) {
		start--
	}
	end = min(start+n, len(patch))
	for end > start && end < len(patch) && !utf8.RuneStart(patch[end]) {
		end--
	}
	return patch[start:end], start, end
}

const gitHeader = "diff --git "

// fileSection returns the sections of a unified diff whose "diff --git"
// header names path, or "" when none does. Git writes a path with unusual
// bytes in C-quoted form, so both forms match.
func fileSection(patch, path string, caseInsensitive bool) string {
	plain := gitHeader + "a/" + path + " b/" + path
	quoted := gitHeader + `"a/` + cQuote(path) + `" "b/` + cQuote(path) + `"`
	same := func(a, b string) bool {
		if caseInsensitive {
			return strings.EqualFold(a, b)
		}
		return a == b
	}
	var b strings.Builder
	for _, sec := range sections(patch) {
		header, _, _ := strings.Cut(sec, "\n")
		if same(header, plain) || same(header, quoted) {
			b.WriteString(sec)
		}
	}
	return b.String()
}

// sections splits a unified diff at each line that starts a file's
// section. Text before the first such line is dropped.
func sections(patch string) []string {
	var out []string
	start := -1
	for i := 0; i < len(patch); {
		if strings.HasPrefix(patch[i:], gitHeader) {
			if start >= 0 {
				out = append(out, patch[start:i])
			}
			start = i
		}
		nl := strings.IndexByte(patch[i:], '\n')
		if nl < 0 {
			break
		}
		i += nl + 1
	}
	if start >= 0 {
		out = append(out, patch[start:])
	}
	return out
}

// cQuote writes path the way git quotes it inside double quotes.
func cQuote(path string) string {
	var b strings.Builder
	for i := 0; i < len(path); i++ {
		c := path[i]
		switch c {
		case '"', '\\':
			b.WriteByte('\\')
			b.WriteByte(c)
		case '\a':
			b.WriteString(`\a`)
		case '\b':
			b.WriteString(`\b`)
		case '\t':
			b.WriteString(`\t`)
		case '\n':
			b.WriteString(`\n`)
		case '\v':
			b.WriteString(`\v`)
		case '\f':
			b.WriteString(`\f`)
		case '\r':
			b.WriteString(`\r`)
		default:
			if c < 0x20 || c >= 0x7f {
				fmt.Fprintf(&b, `\%03o`, c)
			} else {
				b.WriteByte(c)
			}
		}
	}
	return b.String()
}
