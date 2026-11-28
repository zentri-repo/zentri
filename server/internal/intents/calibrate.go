// SPDX-License-Identifier: Apache-2.0

package intents

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"slices"
	"sort"
	"time"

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

// What calibration embeds for each prompt.
const (
	// TextNormalized is the heuristic's content words, what Check embeds.
	TextNormalized = "normalized"
	// TextRaw is the prompt as written.
	TextRaw = "raw"
	// TextSummary is the LLM extractor's summary, or the normalized text
	// when the extractor did not answer.
	TextSummary = "summary"
)

// What the judge sees of the existing task.
const (
	// JudgeSeesRaw is the existing prompt as written: the coordinator holds
	// the data key and opens the sealed prompt.
	JudgeSeesRaw = "raw"
	// JudgeSeesStored is the summary, else the normalized text: all the
	// coordinator has in plaintext without the data key. The coordinator
	// does not judge then, and this shows why (ADR-0006).
	JudgeSeesStored = "stored"
)

// ScoreOptions are the calibration knobs besides the embedder. The zero
// value scores the way Check does with no LLM configured.
type ScoreOptions struct {
	Text      string // TextNormalized (default), TextRaw, or TextSummary
	Extractor LLM    // optional: runs the LLM extractor on both prompts
	Judge     Comparer
	// JudgeFloor is the lowest cosine the judge reads, so a sweep can place
	// JudgeCosine anywhere above it.
	JudgeFloor float64
	// JudgeCeiling, when set, is the cosine from which the judge is not
	// asked, as DuplicateCosine is in a check.
	JudgeCeiling  float64
	JudgeExisting string // JudgeSeesRaw (default) or JudgeSeesStored
	// JudgeTop, when set, scores each incoming task the way a check does:
	// with every pair's existing task as the store, the judge reads the
	// JudgeTop closest in order and stops at its first failure, and the
	// answer is the most blocking class among those candidates and the
	// pair's own. 0 judges only the pair's own existing task, wherever it
	// ranks.
	JudgeTop int
	// Budget is the model time one check may spend, as CheckModelBudget is
	// in the coordinator: the incoming task's extraction and embedding run
	// under it, and its judge calls get what is left. 0 means none.
	Budget time.Duration
}

// candidate is a stored task from another pair that a check would weigh
// next to the pair's own: one of the JudgeTop closest.
type candidate struct {
	from    string // the pair whose existing task this is
	signals Signals
	status  domain.IntentStatus
	rel     Relation
}

// scored is a pair with its threshold-free evidence computed once.
type scored struct {
	pair    Pair
	signals Signals
	rel     Relation
	// others are the other pairs' existing tasks among the JudgeTop
	// closest, when JudgeTop is set.
	others []candidate
	// vecs are the existing and incoming vectors, kept for Retrieval.
	vecs [2][]float32
	// rank is where the pair's existing task falls among every pair's
	// existing task by cosine to the incoming one, from 1.
	rank int
	// latency is the incoming side's model time: extraction, embedding,
	// and every judge call its check makes.
	latency time.Duration
}

// ScoreStats count model calls and failures during scoring. A failed
// extraction falls back to the heuristic and a failed judgement to the
// thresholds, as they do in the coordinator.
type ScoreStats struct {
	ExtractFailures int `json:"extract_failures"`
	// EmbedFailures leave a pair without a cosine, as a degraded check.
	EmbedFailures int `json:"embed_failures"`
	Judged        int `json:"judged"`
	JudgeFailures int `json:"judge_failures"`
	// CheckFailures counts checks whose judge stopped at a failure.
	CheckFailures int `json:"check_failures"`
}

// Score runs extraction and embedding for every pair, the same way Check
// does for one existing intent.
func Score(ctx context.Context, pairs []Pair, emb Embedder) ([]scored, error) {
	ps, _, err := ScoreWith(ctx, pairs, emb, ScoreOptions{})
	return ps, err
}

