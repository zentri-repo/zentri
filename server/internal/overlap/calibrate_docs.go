// SPDX-License-Identifier: Apache-2.0

package overlap

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"

	"zentri.dev/zentri/pkg/symbols"
)

// DocPair is one labeled pair of symbols of the same kind, each with the
// doc comment the indexer keeps for it.
type DocPair struct {
	ID       string       `json:"id"`
	Kind     symbols.Kind `json:"kind"`
	Category string       `json:"category"`
	Label    string       `json:"label"`
	A        string       `json:"a"`
	DocA     string       `json:"doc_a"`
	B        string       `json:"b"`
	DocB     string       `json:"doc_b"`
	Note     string       `json:"note"`
}

// LoadDocPairs reads JSON Lines of doc pairs. Like LoadPairs it rejects
// unknown fields, kinds, and labels.
func LoadDocPairs(r io.Reader) ([]DocPair, error) {
	var out []DocPair
	sc := bufio.NewScanner(r)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var p DocPair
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

// DocScored is a doc pair with what matching sees: whether the names alone
// match (Classify on the names' pg_trgm similarity), and the cosine of the
// two doc texts, or nil when either doc takes no part.
type DocScored struct {
	DocPair
	NameSimilarity float64  `json:"name_similarity"`
	NameMatch      bool     `json:"name_match"`
	DocSimilarity  *float64 `json:"doc_similarity"`
}

// asScored is the pair as At and Sweep read it: names that match count as
// flagged at any threshold, and a pair without a doc cosine is never
// flagged by the doc.
func (d DocScored) asScored() Scored {
	s := Scored{Pair: Pair{ID: d.ID, Kind: d.Kind, Category: d.Category, Label: d.Label, A: d.A, B: d.B},
		Exact: d.NameMatch, Similarity: -1}
	if d.DocSimilarity != nil {
		s.Similarity = *d.DocSimilarity
	}
	return s
}

// docEmbedBatch is how many texts one Embed call reads while scoring.
const docEmbedBatch = 32

// DocSet is a named labeled doc set, scored. Background holds, in ascending
// order, the doc cosine of every unlabeled pair the set also contains: two
// symbols of one kind from different labeled pairs, both with doc text and
// with different normalized names. Nearly all of them are unrelated, so
// they stand for what a snapshot meets most often, and they show how many
// notices a threshold raises on symbols that only share a codebase.
type DocSet struct {
	Name       string
	Pairs      []DocScored
	Background []float64
}

// ScoreDocs scores each pair as the coordinator would: the names'
// similarity from sim, and the doc texts that scorer reads, embedded by it.
// It scores the set's unlabeled pairs as well.
func ScoreDocs(ctx context.Context, name string, pairs []DocPair, sim Similarity, scorer DocScorer) (DocSet, error) {
	type doc struct {
		pair       int
		kind       symbols.Kind
		normalized string
		text       string
	}
	set := DocSet{Name: name, Pairs: make([]DocScored, len(pairs))}
	var docs []doc
	var texts []string
	index := map[string]int{}
	for i, p := range pairs {
		a, b := symbols.Normalize(p.Kind, p.A), symbols.Normalize(p.Kind, p.B)
		s, err := sim(ctx, a, b)
		if err != nil {
			return DocSet{}, fmt.Errorf("pair %s: %w", p.ID, err)
		}
		m := Classify(Symbol{Kind: p.Kind, Normalized: a}, Symbol{Kind: p.Kind, Normalized: b}, s)
		set.Pairs[i] = DocScored{DocPair: p, NameSimilarity: s, NameMatch: m != NoMatch}
		for _, d := range []doc{{i, p.Kind, a, scorer.Text(p.A, p.DocA)}, {i, p.Kind, b, scorer.Text(p.B, p.DocB)}} {
			docs = append(docs, d)
			if _, ok := index[d.text]; d.text != "" && !ok {
				index[d.text] = len(texts)
				texts = append(texts, d.text)
			}
		}
	}
	vecs := make([][]float32, 0, len(texts))
	for lo := 0; lo < len(texts); lo += docEmbedBatch {
		batch := texts[lo:min(lo+docEmbedBatch, len(texts))]
		vs, err := scorer.Embedder.Embed(ctx, batch)
		if err != nil {
			return DocSet{}, fmt.Errorf("embed docs: %w", err)
		}
		if len(vs) != len(batch) {
			return DocSet{}, fmt.Errorf("embed docs: %d vectors for %d texts", len(vs), len(batch))
		}
		vecs = append(vecs, vs...)
	}
	cosine := func(a, b doc) float64 { return Cosine(vecs[index[a.text]], vecs[index[b.text]]) }
	for i := range set.Pairs {
		if a, b := docs[2*i], docs[2*i+1]; a.text != "" && b.text != "" {
			c := cosine(a, b)
			set.Pairs[i].DocSimilarity = &c
		}
	}
	for i, a := range docs {
		for _, b := range docs[i+1:] {
			if a.pair != b.pair && a.kind == b.kind && a.text != "" && b.text != "" && a.normalized != b.normalized {
				set.Background = append(set.Background, cosine(a, b))
			}
		}
	}
	sort.Float64s(set.Background)
	return set, nil
}

// The sweep that picks a doc threshold. Cosines of related text run higher
// than name trigram scores, so it reaches further up.
const (
	DocSweepLow  = 0.30
	DocSweepHigh = 0.99
)

// MaxBackgroundRate is the largest share of a tuning set's unlabeled pairs a
// doc threshold may flag. The labeled pairs are mostly hard cases, so they
// cannot show how often a threshold fires on symbols that merely share a
// codebase, and that is most of what a snapshot meets: a session that
// changed 30 symbols, beside two others that changed 30 each, forms 1,800
// pairs. The sweep gives up recall before it lets this rate pass 1 in 1,000.
const MaxBackgroundRate = 0.001

// DocPoint is a Point on the labeled pairs with the unlabeled pairs the
// same threshold flags.
type DocPoint struct {
	Point
	Background     int     `json:"background"`
	BackgroundRate float64 `json:"background_rate"`
}

func docAt(s DocSet, scored []Scored, t float64) DocPoint {
	p := DocPoint{Point: At(scored, t)}
	p.Background = len(s.Background) - sort.SearchFloat64s(s.Background, t)
	if n := len(s.Background); n > 0 {
		p.BackgroundRate = float64(p.Background) / float64(n)
	}
	return p
}

// DocSetReport is one doc set scored by names alone, as matching was before
// doc text, and with the doc signal at the chosen and at the shipped
// threshold. Shipped is nil when the scorer has no shipped threshold.
type DocSetReport struct {
	Name            string     `json:"name"`
	Pairs           int        `json:"pairs"`
	WithDocs        int        `json:"with_docs"`
	BackgroundPairs int        `json:"background_pairs"`
	NameOnly        Point      `json:"name_only"`
	Chosen          DocPoint   `json:"chosen"`
	Shipped         *DocPoint  `json:"shipped"`
	Misses          []DocMiss  `json:"misses"`
	Sweep           []DocPoint `json:"sweep,omitempty"`
}

// DocMiss is a pair the chosen threshold gets wrong.
type DocMiss struct {
	ID             string   `json:"id"`
	Category       string   `json:"category"`
	Label          string   `json:"label"`
	A              string   `json:"a"`
	B              string   `json:"b"`
	NameSimilarity float64  `json:"name_similarity"`
	DocSimilarity  *float64 `json:"doc_similarity"`
}

// DocReport is a doc calibration for one scorer: the threshold the tuning
// set picks, and how names alone, it, and the shipped threshold do on every
// set. Held-out sets never take part in the pick. Shipped is 0 when the
// scorer's model has no shipped threshold.
type DocReport struct {
	Model     string         `json:"model"`
	Threshold float64        `json:"threshold"`
	Shipped   float64        `json:"shipped"`
	Tuning    DocSetReport   `json:"tuning"`
	HeldOut   []DocSetReport `json:"held_out"`
}

// CalibrateDocs picks the doc threshold on tuning alone: the best F0.5 on
// the labeled pairs, as Calibrate picks, among the thresholds that flag at
// most MaxBackgroundRate of the unlabeled pairs. It then scores every
// held-out set at the pick.
func CalibrateDocs(scorer DocScorer, tuning DocSet, heldOut []DocSet) DocReport {
	scored := docScored(tuning.Pairs)
	var sweep []DocPoint
	var allowed []Point
	for _, p := range Sweep(scored, DocSweepLow, DocSweepHigh, SweepStep) {
		dp := docAt(tuning, scored, p.Threshold)
		sweep = append(sweep, dp)
		if dp.BackgroundRate <= MaxBackgroundRate {
			allowed = append(allowed, p)
		}
	}
	pick := DocSweepHigh
	if len(allowed) > 0 {
		pick = Best(allowed).Threshold
	}
	rep := DocReport{Model: scorer.Model(), Threshold: pick, Shipped: scorer.Threshold,
		Tuning: docSetReport(tuning, pick, scorer.Threshold)}
	rep.Tuning.Sweep = sweep
	for _, h := range heldOut {
		rep.HeldOut = append(rep.HeldOut, docSetReport(h, pick, scorer.Threshold))
	}
	return rep
}

func docScored(pairs []DocScored) []Scored {
	out := make([]Scored, len(pairs))
	for i, p := range pairs {
		out[i] = p.asScored()
	}
	return out
}

// nameOnly is above any cosine, so At flags by names alone.
const nameOnly = 2

func docSetReport(s DocSet, chosen, shipped float64) DocSetReport {
	scored := docScored(s.Pairs)
	r := DocSetReport{Name: s.Name, Pairs: len(s.Pairs), BackgroundPairs: len(s.Background),
		NameOnly: At(scored, nameOnly), Chosen: docAt(s, scored, chosen), Misses: []DocMiss{}}
	r.NameOnly.Threshold = 0
	if shipped > 0 {
		p := docAt(s, scored, shipped)
		r.Shipped = &p
	}
	for i, p := range s.Pairs {
		if p.DocSimilarity != nil {
			r.WithDocs++
		}
		sc := scored[i]
		if flagged := sc.Exact || sc.Similarity >= chosen; flagged != (p.Label == LabelNearDuplicate) {
			r.Misses = append(r.Misses, DocMiss{ID: p.ID, Category: p.Category, Label: p.Label, A: p.A, B: p.B,
				NameSimilarity: p.NameSimilarity, DocSimilarity: p.DocSimilarity})
		}
	}
	return r
}
