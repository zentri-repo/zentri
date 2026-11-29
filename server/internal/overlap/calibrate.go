// SPDX-License-Identifier: Apache-2.0

package overlap

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"strings"

	"zentri.dev/zentri/pkg/symbols"
)

// Labels of a calibration pair in examples/symbols.
const (
	LabelNearDuplicate = "near_duplicate"
	LabelDistinct      = "distinct"
)

// Pair is one labeled pair of symbol names of the same kind.
type Pair struct {
	ID       string       `json:"id"`
	Kind     symbols.Kind `json:"kind"`
	Category string       `json:"category"`
	Label    string       `json:"label"`
	A        string       `json:"a"`
	B        string       `json:"b"`
	Note     string       `json:"note"`
}

// LoadPairs reads JSON Lines of pairs. It rejects unknown fields, kinds and
// labels, so a typo in a frozen set fails loudly instead of scoring wrong.
func LoadPairs(r io.Reader) ([]Pair, error) {
	var out []Pair
	sc := bufio.NewScanner(r)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var p Pair
		dec := json.NewDecoder(strings.NewReader(line))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&p); err != nil {
			return nil, fmt.Errorf("line %d: %w", n, err)
		}
		if !p.Kind.Valid() || (p.Label != LabelNearDuplicate && p.Label != LabelDistinct) || p.A == "" || p.B == "" {
			return nil, fmt.Errorf("line %d: bad kind, label, or empty name", n)
		}
		out = append(out, p)
	}
	return out, sc.Err()
}

// Scored is a pair with what matching sees: both names normalized, whether
// they are the same after that, and their pg_trgm similarity.
type Scored struct {
	Pair
	NormalizedA string  `json:"normalized_a"`
	NormalizedB string  `json:"normalized_b"`
	Exact       bool    `json:"exact"`
	Similarity  float64 `json:"similarity"`
}

// Similarity is the pg_trgm similarity() of two normalized names, the
// function the coordinator's match runs.
type Similarity func(ctx context.Context, a, b string) (float64, error)

// Score normalizes each pair as the coordinator does and asks sim for the
// similarity of the normalized names.
func Score(ctx context.Context, pairs []Pair, sim Similarity) ([]Scored, error) {
	out := make([]Scored, len(pairs))
	for i, p := range pairs {
		a, b := symbols.Normalize(p.Kind, p.A), symbols.Normalize(p.Kind, p.B)
		s, err := sim(ctx, a, b)
		if err != nil {
			return nil, fmt.Errorf("pair %s: %w", p.ID, err)
		}
		out[i] = Scored{Pair: p, NormalizedA: a, NormalizedB: b, Exact: a == b, Similarity: s}
	}
	return out, nil
}

// Interval is a proportion with its 95% Wilson score interval, which stays
// honest at the small counts a labeled set has.
type Interval struct {
	Value float64 `json:"value"`
	Low   float64 `json:"low"`
	High  float64 `json:"high"`
	N     int     `json:"n"`
}

// Wilson is k/n with its 95% Wilson score interval. n = 0 is [0, 1].
func Wilson(k, n int) Interval {
	if n == 0 {
		return Interval{High: 1}
	}
	const z = 1.959963984540054
	p, nf := float64(k)/float64(n), float64(n)
	den := 1 + z*z/nf
	mid := (p + z*z/(2*nf)) / den
	half := z * math.Sqrt(p*(1-p)/nf+z*z/(4*nf*nf)) / den
	return Interval{Value: p, Low: max(0, mid-half), High: min(1, mid+half), N: n}
}

// Point is the confusion matrix at one threshold. A pair counts as flagged
// when Classify would match it: the same name after Normalize, or a
// similarity at or above the threshold. A flagged near_duplicate is a true
// positive.
type Point struct {
	Threshold float64  `json:"threshold"`
	TP        int      `json:"tp"`
	FP        int      `json:"fp"`
	FN        int      `json:"fn"`
	TN        int      `json:"tn"`
	Precision Interval `json:"precision"`
	Recall    Interval `json:"recall"`
	F05       float64  `json:"f0_5"`
}