// stored is one pair's existing task as the coordinator keeps it.
type stored struct {
	ex  Extraction
	vec []float32
}

// ScoreWith is Score with a choice of embedded text, LLM extractor, and
// LLM judge.
func ScoreWith(ctx context.Context, pairs []Pair, emb Embedder, opt ScoreOptions) ([]scored, ScoreStats, error) {
	var st ScoreStats
	tp, err := CompileTicketPatterns(nil)
	if err != nil {
		return nil, st, err
	}
	extract := func(ctx context.Context, prompt string) Extraction {
		ex := Heuristic(prompt, tp, paths.Options{})
		if opt.Extractor == nil {
			return ex
		}
		out, err := opt.Extractor.Extract(ctx, prompt)
		if err == nil {
			var merged Extraction
			if merged, err = mergeLLM(prompt, ex, out, tp, paths.Options{}); err == nil {
				return merged
			}
		}
		st.ExtractFailures++
		return ex
	}
	text := func(prompt string, ex Extraction) string {
		switch opt.Text {
		case TextRaw:
			return prompt
		case TextSummary:
			if ex.Summary != nil {
				return *ex.Summary
			}
		}
		return ex.NormalizedText
	}
	// embed is nil when the embedder fails, as a degraded check has no
	// vector. Only an embedder that never answers ends the run.
	var embedErr error
	embed := func(ctx context.Context, text string) []float32 {
		vs, err := emb.Embed(ctx, []string{text})
		if err == nil && len(vs) != 1 {
			err = fmt.Errorf("embedder returned %d vectors for 1 text", len(vs))
		}
		if err != nil {
			st.EmbedFailures++
			embedErr = err
			return nil
		}
		return vs[0]
	}
	// budget bounds the incoming side's model calls, as a check's are.
	budget := func(d time.Duration) (context.Context, context.CancelFunc) {
		if d <= 0 {
			return ctx, func() {}
		}
		return context.WithTimeout(ctx, d)
	}
	out := make([]scored, len(pairs))
	olds := make([]stored, len(pairs))
	ins := make([]Extraction, len(pairs))
	for i, p := range pairs {
		old := extract(ctx, p.Existing.Prompt)
		vo := embed(ctx, text(p.Existing.Prompt, old))
		start := time.Now()
		bctx, cancel := budget(opt.Budget)
		in := extract(bctx, p.Incoming.Prompt)
		vi := embed(bctx, text(p.Incoming.Prompt, in))
		cancel()
		var c *float64
		if vo != nil && vi != nil {
			// The coordinator rounds cosine before it classifies.
			v := round3(normalizedCosine(vo, vi))
			c = &v
		}
		out[i] = scored{pair: p, signals: signalsFor(in, c, old.TicketRef, old.TouchedAreas), vecs: [2][]float32{vo, vi}, latency: time.Since(start)}
		olds[i], ins[i] = stored{ex: old, vec: vo}, in
	}
	if len(pairs) > 0 && st.EmbedFailures == 2*len(pairs) {
		return nil, st, fmt.Errorf("embed: %w", embedErr)
	}
	for i := range out {
		out[i].rank = rankOf(out, i)
	}
	if opt.Judge == nil {
		return out, st, nil
	}
	// existing is what the judge reads of pair j's existing task.
	existing := func(j int) string {
		if opt.JudgeExisting == JudgeSeesStored {
			if olds[j].ex.Summary != nil {
				return *olds[j].ex.Summary
			}
			return olds[j].ex.NormalizedText
		}
		return pairs[j].Existing.Prompt
	}
	judge := func(ctx context.Context, i, j int, sig Signals) (Relation, bool) {
		if !judgeable(sig, opt.JudgeFloor) || opt.JudgeCeiling > 0 && *sig.Cosine >= opt.JudgeCeiling ||
			!judgeFits(pairs[i].Incoming.Prompt) || !judgeFits(existing(j)) {
			return RelationNone, true
		}
		st.Judged++
		start := time.Now()
		rel, err := opt.Judge.Compare(ctx, pairs[i].Incoming.Prompt, existing(j))
		if err == nil && rel == RelationSame {
			// The coordinator asks a same again with the texts swapped.
			st.Judged++
			rel, err = opt.Judge.Compare(ctx, existing(j), pairs[i].Incoming.Prompt)
		}
		out[i].latency += time.Since(start)
		if err != nil {
			st.JudgeFailures++
			return RelationNone, false
		}
		return rel, true
	}
	// step is the context for check i's judge calls: what is left of the
	// budget after its extraction and embedding.
	step := func(i int) (context.Context, context.CancelFunc) {
		if opt.Budget <= 0 {
			return ctx, func() {}
		}
		return context.WithTimeout(ctx, opt.Budget-out[i].latency)
	}
	if opt.JudgeTop <= 0 {
		for i := range out {
			sctx, cancel := step(i)
			out[i].rel, _ = judge(sctx, i, i, out[i].signals)
			cancel()
		}
		return out, st, nil
	}
	// One stored task per distinct existing prompt, as the store holds it.
	// A task without a vector is never a candidate by meaning.
	var store []int
	seen := map[string]bool{}
	for j, p := range pairs {
		if !seen[p.Existing.Prompt] {
			seen[p.Existing.Prompt] = true
			if olds[j].vec != nil {
				store = append(store, j)
			}
		}
	}
	for i := range out {
		if out[i].vecs[1] == nil {
			continue
		}
		sctx, cancel := step(i)
		near := slices.Clone(store)
		cos := make(map[int]float64, len(near))
		for _, j := range near {
			cos[j] = normalizedCosine(olds[j].vec, out[i].vecs[1])
		}
		slices.SortStableFunc(near, func(a, b int) int { return cmp.Compare(cos[b], cos[a]) })
		for _, j := range near[:min(opt.JudgeTop, len(near))] {
			own := pairs[j].Existing.Prompt == pairs[i].Existing.Prompt
			sig := out[i].signals
			if !own {
				c := round3(cos[j])
				sig = signalsFor(ins[i], &c, olds[j].ex.TicketRef, olds[j].ex.TouchedAreas)
			}
			rel, ok := judge(sctx, i, j, sig)
			if own {
				out[i].rel = rel
			} else {
				out[i].others = append(out[i].others, candidate{from: pairs[j].ID, signals: sig, status: pairs[j].Existing.Status, rel: rel})
			}
			if !ok {
				// The coordinator stops judging a check at its first failure.
				st.CheckFailures++
				break
			}
		}
		cancel()
	}
	return out, st, nil
}

