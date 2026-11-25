// SPDX-License-Identifier: Apache-2.0

package intents

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"zentri.dev/zentri/server/internal/domain"
)

// Thresholds decide the class of a match. Each project may override them.
type Thresholds struct {
	// DuplicateCosine marks a duplicate (or already done) by meaning.
	DuplicateCosine float64 `json:"duplicate_cosine"`
	// PartialCosine marks a partial overlap by meaning.
	PartialCosine float64 `json:"partial_cosine"`
	// AreaJaccard marks a partial overlap by touched areas.
	AreaJaccard float64 `json:"area_jaccard"`
	// DedupWindowMS is how long a registration blocks near-copies outright.
	DedupWindowMS int64 `json:"dedup_window_ms"`
	// DedupCosine is the similarity that counts as a copy inside the window.
	DedupCosine float64 `json:"dedup_cosine"`
	// TicketPatterns are RE2 patterns. Empty means DefaultTicketPatterns.
	TicketPatterns []string `json:"ticket_patterns"`
}

// DedupWindow returns the window as a duration.
func (t Thresholds) DedupWindow() time.Duration {
	return time.Duration(t.DedupWindowMS) * time.Millisecond
}

// Default thresholds per embedder family, chosen by the calibration run on
// examples/intents (docs/adr/0006-intent-pipeline.md). The hash embedder
// scores shared wording, so its scale differs from a semantic model's.
// DefaultSemantic was measured with Ollama's nomic-embed-text, the only
// semantic model calibrated so far. On that set neither embedder's cosine
// separated partial overlaps or paraphrases from new work in the same area
// while holding duplicate precision at MinDuplicatePrecision, so each partial
// threshold equals its duplicate threshold: cosine flags near copies, and
// tickets and touched areas carry the rest.
var (
	DefaultSemantic = Thresholds{DuplicateCosine: 0.95, PartialCosine: 0.95, AreaJaccard: 0.5, DedupWindowMS: 5000, DedupCosine: 0.97}
	DefaultHash     = Thresholds{DuplicateCosine: 0.79, PartialCosine: 0.79, AreaJaccard: 0.5, DedupWindowMS: 5000, DedupCosine: 0.97}
)

// DefaultsFor returns the defaults for an embedding model name.
func DefaultsFor(model string) Thresholds {
	if strings.HasPrefix(model, "hash-") {
		return DefaultHash
	}
	return DefaultSemantic
}

// Validate checks that the thresholds make sense together.
func (t Thresholds) Validate() error {
	for name, v := range map[string]float64{
		"duplicate_cosine": t.DuplicateCosine, "partial_cosine": t.PartialCosine,
		"area_jaccard": t.AreaJaccard, "dedup_cosine": t.DedupCosine,
	} {
		if math.IsNaN(v) || v <= 0 || v > 1 {
			return fmt.Errorf("%s must be in (0, 1]", name)
		}
	}
	if t.PartialCosine > t.DuplicateCosine {
		return fmt.Errorf("partial_cosine must not exceed duplicate_cosine")
	}
	if t.DedupWindowMS < 0 || t.DedupWindowMS > 10*60*1000 {
		return fmt.Errorf("dedup_window_ms must be between 0 and 600000")
	}
	_, err := CompileTicketPatterns(t.TicketPatterns)
	return err
}

// Signals are the evidence that links an incoming intent to one candidate.
type Signals struct {
	// Cosine is nil when either side has no vector from the same model.
	Cosine           *float64
	SameTicket       bool
	DifferentTickets bool
	Ticket           string
	OtherTicket      string
	AreaJaccard      float64
	AreaOverlap      []string
}

// Verdict is the class of one candidate and why.
type Verdict struct {
	Class   domain.IntentClass
	Score   float64
	Reasons []string
}

