// SPDX-License-Identifier: Apache-2.0

package notices

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/oneline"
	"zentri.dev/zentri/server/internal/store"
)

// Digest limits (ADR-0007).
const (
	// DigestSize is how many notices one digest shows.
	DigestSize = 3
	// MaxDigestLine bounds one rendered notice, in runes.
	MaxDigestLine = 160
)

// kindInfo is how a digest shows one kind of notice.
type kindInfo struct {
	kind   domain.NoticeKind
	render func(p payload) string
}

// registry lists every notice kind from most to least urgent. A digest
// shows the most urgent first, so an edit that already happened outranks a
// claim that was refused.
var registry = []kindInfo{
	{domain.NoticeUnclaimedEdit, renderUnclaimedEdit},
	{domain.NoticeClaimConflict, renderClaimConflict},
	{domain.NoticeNote, renderNote},
	{domain.NoticeIntentWatcher, func(p payload) string {
		return handle(p.By) + " joined your intent as a watcher instead of starting the same work."
	}},
	{domain.NoticeIntentEscalated, func(p payload) string {
		return handle(p.By) + " escalated a duplicate intent to you."
	}},
}

// payload holds the fields renderers read. Each kind fills some of them.
type payload struct {
	Role      string   `json:"role"`
	Paths     []string `json:"paths"`
	Holder    *party   `json:"holder"`
	Requester *party   `json:"requester"`
	Editor    *party   `json:"editor"`
	From      *party   `json:"from"`
	Text      string   `json:"text"`
	By        string   `json:"by"`
}

type party struct {
	UserHandle string `json:"user_handle"`
}

func (p *party) name() string {
	if p == nil {
		return "another"
	}
	return handle(p.UserHandle) + "'s"
}

func handle(h string) string {
	if h == "" {
		return "someone"
	}
	return "@" + h
}

// pathList names up to two paths and counts the rest.
func pathList(paths []string) string {
	const shown = 2
	if len(paths) == 0 {
		return "a path"
	}
	if len(paths) <= shown {
		return strings.Join(paths, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(paths[:shown], ", "), len(paths)-shown)
}

func renderUnclaimedEdit(p payload) string {
	if p.Role == "holder" {
		return fmt.Sprintf("%s session edited %s, which you hold, without a claim. Check the file before you write it.",
			p.Editor.name(), pathList(p.Paths))
	}
	return fmt.Sprintf("You edited %s, which %s session holds. Do not edit it again until that session releases it.",
		pathList(p.Paths), p.Holder.name())
}

func renderClaimConflict(p payload) string {
	if p.Role == "holder" {
		return fmt.Sprintf("%s session asked for %s, which you hold. Release it when you are done.",
			p.Requester.name(), pathList(p.Paths))
	}
	return fmt.Sprintf("%s is held by %s session. Do not write it another way.", pathList(p.Paths), p.Holder.name())
}

func renderNote(p payload) string {
	from := "someone"
	if p.From != nil {
		from = handle(p.From.UserHandle)
	}
	return "Note from " + from + ": " + p.Text
}

// kindOrder lists the registry's kinds by priority, for SQL.
func kindOrder() []string {
	out := make([]string, len(registry))
	for i, k := range registry {
		out[i] = string(k.kind)
	}
	return out
}

func priority(k domain.NoticeKind) int {
	for i, info := range registry {
		if info.kind == k {
			return i
		}
	}
	return len(registry)
}

// line renders one notice as a single line of at most MaxDigestLine runes.
// The line shows the count when the notice arrived more than once.
func line(n Notice) string {
	const prefix = "- "
	var suffix string
	if n.Count > 1 {
		suffix = fmt.Sprintf(" (x%d)", n.Count)
	}
	var p payload
	text := "A " + string(n.Kind) + " notice."
	if err := json.Unmarshal(n.Payload, &p); err == nil {
		if i := priority(n.Kind); i < len(registry) {
			text = registry[i].render(p)
		}
	}
	room := MaxDigestLine - utf8.RuneCountInString(prefix) - utf8.RuneCountInString(suffix)
	return prefix + oneline.Truncate(oneline.Clean(text), room) + suffix
}

// Digest renders up to DigestSize of a session's most urgent undelivered
// notices, one line each, and marks them delivered. Ties go to the newest.
// When more remain undelivered, a last line points to zentri_check_inbox.
// Digest returns "" when nothing is undelivered.
func (s *Service) Digest(ctx context.Context, sessionID uuid.UUID) (string, error) {
	var picked []Notice
	var rest int
	err := store.InTx(ctx, s.db, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			WITH picked AS (
				SELECT id FROM notices
				WHERE session_id = $1 AND acked_at IS NULL AND delivered_at IS NULL
				ORDER BY array_position($2::text[], kind), created_at DESC, id DESC
				LIMIT $3
				FOR UPDATE SKIP LOCKED)
			UPDATE notices n SET delivered_at = $4 FROM picked WHERE n.id = picked.id
			RETURNING n.id, n.session_id, n.kind, n.payload, n.count, n.created_at, n.acked_at`,
			sessionID, kindOrder(), DigestSize, s.clock.Now())
		if err != nil {
			return fmt.Errorf("notices: digest: %w", err)
		}
		if picked, err = pgx.CollectRows(rows, scanNotice); err != nil {
			return fmt.Errorf("notices: digest: %w", err)
		}
		if len(picked) == 0 {
			return nil
		}
		if err := tx.QueryRow(ctx, `
			SELECT count(*) FROM notices
			WHERE session_id = $1 AND acked_at IS NULL AND delivered_at IS NULL`, sessionID).Scan(&rest); err != nil {
			return fmt.Errorf("notices: digest: %w", err)
		}
		return nil
	})
	if err != nil || len(picked) == 0 {
		return "", err
	}
	slices.SortFunc(picked, func(a, b Notice) int {
		return cmp.Or(
			cmp.Compare(priority(a.Kind), priority(b.Kind)),
			b.CreatedAt.Compare(a.CreatedAt),
			strings.Compare(b.ID.String(), a.ID.String()))
	})
	lines := []string{"Zentri notices:"}
	for _, n := range picked {
		lines = append(lines, line(n))
	}
	if rest > 0 {
		lines = append(lines, fmt.Sprintf("%d more. Call zentri_check_inbox.", rest))
	}
	return strings.Join(lines, "\n"), nil
}