// rankOf is 1 plus the number of other existing tasks closer to pair i's
// incoming task than its own.
func rankOf(ps []scored, i int) int {
	s := ps[i]
	if s.vecs[0] == nil || s.vecs[1] == nil {
		// Without both vectors a check cannot find its own task by meaning.
		return math.MaxInt
	}
	own := normalizedCosine(s.vecs[0], s.vecs[1])
	rank := 1
	for _, o := range ps {
		if o.pair.Existing.Prompt != s.pair.Existing.Prompt && normalizedCosine(o.vecs[0], s.vecs[1]) > own {
			rank++
		}
	}
	return rank
}

// normalizedCosine is cosine similarity as pgvector computes it, without
// assuming unit vectors.
func normalizedCosine(a, b []float32) float64 {
	if len(a) != len(b) {
		return 0
	}
	var dot, na, nb float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
		na += float64(a[i]) * float64(a[i])
		nb += float64(b[i]) * float64(b[i])
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / math.Sqrt(na*nb)
}

// class is what the coordinator answers for s under th.
func (s scored) class(th Thresholds) domain.IntentClass {
	c, _ := s.classFrom(th)
	return c
}

// classFrom is class and the pair whose existing task decided it.
func (s scored) classFrom(th Thresholds) (domain.IntentClass, string) {
	c, from := classifyFused(s.signals, s.pair.Existing.Status, s.rel, th), s.pair.ID
	for _, o := range s.others {
		if oc := classifyFused(o.signals, o.status, o.rel, th); oc.Rank() > c.Rank() {
			c, from = oc, o.from
		}
	}
	return c, from
}