// Judge classifies one candidate. It is pure, and calibration calls it with
// exactly the logic the coordinator uses.
func Judge(s Signals, status domain.IntentStatus, t Thresholds) Verdict {
	var v Verdict
	dupCos := s.Cosine != nil && *s.Cosine >= t.DuplicateCosine
	partCos := s.Cosine != nil && *s.Cosine >= t.PartialCosine
	area := s.AreaJaccard > 0 && s.AreaJaccard >= t.AreaJaccard
	if s.SameTicket {
		v.Reasons = append(v.Reasons, "same ticket "+s.Ticket)
	}
	if s.Cosine != nil && partCos {
		v.Reasons = append(v.Reasons, fmt.Sprintf("text similarity %.2f", *s.Cosine))
	}
	if dupCos && s.DifferentTickets {
		v.Reasons = append(v.Reasons, fmt.Sprintf("different tickets %s and %s", s.Ticket, s.OtherTicket))
	}
	if len(s.AreaOverlap) > 0 {
		v.Reasons = append(v.Reasons, fmt.Sprintf("touches %s (area overlap %.2f)", strings.Join(s.AreaOverlap, ", "), s.AreaJaccard))
	}
	switch {
	case s.SameTicket || (dupCos && !s.DifferentTickets):
		v.Class = domain.ClassActiveDuplicate
		if status == domain.IntentDone {
			v.Class = domain.ClassAlreadyDone
		}
	case partCos || area:
		v.Class = domain.ClassPartialOverlap
	default:
		v.Class = domain.ClassNew
	}
	if s.Cosine != nil {
		v.Score = *s.Cosine
	}
	v.Score = max(v.Score, s.AreaJaccard)
	if s.SameTicket {
		v.Score = 1
	}
	v.Score = math.Round(v.Score*1000) / 1000
	return v
}

// signalsFor gathers the evidence between an incoming extraction and one
// stored intent. cos is nil when the two have no comparable vectors.
func signalsFor(in Extraction, cos *float64, otherTicket *string, otherAreas []string) Signals {
	s := Signals{Cosine: cos}
	s.SameTicket, s.DifferentTickets, s.Ticket = ticketSignals(in, otherTicket)
	if otherTicket != nil {
		s.OtherTicket = *otherTicket
	}
	s.AreaJaccard, s.AreaOverlap = areaJaccard(in.TouchedAreas, otherAreas)
	return s
}

// ticketSignals compares the incoming ticket, or its weak lowercase
// look-alikes, with a candidate's ticket.
func ticketSignals(in Extraction, other *string) (same, different bool, ticket string) {
	if other == nil {
		return false, false, ""
	}
	if in.TicketRef != nil {
		return *in.TicketRef == *other, *in.TicketRef != *other, *in.TicketRef
	}
	if slices.Contains(in.weakTickets, *other) {
		return true, false, *other
	}
	return false, false, ""
}

// overlaps reports whether two normalized paths name the same file or one
// contains the other.
func overlaps(a, b string) bool {
	return a == b || strings.HasPrefix(b, a+"/") || strings.HasPrefix(a, b+"/")
}

// areaJaccard is Jaccard similarity generalized to directories: an area
// overlaps another when they are equal or one contains the other. The
// intersection size is the smaller of the two sides' overlapping counts, so
// identical sets score 1 and disjoint sets score 0. It returns the incoming
// areas that overlap.
func areaJaccard(in, other []string) (float64, []string) {
	if len(in) == 0 || len(other) == 0 {
		return 0, nil
	}
	var shared []string
	for _, a := range in {
		if slices.ContainsFunc(other, func(b string) bool { return overlaps(a, b) }) {
			shared = append(shared, a)
		}
	}
	otherShared := 0
	for _, b := range other {
		if slices.ContainsFunc(in, func(a string) bool { return overlaps(a, b) }) {
			otherShared++
		}
	}
	m := min(len(shared), otherShared)
	if m == 0 {
		return 0, nil
	}
	return float64(m) / float64(len(in)+len(other)-m), shared
}