// At scores pairs at threshold t.
func At(pairs []Scored, t float64) Point {
	pt := Point{Threshold: t}
	for _, p := range pairs {
		flagged := p.Exact || p.Similarity >= t
		switch near := p.Label == LabelNearDuplicate; {
		case flagged && near:
			pt.TP++
		case flagged:
			pt.FP++
		case near:
			pt.FN++
		default:
			pt.TN++
		}
	}
	pt.Precision = Wilson(pt.TP, pt.TP+pt.FP)
	pt.Recall = Wilson(pt.TP, pt.TP+pt.FN)
	if p, r := pt.Precision.Value, pt.Recall.Value; p+r > 0 {
		pt.F05 = 1.25 * p * r / (0.25*p + r)
	}
	return pt
}

// Sweep scores pairs at every threshold from lo to hi in steps of step,
// each rounded to three places.
func Sweep(pairs []Scored, lo, hi, step float64) []Point {
	var out []Point
	for i := 0; ; i++ {
		t := math.Round((lo+float64(i)*step)*1000) / 1000
		if t > hi+1e-9 {
			return out
		}
		out = append(out, At(pairs, t))
	}
}

// Best is the point with the highest F0.5, which weighs precision twice as
// much as recall: a notice that is often wrong teaches people to skip the
// rest. A tie goes to the higher threshold, the quieter one.
func Best(points []Point) Point {
	var best Point
	for i, p := range points {
		if i == 0 || p.F05 > best.F05+1e-12 || (math.Abs(p.F05-best.F05) <= 1e-12 && p.Threshold > best.Threshold) {
			best = p
		}
	}
	return best
}

// The sweep that picks the threshold.
const (
	SweepLow  = 0.30
	SweepHigh = 0.95
	SweepStep = 0.01
)

// SetReport is one labeled set scored at the chosen threshold and at the
// shipped one.
type SetReport struct {
	Name    string  `json:"name"`
	Pairs   int     `json:"pairs"`
	Exact   int     `json:"exact"`
	Chosen  Point   `json:"chosen"`
	Shipped Point   `json:"shipped"`
	Misses  []Miss  `json:"misses"`
	Sweep   []Point `json:"sweep,omitempty"`
}

// Miss is a pair the chosen threshold gets wrong.
type Miss struct {
	ID         string  `json:"id"`
	Label      string  `json:"label"`
	A          string  `json:"a"`
	B          string  `json:"b"`
	Similarity float64 `json:"similarity"`
}

// Report is a calibration: the threshold the tuning set picks, and how it
// and the shipped NearDuplicateSimilarity do on every set. Held-out sets
// never take part in the pick.
type Report struct {
	Threshold float64     `json:"threshold"`
	Shipped   float64     `json:"shipped"`
	Tuning    SetReport   `json:"tuning"`
	HeldOut   []SetReport `json:"held_out"`
}

// Set is a named labeled set, scored.
type Set struct {
	Name  string
	Pairs []Scored
}

// Calibrate picks the threshold on tuning alone and then scores every
// held-out set at it.
func Calibrate(tuning Set, heldOut []Set) Report {
	sweep := Sweep(tuning.Pairs, SweepLow, SweepHigh, SweepStep)
	best := Best(sweep)
	rep := Report{Threshold: best.Threshold, Shipped: NearDuplicateSimilarity, Tuning: setReport(tuning, best.Threshold)}
	rep.Tuning.Sweep = sweep
	for _, h := range heldOut {
		rep.HeldOut = append(rep.HeldOut, setReport(h, best.Threshold))
	}
	return rep
}

func setReport(s Set, t float64) SetReport {
	r := SetReport{Name: s.Name, Pairs: len(s.Pairs), Chosen: At(s.Pairs, t), Shipped: At(s.Pairs, NearDuplicateSimilarity), Misses: []Miss{}}
	for _, p := range s.Pairs {
		if p.Exact {
			r.Exact++
		}
		if flagged := p.Exact || p.Similarity >= t; flagged != (p.Label == LabelNearDuplicate) {
			r.Misses = append(r.Misses, Miss{ID: p.ID, Label: p.Label, A: p.A, B: p.B, Similarity: p.Similarity})
		}
	}
	return r
}
