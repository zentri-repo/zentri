// SPDX-License-Identifier: Apache-2.0

package plans

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/pkg/symbols"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/notices"
	"zentri.dev/zentri/server/internal/overlap"
)

// maxNoticeSummary bounds the plan summary an overlap_plan notice carries,
// in characters.
const maxNoticeSummary = 200

// partyRef names a session in a notice payload.
type partyRef struct {
	SessionID  uuid.UUID `json:"session_id"`
	UserHandle string    `json:"user_handle"`
}

// symbolPayload is a symbol in a notice payload. Source is set on the other
// session's symbol.
type symbolPayload struct {
	Kind   symbols.Kind   `json:"kind"`
	Name   string         `json:"name"`
	Path   string         `json:"path"`
	Source overlap.Source `json:"source,omitempty"`
}

// symbolNotice is the payload of overlap_symbol and symbol_near_duplicate.
// Symbol is the recipient's and Other is the other session's.
// DocSimilarity is set when their doc comments matched (ADR-0017). It
// carries the score, never the doc text.
type symbolNotice struct {
	With          partyRef      `json:"with"`
	Symbol        symbolPayload `json:"symbol"`
	Other         symbolPayload `json:"other"`
	Similarity    float64       `json:"similarity"`
	DocSimilarity *float64      `json:"doc_similarity,omitempty"`
}

// planNotice is the payload of overlap_plan. Paths and Symbols are the
// recipient's own paths and symbols that the plan overlaps.
type planNotice struct {
	From       partyRef  `json:"from"`
	PlanID     uuid.UUID `json:"plan_id"`
	Paths      []string  `json:"paths"`
	Symbols    []string  `json:"symbols"`
	Similarity *float64  `json:"similarity,omitempty"`
	Summary    string    `json:"summary"`
}

// outbox collects notices for one call so that each recipient and dedup key
// gets one row, however many overlaps share them. The first payload wins,
// and overlaps arrive most direct first.
type outbox []outNotice

type outNotice struct {
	to      uuid.UUID
	kind    domain.NoticeKind
	key     string
	payload any
}

func (o *outbox) add(n outNotice) {
	for _, x := range *o {
		if x.to == n.to && x.key == n.key {
			return
		}
	}
	*o = append(*o, n)
}

func (o outbox) flush(ctx context.Context, tx pgx.Tx, now time.Time) error {
	for _, n := range o {
		if err := notices.Insert(ctx, tx, now, n.to, n.kind, n.key, n.payload); err != nil {
			return err
		}
	}
	return nil
}

// notifySnapshot tells both sessions of each symbol overlap. A repeat of the
// same overlap folds into the unacked notice: the key names the kind, the
// other session, and the two normalized names.
func notifySnapshot(ctx context.Context, tx pgx.Tx, now time.Time, snd sender, overlaps []overlap.SymbolOverlap) error {
	var out outbox
	for _, o := range overlaps {
		mine, theirs := symbols.Normalize(o.Symbol.Kind, o.Symbol.Name), symbols.Normalize(o.Other.Kind, o.Other.Name)
		subject := func(a, b string) []string {
			if o.Kind == domain.NoticeOverlapSymbol {
				return []string{string(o.Symbol.Kind) + ":" + a}
			}
			return []string{"mine:" + a, "theirs:" + b}
		}
		ours := symbolPayload{Kind: o.Symbol.Kind, Name: o.Symbol.Name, Path: o.Symbol.Path}
		other := symbolPayload{Kind: o.Other.Kind, Name: o.Other.Name, Path: o.Other.Path, Source: o.Other.Source}
		out.add(outNotice{to: snd.id, kind: o.Kind,
			key: notices.DedupKey(string(o.Kind), o.SessionID, subject(mine, theirs)),
			payload: symbolNotice{With: partyRef{o.SessionID, o.UserHandle}, Symbol: ours, Other: other, Similarity: o.Similarity,
				DocSimilarity: o.DocSimilarity}})

		ours.Source, other.Source = overlap.SourceSnapshot, ""
		out.add(outNotice{to: o.SessionID, kind: o.Kind,
			key: notices.DedupKey(string(o.Kind), snd.id, subject(theirs, mine)),
			payload: symbolNotice{With: snd.party(), Symbol: other, Other: ours, Similarity: o.Similarity,
				DocSimilarity: o.DocSimilarity}})
	}
	return out.flush(ctx, tx, now)
}

// notifyPlan sends each other session a new plan overlaps one overlap_plan
// notice. A newer plan from the same session replaces the unacked one.
func notifyPlan(ctx context.Context, tx pgx.Tx, now time.Time, snd sender, planID uuid.UUID, summary string, overlaps []overlap.PlanOverlap) error {
	byID := map[uuid.UUID]*planNotice{}
	var order []uuid.UUID
	for _, o := range overlaps {
		n, ok := byID[o.SessionID]
		if !ok {
			n = &planNotice{From: snd.party(), PlanID: planID, Paths: []string{}, Symbols: []string{},
				Summary: symbols.OneLine(summary, maxNoticeSummary)}
			byID[o.SessionID] = n
			order = append(order, o.SessionID)
		}
		switch o.Reason {
		case overlap.ReasonFile:
			n.Paths = appendNew(n.Paths, o.Path)
		case overlap.ReasonSymbol, overlap.ReasonSimilarSymbol:
			n.Symbols = appendNew(n.Symbols, o.Other.Name)
		case overlap.ReasonSummary:
			n.Similarity = o.Similarity
		}
	}
	key := notices.DedupKey(string(domain.NoticeOverlapPlan), snd.id, nil)
	for _, id := range order {
		if err := notices.Insert(ctx, tx, now, id, domain.NoticeOverlapPlan, key, byID[id]); err != nil {
			return err
		}
	}
	return nil
}

func appendNew(s []string, v string) []string {
	for _, x := range s {
		if x == v {
			return s
		}
	}
	return append(s, v)
}