// Candidate is an existing intent that matched, as the check response shows
// it.
type Candidate struct {
	IntentID    uuid.UUID           `json:"intent_id"`
	Status      domain.IntentStatus `json:"status"`
	UserHandle  string              `json:"user_handle"`
	Own         bool                `json:"own"`
	SessionID   *uuid.UUID          `json:"session_id"`
	TicketRef   *string             `json:"ticket_ref"`
	Summary     string              `json:"summary"`
	Class       domain.IntentClass  `json:"class"`
	Score       float64             `json:"score"`
	Cosine      *float64            `json:"cosine"`
	SameTicket  bool                `json:"same_ticket"`
	AreaOverlap []string            `json:"area_overlap"`
	Reasons     []string            `json:"reasons"`
	CreatedAt   time.Time           `json:"created_at"`

	userID uuid.UUID
	forkOf *uuid.UUID
}

// maxCandidates is how many candidates a check returns.
const maxCandidates = 5

// rank sorts candidates, most blocking first, and drops plain non-matches.
func rank(cands []Candidate) []Candidate {
	out := slices.DeleteFunc(cands, func(c Candidate) bool { return c.Class == domain.ClassNew })
	slices.SortStableFunc(out, func(a, b Candidate) int {
		return cmp.Or(
			cmp.Compare(b.Class.Rank(), a.Class.Rank()),
			cmp.Compare(b.Score, a.Score),
			b.CreatedAt.Compare(a.CreatedAt),
			strings.Compare(a.IntentID.String(), b.IntentID.String()),
		)
	})
	if len(out) > maxCandidates {
		out = out[:maxCandidates]
	}
	return out
}

// Choices lists the resolutions a caller may pick for a class, and the one
// --yes picks. An empty list means the intent registers as is.
//
// A same-user duplicate never joins automatically: merge, queue, run_anyway,
// or fork. Another user's duplicate offers join_as_watcher (the default) or
// escalate. Inside the dedup window, run_anyway and fork are refused. A
// requester may only queue, so run_anyway becomes queue and fork goes away.
func Choices(class domain.IntentClass, sameUser, requester, windowHit bool) ([]domain.Resolution, *domain.Resolution) {
	var cs []domain.Resolution
	var def domain.Resolution
	switch class {
	case domain.ClassActiveDuplicate:
		if sameUser {
			cs = []domain.Resolution{domain.ResolutionMerge, domain.ResolutionQueue, domain.ResolutionRunAnyway, domain.ResolutionFork}
		} else {
			cs = []domain.Resolution{domain.ResolutionJoinAsWatcher, domain.ResolutionEscalate}
			def = domain.ResolutionJoinAsWatcher
		}
	case domain.ClassAlreadyDone:
		cs = []domain.Resolution{domain.ResolutionRunAnyway, domain.ResolutionEscalate}
	case domain.ClassPartialOverlap:
		cs = []domain.Resolution{domain.ResolutionRunAnyway, domain.ResolutionQueue}
		def = domain.ResolutionRunAnyway
	default:
		return []domain.Resolution{}, nil
	}
	if windowHit {
		cs = slices.DeleteFunc(cs, func(r domain.Resolution) bool {
			return r == domain.ResolutionRunAnyway || r == domain.ResolutionFork
		})
	}
	if requester {
		var rs []domain.Resolution
		for _, r := range cs {
			switch r {
			case domain.ResolutionFork:
				continue
			case domain.ResolutionRunAnyway:
				r = domain.ResolutionQueue
			}
			if !slices.Contains(rs, r) {
				rs = append(rs, r)
			}
		}
		cs = rs
		if def == domain.ResolutionRunAnyway {
			def = domain.ResolutionQueue
		}
	}
	if def == domain.ResolutionNone || !slices.Contains(cs, def) {
		return cs, nil
	}
	return cs, &def
}
