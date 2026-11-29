// SPDX-License-Identifier: Apache-2.0

// Package overlap holds the rules that decide when the work of two sessions
// overlaps (ADR-0007, section 10). Its functions are pure: package plans
// loads the other sessions' claims, plans, and symbols, and hands them here.
package overlap

import (
	"cmp"
	"math"
	"slices"
	"strings"

	"github.com/google/uuid"

	"zentri.dev/zentri/pkg/symbols"
	"zentri.dev/zentri/server/internal/domain"
)

// NearDuplicateSimilarity is the pg_trgm similarity of two normalized names
// at or above which two symbols of the same kind count as near duplicates.
// `zentri-server overlap calibrate` picked it on examples/symbols/pairs.jsonl
// (ADR-0007, "Slice 2 as built"). Name trigrams are a weak signal: precision
// and recall are both near 0.7 there and on the held-out set.
const NearDuplicateSimilarity = 0.63

// MaxResults bounds the overlaps one plan or snapshot reports. The most
// direct overlaps come first, so a cut drops the weakest.
const MaxResults = 100

// Source is where another session's side of an overlap comes from.
type Source string

// Sources.
const (
	SourceClaim    Source = "claim"
	SourcePlan     Source = "plan"
	SourceSnapshot Source = "snapshot"
)

// Party is another active session.
type Party struct {
	SessionID  uuid.UUID
	UserHandle string
}

// Symbol is a public symbol as matching sees it. Path is empty for a symbol
// named in a plan.
type Symbol struct {
	Kind       symbols.Kind
	Name       string
	Normalized string
	Path       string
}

func (s Symbol) ref() SymbolRef { return SymbolRef{Kind: s.Kind, Name: s.Name, Path: s.Path} }

// Candidate is another session's symbol that the SQL edge found close to
// Mine, one of ours: the same kind, at or above NearDuplicateSimilarity.
type Candidate struct {
	Mine int
	Party
	Source     Source
	Symbol     Symbol
	Similarity float64
}

// Match is how two symbols overlap.
type Match int

// Matches.
const (
	NoMatch Match = iota
	// Exact is the same kind and normalized name.
	Exact
	// Near is the same kind, a different normalized name, and a similarity
	// at or above NearDuplicateSimilarity.
	Near
)

// Classify decides how two symbols overlap, given the pg_trgm similarity of
// their normalized names.
func Classify(mine, theirs Symbol, similarity float64) Match {
	switch {
	case mine.Kind != theirs.Kind:
		return NoMatch
	case mine.Normalized == theirs.Normalized:
		return Exact
	case similarity >= NearDuplicateSimilarity:
		return Near
	}
	return NoMatch
}

// PathsOverlap reports whether two plan paths cover the same file: they are
// equal, or one ends in "/" and the other lies under it. A claim is a path
// that never ends in "/".
func PathsOverlap(a, b string) bool {
	switch {
	case a == b:
		return true
	case strings.HasSuffix(a, "/") && strings.HasPrefix(b, a):
		return true
	case strings.HasSuffix(b, "/") && strings.HasPrefix(a, b):
		return true
	}
	return false
}

// SymbolRef names a symbol in a result.
type SymbolRef struct {
	Kind symbols.Kind `json:"kind"`
	Name string       `json:"name"`
	Path string       `json:"path"`
}

// OtherRef is another session's symbol and where it comes from.
type OtherRef struct {
	SymbolRef
	Source Source `json:"source"`
}

// SymbolOverlap is one of a snapshot's symbols and another session's. Kind
// is NoticeOverlapSymbol for an exact match and NoticeSymbolNearDuplicate
// for a near one.
type SymbolOverlap struct {
	Kind       domain.NoticeKind `json:"kind"`
	SessionID  uuid.UUID         `json:"session_id"`
	UserHandle string            `json:"user_handle"`
	Symbol     SymbolRef         `json:"symbol"`
	Other      OtherRef          `json:"other"`
	Similarity float64           `json:"similarity"`
}

// Snapshot lists the overlaps of a snapshot's symbols with the candidates:
// exact matches first, then near ones, each by session and name.
func Snapshot(mine []Symbol, cands []Candidate) []SymbolOverlap {
	out := []SymbolOverlap{}
	for _, c := range cands {
		m := mine[c.Mine]
		var kind domain.NoticeKind
		switch Classify(m, c.Symbol, c.Similarity) {
		case Exact:
			kind = domain.NoticeOverlapSymbol
		case Near:
			kind = domain.NoticeSymbolNearDuplicate
		default:
			continue
		}
		out = append(out, SymbolOverlap{Kind: kind, SessionID: c.SessionID, UserHandle: c.UserHandle,
			Symbol: m.ref(), Other: OtherRef{SymbolRef: c.Symbol.ref(), Source: c.Source},
			Similarity: similarity(kind == domain.NoticeOverlapSymbol, c.Similarity)})
	}
	slices.SortFunc(out, func(a, b SymbolOverlap) int {
		return cmp.Or(
			cmp.Compare(rank(a.Kind == domain.NoticeOverlapSymbol), rank(b.Kind == domain.NoticeOverlapSymbol)),
			cmp.Compare(a.UserHandle, b.UserHandle),
			cmp.Compare(a.SessionID.String(), b.SessionID.String()),
			compareRef(a.Symbol, b.Symbol),
			compareRef(a.Other.SymbolRef, b.Other.SymbolRef),
			cmp.Compare(a.Other.Source, b.Other.Source))
	})
	out = slices.Compact(out)
	return out[:min(len(out), MaxResults)]
}

