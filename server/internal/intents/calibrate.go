// SPDX-License-Identifier: Apache-2.0

package intents

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"slices"
	"sort"

	"zentri.dev/zentri/pkg/paths"
	"zentri.dev/zentri/server/internal/domain"
)

// Pair is one labeled example from examples/intents/pairs.jsonl.
type Pair struct {
	ID       string             `json:"id"`
	Kind     string             `json:"kind"`
	Label    domain.IntentClass `json:"label"`
	Existing struct {
		Prompt string              `json:"prompt"`
		Status domain.IntentStatus `json:"status"`
	} `json:"existing"`
	Incoming struct {
		Prompt string `json:"prompt"`
	} `json:"incoming"`
	Note string `json:"note"`
}

// LoadPairs reads JSON Lines pairs and checks each one.
func LoadPairs(r io.Reader) ([]Pair, error) {
	var out []Pair
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for line := 1; sc.Scan(); line++ {
		if len(sc.Bytes()) == 0 {
			continue
		}
		dec := json.NewDecoder(bytes.NewReader(sc.Bytes()))
		dec.DisallowUnknownFields()
		var p Pair
		if err := dec.Decode(&p); err != nil {
			return nil, fmt.Errorf("line %d: %w", line, err)
		}
		if !slices.Contains(domain.IntentClasses, p.Label) || !p.Existing.Status.Matchable() ||
			ValidatePrompt(p.Existing.Prompt) != nil || ValidatePrompt(p.Incoming.Prompt) != nil {
			return nil, fmt.Errorf("line %d (%s): bad label, status, or prompt", line, p.ID)
		}
		out = append(out, p)
	}
	return out, sc.Err()
}

// scored is a pair with its threshold-free signals computed once.
type scored struct {
	pair    Pair
	signals Signals
}

// Score runs extraction and embedding for every pair, the same way Check
// does for one existing intent.
func Score(ctx context.Context, pairs []Pair, emb Embedder) ([]scored, error) {
	tp, err := CompileTicketPatterns(nil)
	if err != nil {
		return nil, err
	}
	out := make([]scored, len(pairs))
	for i, p := range pairs {
		old := Heuristic(p.Existing.Prompt, tp, paths.Options{})
		in := Heuristic(p.Incoming.Prompt, tp, paths.Options{})
		vs, err := emb.Embed(ctx, []string{old.NormalizedText, in.NormalizedText})
		if err != nil {
			return nil, fmt.Errorf("%s: embed: %w", p.ID, err)
		}
		c := cosine(vs[0], vs[1])
		out[i] = scored{pair: p, signals: signalsFor(in, &c, old.TicketRef, old.TouchedAreas)}
	}
	return out, nil
}

// ClassStats are one class's results.
type ClassStats struct {
	Support   int     `json:"support"`
	Predicted int     `json:"predicted"`
	Correct   int     `json:"correct"`
	Precision float64 `json:"precision"`
	Recall    float64 `json:"recall"`
	F1        float64 `json:"f1"`
}

// KindStats are one kind's results.
type KindStats struct {
	Pairs   int `json:"pairs"`
	Correct int `json:"correct"`
}

// Result is how one set of thresholds did on a set of pairs.
type Result struct {
	Thresholds Thresholds                                        `json:"thresholds"`
	Accuracy   float64                                           `json:"accuracy"`
	MacroF1    float64                                           `json:"macro_f1"`
	Classes    map[domain.IntentClass]*ClassStats                `json:"classes"`
	Kinds      map[string]*KindStats                             `json:"kinds"`
	Confusion  map[domain.IntentClass]map[domain.IntentClass]int `json:"confusion"`
	Misses     []string                                          `json:"misses"`
}

// Evaluate classifies every pair with th.
func Evaluate(ps []scored, th Thresholds) Result {
	r := Result{
		Thresholds: th,
		Classes:    map[domain.IntentClass]*ClassStats{},
		Kinds:      map[string]*KindStats{},
		Confusion:  map[domain.IntentClass]map[domain.IntentClass]int{},
		Misses:     []string{},
	}
	for _, c := range domain.IntentClasses {
		r.Classes[c] = &ClassStats{}
		r.Confusion[c] = map[domain.IntentClass]int{}
	}
	correct := 0
	for _, s := range ps {
		got := Judge(s.signals, s.pair.Existing.Status, th).Class
		want := s.pair.Label
		r.Classes[want].Support++
		r.Classes[got].Predicted++
		r.Confusion[want][got]++
		k := r.Kinds[s.pair.Kind]
		if k == nil {
			k = &KindStats{}
			r.Kinds[s.pair.Kind] = k
		}
		k.Pairs++
		if got == want {
			correct++
			k.Correct++
			r.Classes[got].Correct++
		} else {
			r.Misses = append(r.Misses, fmt.Sprintf("%s %s: want %s, got %s", s.pair.ID, s.pair.Kind, want, got))
		}
	}
	var f1s float64
	for _, c := range domain.IntentClasses {
		st := r.Classes[c]
		st.Precision = ratio(st.Correct, st.Predicted)
		st.Recall = ratio(st.Correct, st.Support)
		if st.Precision+st.Recall > 0 {
			st.F1 = round3(2 * st.Precision * st.Recall / (st.Precision + st.Recall))
		}
		f1s += st.F1
	}
	r.Accuracy = ratio(correct, len(ps))
	r.MacroF1 = round3(f1s / float64(len(domain.IntentClasses)))
	return r
}