// ClassStats are one class's results.
type ClassStats struct {
	Support   int     `json:"support"`
	Predicted int     `json:"predicted"`
	Correct   int     `json:"correct"`
	Precision float64 `json:"precision"`
	Recall    float64 `json:"recall"`
	F1        float64 `json:"f1"`
	// PrecisionCI and RecallCI are 95% Wilson intervals, which stay
	// honest for the small counts a class has here. [0, 1] when there is
	// nothing to count.
	PrecisionCI [2]float64 `json:"precision_ci"`
	RecallCI    [2]float64 `json:"recall_ci"`
}

// wilson is the 95% Wilson score interval for k successes in n trials.
func wilson(k, n int) [2]float64 {
	if n == 0 {
		return [2]float64{0, 1}
	}
	const z = 1.96
	p, fn := float64(k)/float64(n), float64(n)
	d := 1 + z*z/fn
	c := p + z*z/(2*fn)
	h := z * math.Sqrt(p*(1-p)/fn+z*z/(4*fn*fn))
	return [2]float64{round3(max(0, (c-h)/d)), round3(min(1, (c+h)/d))}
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
		got, from := s.classFrom(th)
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
			m := fmt.Sprintf("%s %s: want %s, got %s", s.pair.ID, s.pair.Kind, want, got)
			if from != s.pair.ID {
				m += " from " + from
			}
			r.Misses = append(r.Misses, m)
		}
	}
	var f1s float64
	for _, c := range domain.IntentClasses {
		st := r.Classes[c]
		st.Precision = ratio(st.Correct, st.Predicted)
		st.Recall = ratio(st.Correct, st.Support)
		st.PrecisionCI, st.RecallCI = wilson(st.Correct, st.Predicted), wilson(st.Correct, st.Support)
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
// threshold, then the higher area threshold, then the higher judge
// threshold, so the pick leans toward asking less often. JudgeCosine is
// swept only when some pair carries a judgement.
func Sweep(ps []scored, base Thresholds) Result {
	judges := []float64{base.JudgeCosine}
	if slices.ContainsFunc(ps, func(s scored) bool { return s.rel != RelationNone }) {
		judges = judges[:0]
		for j := 0.30; j <= 1.0+1e-9; j += 0.01 {
			judges = append(judges, round3(j))
		}
	}
	var best sweepPoint
	first := true
	for dup := 0.50; dup <= 0.99+1e-9; dup += 0.01 {
		for part := 0.30; part <= dup+1e-9; part += 0.01 {
			for area := 0.2; area <= 1.0+1e-9; area += 0.1 {
				for _, judge := range judges {
					th := base
					th.DuplicateCosine, th.PartialCosine, th.AreaJaccard = round3(dup), round3(min(part, dup)), round3(area)
					th.JudgeCosine = judge
					pt := measure(ps, th)
					if first || pt.better(best) {
						best, first = pt, false
					}
				}
			}
		}
	}
	return Evaluate(ps, best.th)
}

// sweepPoint is the part of a Result a sweep compares, computed without
// building the Result.
type sweepPoint struct {
	th      Thresholds
	macroF1 float64
	safe    bool
}

// measure scores th the way Evaluate does, with the same rounding.
func measure(ps []scored, th Thresholds) sweepPoint {
	n := len(domain.IntentClasses)
	var conf [4][4]int
	for _, s := range ps {
		conf[s.pair.Label.Rank()][s.class(th).Rank()]++
	}
	pt := sweepPoint{th: th, safe: true}
	var f1s float64
	for c := range n {
		support, predicted := 0, 0
		for o := range n {
			support += conf[c][o]
			predicted += conf[o][c]
		}
		p, r := ratio(conf[c][c], predicted), ratio(conf[c][c], support)
		if p+r > 0 {
			f1s += round3(2 * p * r / (p + r))
		}
		cl := domain.IntentClasses[c]
		if (cl == domain.ClassActiveDuplicate || cl == domain.ClassAlreadyDone) && predicted > 0 && p < MinDuplicatePrecision {
			pt.safe = false
		}
	}
	pt.macroF1 = round3(f1s / float64(n))
	return pt
}

func (a sweepPoint) better(b sweepPoint) bool {
	if a.safe != b.safe {
		return a.safe
	}
	return cmp.Or(
		cmp.Compare(a.macroF1, b.macroF1),
		cmp.Compare(a.th.DuplicateCosine, b.th.DuplicateCosine),
		cmp.Compare(a.th.PartialCosine, b.th.PartialCosine),
		cmp.Compare(a.th.AreaJaccard, b.th.AreaJaccard),
		cmp.Compare(a.th.JudgeCosine, b.th.JudgeCosine),
	) > 0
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

// Latency is the incoming side's model time per check. A run with a
// calibration cache times cache hits too, so latency is measured without
// one.
type Latency struct {
	Samples int     `json:"samples"`
	P50MS   float64 `json:"p50_ms"`
	P95MS   float64 `json:"p95_ms"`
	MaxMS   float64 `json:"max_ms"`
}

func latencyOf(ps []scored) Latency {
	ds := make([]float64, 0, len(ps))
	for _, s := range ps {
		ds = append(ds, float64(s.latency.Microseconds())/1000)
	}
	if len(ds) == 0 {
		return Latency{}
	}
	sort.Float64s(ds)
	at := func(q float64) float64 { return math.Round(ds[int(q*float64(len(ds)-1))]*10) / 10 }
	return Latency{Samples: len(ds), P50MS: at(0.5), P95MS: at(0.95), MaxMS: at(1)}
}

// Retrieval counts how often a duplicate's own existing task is among the
// closest stored tasks by cosine, with every pair's existing task as the
// store. The judge reads only the closest few candidates, so a duplicate
// ranked below them reaches it only through its ticket. Pairs that share a
// ticket are left out for that reason.
type Retrieval struct {
	Pairs int `json:"pairs"`
	Top1  int `json:"top1"`
	Top3  int `json:"top3"`
	Top5  int `json:"top5"`
}

func retrievalOf(ps []scored) Retrieval {
	var r Retrieval
	for _, s := range ps {
		if (s.pair.Label != domain.ClassActiveDuplicate && s.pair.Label != domain.ClassAlreadyDone) || s.signals.SameTicket {
			continue
		}
		r.Pairs++
		for k, n := range map[int]*int{1: &r.Top1, 3: &r.Top3, 5: &r.Top5} {
			if s.rank <= k {
				*n++
			}
		}
	}
	return r
}

// Report is the calibration output for one setup.
type Report struct {
	Embedder     string                `json:"embedder"`
	Extractor    string                `json:"extractor,omitempty"`
	Judge        string                `json:"judge,omitempty"`
	Text         string                `json:"text"`
	Pairs        int                   `json:"pairs"`
	Stats        ScoreStats            `json:"stats"`
	Defaults     Result                `json:"defaults"`
	Best         Result                `json:"best"`
	HeldOutF1    [2]float64            `json:"held_out_macro_f1"`
	CosineByKind map[string][3]float64 `json:"cosine_by_kind"`
	Latency      Latency               `json:"latency"`
	Retrieval    Retrieval             `json:"retrieval"`
	// HeldOut scores each separate set with the defaults and with the
	// thresholds Best fitted. Nothing is fitted on them.
	HeldOut []HeldOutReport `json:"held_out,omitempty"`
}

// HeldOutReport is how a setup does on pairs it was not fitted on. Stats,
// Latency, and Retrieval come from the pass under the defaults.
type HeldOutReport struct {
	Name      string     `json:"name"`
	Pairs     int        `json:"pairs"`
	Stats     ScoreStats `json:"stats"`
	Defaults  Result     `json:"defaults"`
	Fitted    Result     `json:"fitted"`
	Latency   Latency    `json:"latency"`
	Retrieval Retrieval  `json:"retrieval"`
}

// HeldOutSet is a named labeled set that is scored and never swept.
type HeldOutSet struct {
	Name  string
	Pairs []Pair
}

// CalibrateOptions extend ScoreOptions with held-out sets.
type CalibrateOptions struct {
	ScoreOptions
	// HeldOut are scored one after another with the same options and
	// never swept.
	HeldOut []HeldOutSet
}

// Calibrate scores the pairs with emb and reports the shipped defaults, the
// best thresholds on this set, and a two-fold held-out score.
func Calibrate(ctx context.Context, pairs []Pair, emb Embedder) (Report, error) {
	return CalibrateWith(ctx, pairs, emb, CalibrateOptions{})
}

// CalibrateWith is Calibrate with the scoring options and an optional
// held-out set.
func CalibrateWith(ctx context.Context, pairs []Pair, emb Embedder, opt CalibrateOptions) (Report, error) {
	ps, st, err := ScoreWith(ctx, pairs, emb, opt.ScoreOptions)
	if err != nil {
		return Report{}, err
	}
	def := DefaultsFor(emb.Model())
	rep := Report{
		Embedder:     emb.Model(),
		Text:         cmp.Or(opt.Text, TextNormalized),
		Pairs:        len(ps),
		Stats:        st,
		Defaults:     Evaluate(ps, def),
		Best:         Sweep(ps, def),
		HeldOutF1:    CrossValidate(ps, def),
		CosineByKind: map[string][3]float64{},
		Latency:      latencyOf(ps),
		Retrieval:    retrievalOf(ps),
	}
	if opt.Extractor != nil {
		rep.Extractor = opt.Extractor.Model()
	}
	if opt.Judge != nil {
		rep.Judge = opt.Judge.Model()
	}
	byKind := map[string][]float64{}
	for _, s := range ps {
		if s.signals.Cosine != nil {
			byKind[s.pair.Kind] = append(byKind[s.pair.Kind], *s.signals.Cosine)
		}
	}
	for k, cs := range byKind {
		sort.Float64s(cs)
		rep.CosineByKind[k] = [3]float64{round3(cs[0]), round3(cs[len(cs)/2]), round3(cs[len(cs)-1])}
	}
	// The judge reads only what a check under the scored thresholds would
	// ask it, so the held-out calls and latency are a check's.
	band := func(th Thresholds) ScoreOptions {
		o := opt.ScoreOptions
		o.JudgeFloor, o.JudgeCeiling = th.JudgeCosine, th.DuplicateCosine
		return o
	}
	for _, set := range opt.HeldOut {
		hs, hst, err := ScoreWith(ctx, set.Pairs, emb, band(def))
		if err != nil {
			return Report{}, fmt.Errorf("held-out %s: %w", set.Name, err)
		}
		fs, fit := hs, rep.Best.Thresholds
		if opt.Judge != nil && (fit.JudgeCosine != def.JudgeCosine || fit.DuplicateCosine != def.DuplicateCosine) {
			if fs, _, err = ScoreWith(ctx, set.Pairs, emb, band(fit)); err != nil {
				return Report{}, fmt.Errorf("held-out %s: %w", set.Name, err)
			}
		}
		rep.HeldOut = append(rep.HeldOut, HeldOutReport{
			Name: set.Name, Pairs: len(hs), Stats: hst, Latency: latencyOf(hs), Retrieval: retrievalOf(hs),
			Defaults: Evaluate(hs, def), Fitted: Evaluate(fs, fit),
		})
	}
	return rep, nil
}