// Reason is why a plan overlaps another session's work.
type Reason string

// Reasons, most direct first.
const (
	// ReasonFile is a plan file that covers a live claim or a file of
	// another plan.
	ReasonFile Reason = "file"
	// ReasonSymbol is a plan symbol that another session plans or changes.
	ReasonSymbol Reason = "symbol"
	// ReasonSimilarSymbol is a plan symbol near one that another session
	// plans or changes.
	ReasonSimilarSymbol Reason = "similar_symbol"
	// ReasonSummary is a plan summary close to another plan's.
	ReasonSummary Reason = "summary"
)

var reasons = []Reason{ReasonFile, ReasonSymbol, ReasonSimilarSymbol, ReasonSummary}

// PlanOverlap is one way a plan overlaps another session's work. Path is
// the other session's path or directory, for ReasonFile. Symbol is ours and
// Other is theirs, for a symbol reason. Similarity is set for
// ReasonSimilarSymbol and ReasonSummary.
type PlanOverlap struct {
	Reason     Reason     `json:"reason"`
	SessionID  uuid.UUID  `json:"session_id"`
	UserHandle string     `json:"user_handle"`
	Source     Source     `json:"source"`
	Path       string     `json:"path,omitempty"`
	Symbol     *SymbolRef `json:"symbol,omitempty"`
	Other      *SymbolRef `json:"other,omitempty"`
	Similarity *float64   `json:"similarity,omitempty"`
}

// Claim is another session's live claim.
type Claim struct {
	Party
	Path string
}

// OtherPlan is another session's current plan. Similarity is the cosine of
// the two summaries' embeddings, or nil when they cannot be compared: either
// has no embedding, or the two came from different models.
type OtherPlan struct {
	Party
	Files      []string
	Similarity *float64
}

// PlanSubject is what a new plan says it will touch.
type PlanSubject struct {
	Files   []string
	Symbols []Symbol
}

// Plan lists the overlaps of a new plan with other sessions' claims, plans,
// and symbols, grouped by session and most direct first. A summary counts
// when its similarity reaches partialCosine.
func Plan(p PlanSubject, claims []Claim, plans []OtherPlan, cands []Candidate, partialCosine float64) []PlanOverlap {
	out := []PlanOverlap{}
	covers := func(path string) bool {
		return slices.ContainsFunc(p.Files, func(f string) bool { return PathsOverlap(f, path) })
	}
	for _, c := range claims {
		if covers(c.Path) {
			out = append(out, PlanOverlap{Reason: ReasonFile, SessionID: c.SessionID, UserHandle: c.UserHandle,
				Source: SourceClaim, Path: c.Path})
		}
	}
	for _, o := range plans {
		for _, f := range o.Files {
			if covers(f) {
				out = append(out, PlanOverlap{Reason: ReasonFile, SessionID: o.SessionID, UserHandle: o.UserHandle,
					Source: SourcePlan, Path: f})
			}
		}
		if o.Similarity != nil && *o.Similarity >= partialCosine {
			sim := similarity(false, *o.Similarity)
			out = append(out, PlanOverlap{Reason: ReasonSummary, SessionID: o.SessionID, UserHandle: o.UserHandle,
				Source: SourcePlan, Similarity: &sim})
		}
	}
	for _, c := range cands {
		m := p.Symbols[c.Mine]
		o := PlanOverlap{SessionID: c.SessionID, UserHandle: c.UserHandle, Source: c.Source}
		switch Classify(m, c.Symbol, c.Similarity) {
		case Exact:
			o.Reason = ReasonSymbol
		case Near:
			o.Reason = ReasonSimilarSymbol
			sim := similarity(false, c.Similarity)
			o.Similarity = &sim
		default:
			continue
		}
		mine, theirs := m.ref(), c.Symbol.ref()
		o.Symbol, o.Other = &mine, &theirs
		out = append(out, o)
	}
	slices.SortFunc(out, comparePlan)
	out = slices.CompactFunc(out, func(a, b PlanOverlap) bool { return comparePlan(a, b) == 0 })
	return out[:min(len(out), MaxResults)]
}

func comparePlan(a, b PlanOverlap) int {
	return cmp.Or(
		cmp.Compare(slices.Index(reasons, a.Reason), slices.Index(reasons, b.Reason)),
		cmp.Compare(a.UserHandle, b.UserHandle),
		cmp.Compare(a.SessionID.String(), b.SessionID.String()),
		cmp.Compare(a.Source, b.Source),
		cmp.Compare(a.Path, b.Path),
		compareRefPtr(a.Symbol, b.Symbol),
		compareRefPtr(a.Other, b.Other))
}

func compareRef(a, b SymbolRef) int {
	return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Name, b.Name), cmp.Compare(a.Path, b.Path))
}

func compareRefPtr(a, b *SymbolRef) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return -1
	case b == nil:
		return 1
	}
	return compareRef(*a, *b)
}

func rank(first bool) int {
	if first {
		return 0
	}
	return 1
}

// similarity is what a result shows: 1 for an exact match, else the score
// rounded to three places. Matching uses the unrounded score.
func similarity(exact bool, s float64) float64 {
	if exact {
		return 1
	}
	return math.Round(s*1000) / 1000
}
