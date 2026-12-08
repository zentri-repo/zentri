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
	{domain.NoticeClaimReleased, func(p payload) string {
		return fmt.Sprintf("%s session released %s, which you were refused. Claim it before you write it.",
			p.From.name(), pathList(p.Paths))
	}},
	// An answer or a verdict unblocks the agent, so it comes next.
	{domain.NoticeQuestionAnswered, renderQuestionAnswered},
	{domain.NoticeDecisionDecided, renderDecisionDecided},
	{domain.NoticeQuestionExpired, func(p payload) string {
		return fmt.Sprintf("Nobody answered question %s in time. Go on with what you know, or ask again: %s",
			p.QuestionID, p.Question)
	}},
	{domain.NoticeNote, renderNote},
	{domain.NoticeOverlapSymbol, renderOverlapSymbol},
	{domain.NoticeOverlapPlan, renderOverlapPlan},
	{domain.NoticeSymbolNearDuplicate, renderNearDuplicate},
	{domain.NoticeIntentUnblocked, renderIntentUnblocked},
	{domain.NoticeIntentWatcher, func(p payload) string {
		return handle(p.By) + " joined your intent as a watcher instead of starting the same work."
	}},
	{domain.NoticeIntentEscalated, func(p payload) string {
		return handle(p.By) + " escalated a duplicate intent to you."
	}},
	{domain.NoticeIntentQueued, func(p payload) string {
		return fmt.Sprintf("%s asked from Slack for work a runner could do. Dispatch it with zt dispatch %s: %s",
			handle(p.By), p.IntentID, p.Summary)
	}},
	// People read these through /v1/me and the notification channels.
	{domain.NoticeDecisionPending, func(p payload) string {
		return fmt.Sprintf("%sDecision %s from %s session needs a review: %s", reminder(p), p.DecisionID, possessive(p.By), p.Title)
	}},
	{domain.NoticeQuestionEscalated, func(p payload) string {
		return fmt.Sprintf("Question %s to %s is still unanswered: %s", p.QuestionID, handle(p.To), p.Question)
	}},
	{domain.NoticeQuestionAsked, func(p payload) string {
		return fmt.Sprintf("%sQuestion %s from %s session: %s", reminder(p), p.QuestionID, possessive(p.By), p.Question)
	}},
	// Runner notices go to the intent's owner (ADR-0019).
	{domain.NoticeRunLost, func(p payload) string {
		why := "stopped sending heartbeats"
		if p.Reason == "deadline" {
			why = "passed its deadline"
		}
		return fmt.Sprintf("The runner run of intent %s %s. The intent is back in the queue, undispatched.", p.IntentID, why)
	}},
	{domain.NoticeRunFinished, renderRunFinished},
	{domain.NoticeRunPROpened, func(p payload) string {
		return fmt.Sprintf("The pull request for intent %s is open: %s", p.IntentID, p.URL)
	}},
	{domain.NoticeDispatchExpired, func(p payload) string {
		return fmt.Sprintf("No runner took intent %s in time. It is back in the queue; dispatch it again with zt dispatch %s.",
			p.IntentID, p.IntentID)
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
	// With is the other session of a symbol overlap. Symbol is the
	// recipient's symbol and Other is the other session's.
	With       *party     `json:"with"`
	Symbol     *symbolRef `json:"symbol"`
	Other      *symbolRef `json:"other"`
	Similarity *float64   `json:"similarity"`
	// DocSimilarity is set on a near duplicate whose doc comments matched.
	DocSimilarity *float64 `json:"doc_similarity"`
	// Symbols names the recipient's symbols that a new plan overlaps.
	Symbols []string `json:"symbols"`
	// IntentID, Summary, and WaitedOnStatus describe an unblocked intent.
	IntentID       string `json:"intent_id"`
	Summary        string `json:"summary"`
	WaitedOnStatus string `json:"waited_on_status"`
	// QuestionID, Question, Answer, and Source describe a question. To is
	// the person it was asked of. Reminder marks a second notice.
	QuestionID string `json:"question_id"`
	Question   string `json:"question"`
	Answer     string `json:"answer"`
	Source     string `json:"source"`
	To         string `json:"to"`
	Reminder   bool   `json:"reminder"`
	// DecisionID, Title, and Verdict describe a decision.
	DecisionID string `json:"decision_id"`
	Title      string `json:"title"`
	Verdict    string `json:"verdict"`
	// Outcome, Branch, and Reason describe a runner's run.
	Outcome string `json:"outcome"`
	Branch  string `json:"branch"`
	Reason  string `json:"reason"`
	// URL is the pull request the GitHub App opened for a runner's run.
	URL string `json:"url"`
}

type party struct {
	UserHandle string `json:"user_handle"`
}

type symbolRef struct {
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Path   string `json:"path"`
	Source string `json:"source"`
}

// String is "func ParseInvoice", with the path when there is one.
func (s *symbolRef) String() string {
	if s == nil {
		return "a symbol"
	}
	if s.Path == "" {
		return s.Kind + " " + s.Name
	}
	return fmt.Sprintf("%s %s (%s)", s.Kind, s.Name, s.Path)
}

func (p *party) handle() string {
	if p == nil {
		return handle("")
	}
	return handle(p.UserHandle)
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

// nameList names up to two names and counts the rest.
func nameList(names []string) string {
	const shown = 2
	if len(names) <= shown {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(names[:shown], ", "), len(names)-shown)
}

func renderOverlapSymbol(p payload) string {
	verb := "also changes"
	if p.Other != nil && p.Other.Source == "plan" {
		verb = "also plans"
	}
	return fmt.Sprintf("%s %s %s. Agree on one version before you both ship it.", p.With.handle(), verb, p.Other)
}

func renderNearDuplicate(p payload) string {
	verb := "adds"
	if p.Other != nil && p.Other.Source == "plan" {
		verb = "plans"
	}
	mine := "yours"
	if p.Symbol != nil {
		mine = "your " + p.Symbol.Name
	}
	why := ""
	if p.DocSimilarity != nil {
		why = " (similar doc comments)"
	}
	return fmt.Sprintf("%s %s %s, close to %s%s. Reuse one instead of keeping both.", p.With.handle(), verb, p.Other, mine, why)
}

func renderOverlapPlan(p payload) string {
	var parts []string
	if len(p.Paths) > 0 {
		parts = append(parts, pathList(p.Paths))
	}
	if len(p.Symbols) > 0 {
		parts = append(parts, nameList(p.Symbols))
	}
	if p.Similarity != nil {
		parts = append(parts, "a similar summary")
	}
	what := "your work"
	if len(parts) > 0 {
		what = strings.Join(parts, "; ")
	}
	return fmt.Sprintf("%s plan overlaps yours: %s. Agree who does what with a note.", p.From.name(), what)
}

func renderIntentUnblocked(p payload) string {
	status := cmp.Or(p.WaitedOnStatus, "ended")
	return fmt.Sprintf("The intent your queued intent waited on is %s. Start it with zt start --queued %s: %s",
		status, p.IntentID, p.Summary)
}

func renderRunFinished(p payload) string {
	switch p.Outcome {
	case "done":
		if p.Branch != "" {
			return fmt.Sprintf("The runner finished intent %s and pushed %s.", p.IntentID, p.Branch)
		}
		return fmt.Sprintf("The runner finished intent %s.", p.IntentID)
	case "needs_human":
		return fmt.Sprintf("The runner stopped on intent %s: it needs a person. The intent is back in the queue.", p.IntentID)
	}
	return fmt.Sprintf("The runner failed intent %s.", p.IntentID)
}

func renderQuestionAnswered(p payload) string {
	by := handle(p.By) + " answered"
	if p.Source == string(domain.AnswerReuse) {
		by = "An earlier answer fits"
	}
	return fmt.Sprintf("%s question %s: %s", by, p.QuestionID, p.Answer)
}

func renderDecisionDecided(p payload) string {
	if p.Verdict == string(domain.VerdictRejected) {
		return fmt.Sprintf("%s rejected decision %s. Do not ship it. Propose one that supersedes it: %s",
			handle(p.By), p.DecisionID, p.Title)
	}
	return fmt.Sprintf("%s approved decision %s: %s", handle(p.By), p.DecisionID, p.Title)
}

func reminder(p payload) string {
	if p.Reminder {
		return "Reminder: "
	}
	return ""
}

func possessive(h string) string {
	if h == "" {
		return "a"
	}
	return "@" + h + "'s"
}

// Text renders one notice of kind with payload as a single line of at most
// MaxDigestLine runes, as a digest would show it. Notification channels use
// it, so every surface reads the same words.
func Text(kind domain.NoticeKind, payload any) string {
	b, err := json.Marshal(payload)
	if err != nil {
		return "A " + string(kind) + " notice."
	}
	return render(kind, b, MaxDigestLine)
}

func render(kind domain.NoticeKind, raw json.RawMessage, room int) string {
	var p payload
	text := "A " + string(kind) + " notice."
	if err := json.Unmarshal(raw, &p); err == nil {
		if i := priority(kind); i < len(registry) {
			text = registry[i].render(p)
		}
	}
	return oneline.Truncate(oneline.Clean(text), room)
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
	room := MaxDigestLine - utf8.RuneCountInString(prefix) - utf8.RuneCountInString(suffix)
	return prefix + render(n.Kind, n.Payload, room) + suffix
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