func ratio(a, b int) float64 {
	if b == 0 {
		return 0
	}
	return round3(float64(a) / float64(b))
}

func round3(x float64) float64 { return math.Round(x*1000) / 1000 }

// MinDuplicatePrecision is the floor a sweep holds for active_duplicate and
// already_done precision. A false duplicate can stop real work (with --yes,
// another user's duplicate joins as a watcher instead of running), so the
// sweep gives up recall before it gives up this precision.
const MinDuplicatePrecision = 0.95

// Sweep tries a grid of thresholds and returns the best by macro F1 among
// those that keep duplicate precision at MinDuplicatePrecision or better.
// Ties go to the higher duplicate threshold, then the higher partial
// threshold, then the higher area threshold, so the pick leans toward asking
// less often.
func Sweep(ps []scored, base Thresholds) Result {
	var best Result
	first := true
	for dup := 0.50; dup <= 0.99+1e-9; dup += 0.01 {
		for part := 0.30; part <= dup+1e-9; part += 0.01 {
			for area := 0.2; area <= 1.0+1e-9; area += 0.1 {
				th := base
				th.DuplicateCosine, th.PartialCosine, th.AreaJaccard = round3(dup), round3(min(part, dup)), round3(area)
				r := Evaluate(ps, th)
				if first || better(r, best) {
					best, first = r, false
				}
			}
		}
	}
	return best
}

// safe reports whether a result keeps duplicate precision at the floor. A
// class nothing was predicted as counts as safe.
func (r Result) safe() bool {
	for _, c := range []domain.IntentClass{domain.ClassActiveDuplicate, domain.ClassAlreadyDone} {
		if st := r.Classes[c]; st.Predicted > 0 && st.Precision < MinDuplicatePrecision {
			return false
		}
	}
	return true
}

func better(a, b Result) bool {
	if a.safe() != b.safe() {
		return a.safe()
	}
	if a.MacroF1 != b.MacroF1 {
		return a.MacroF1 > b.MacroF1
	}
	if a.Thresholds.DuplicateCosine != b.Thresholds.DuplicateCosine {
		return a.Thresholds.DuplicateCosine > b.Thresholds.DuplicateCosine
	}
	if a.Thresholds.PartialCosine != b.Thresholds.PartialCosine {
		return a.Thresholds.PartialCosine > b.Thresholds.PartialCosine
	}
	return a.Thresholds.AreaJaccard > b.Thresholds.AreaJaccard
}

// CrossValidate fits thresholds on half the pairs and scores them on the
// other half, both ways, so a report can show how much the sweep overfits.
// The halves alternate by position, which keeps every kind on both sides.
func CrossValidate(ps []scored, base Thresholds) (heldOutMacroF1 [2]float64) {
	var a, b []scored
	for i, s := range ps {
		if i%2 == 0 {
			a = append(a, s)
		} else {
			b = append(b, s)
		}
	}
	heldOutMacroF1[0] = Evaluate(b, Sweep(a, base).Thresholds).MacroF1
	heldOutMacroF1[1] = Evaluate(a, Sweep(b, base).Thresholds).MacroF1
	return heldOutMacroF1
}

// Report is the calibration output for one embedder.
type Report struct {
	Embedder     string                `json:"embedder"`
	Pairs        int                   `json:"pairs"`
	Defaults     Result                `json:"defaults"`
	Best         Result                `json:"best"`
	HeldOutF1    [2]float64            `json:"held_out_macro_f1"`
	CosineByKind map[string][3]float64 `json:"cosine_by_kind"`
}

// Calibrate scores the pairs with emb and reports the shipped defaults, the
// best thresholds on this set, and a two-fold held-out score.
func Calibrate(ctx context.Context, pairs []Pair, emb Embedder) (Report, error) {
	ps, err := Score(ctx, pairs, emb)
	if err != nil {
		return Report{}, err
	}
	def := DefaultsFor(emb.Model())
	rep := Report{
		Embedder:     emb.Model(),
		Pairs:        len(ps),
		Defaults:     Evaluate(ps, def),
		Best:         Sweep(ps, def),
		HeldOutF1:    CrossValidate(ps, def),
		CosineByKind: map[string][3]float64{},
	}
	byKind := map[string][]float64{}
	for _, s := range ps {
		byKind[s.pair.Kind] = append(byKind[s.pair.Kind], *s.signals.Cosine)
	}
	for k, cs := range byKind {
		sort.Float64s(cs)
		rep.CosineByKind[k] = [3]float64{round3(cs[0]), round3(cs[len(cs)/2]), round3(cs[len(cs)-1])}
	}
	return rep, nil
}
