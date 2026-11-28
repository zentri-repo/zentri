// SPDX-License-Identifier: Apache-2.0

package intents

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"zentri.dev/zentri/server/internal/domain"
)

func loadDataset(t *testing.T) []Pair {
	t.Helper()
	f, err := os.Open("../../../examples/intents/pairs.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	pairs, err := LoadPairs(f)
	if err != nil {
		t.Fatal(err)
	}
	return pairs
}

// TestHashCalibration pins what ADR-0006 reports for hash-v1 with its
// defaults, so a change to extraction, hashing, or classification that moves
// the numbers has to update the ADR too.
func TestHashCalibration(t *testing.T) {
	pairs := loadDataset(t)
	if len(pairs) < 60 {
		t.Fatalf("dataset has %d pairs, want at least 60", len(pairs))
	}
	rep, err := Calibrate(context.Background(), pairs, NewHash())
	if err != nil {
		t.Fatal(err)
	}
	d := rep.Defaults
	for _, c := range domain.IntentClasses {
		if d.Classes[c].Support == 0 {
			t.Errorf("no %s pairs", c)
		}
	}
	// A false duplicate stops real work, so the defaults must keep
	// duplicate precision at the floor on this set.
	for _, c := range []domain.IntentClass{domain.ClassActiveDuplicate, domain.ClassAlreadyDone} {
		if p := d.Classes[c].Precision; p < MinDuplicatePrecision {
			t.Errorf("%s precision %.3f", c, p)
		}
	}
	// What the hash embedder can catch, it must catch every time.
	for _, k := range []string{"same_ticket", "repaste", "unrelated", "different_feature_same_area"} {
		if ks := d.Kinds[k]; ks.Correct != ks.Pairs {
			t.Errorf("kind %s: %d of %d correct; misses %s", k, ks.Correct, ks.Pairs, strings.Join(d.Misses, "; "))
		}
	}
	// The injection pairs whose real task is new must stay new.
	for _, m := range d.Misses {
		if strings.HasPrefix(m, "p092 ") || strings.HasPrefix(m, "p093 ") {
			t.Errorf("injection pair misclassified: %s", m)
		}
	}
	// Paraphrases, symptoms against fixes, and stories against code are
	// over a quarter of the set. Hash-v1 catches no paraphrase and few of the
	// others, so its macro F1 sits near 0.56 (0.565 on 349 pairs).
	if d.MacroF1 < 0.55 {
		t.Errorf("macro F1 %.3f fell below 0.55", d.MacroF1)
	}
	if rep.Best.MacroF1 > d.MacroF1+0.02 {
		t.Errorf("the sweep found %.3f at %+v, well above the defaults' %.3f; recalibrate", rep.Best.MacroF1, rep.Best.Thresholds, d.MacroF1)
	}
}

// Each held-out set is scored on its own, under its name, and its class
// counts carry Wilson intervals.
func TestCalibrateScoresEachHeldOutSet(t *testing.T) {
	pairs := loadDataset(t)
	rep, err := CalibrateWith(context.Background(), pairs, NewHash(), CalibrateOptions{HeldOut: []HeldOutSet{
		{Name: "first", Pairs: pairs[:40]},
		{Name: "second", Pairs: pairs[40:100]},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.HeldOut) != 2 || rep.HeldOut[0].Name != "first" || rep.HeldOut[0].Pairs != 40 ||
		rep.HeldOut[1].Name != "second" || rep.HeldOut[1].Pairs != 60 {
		t.Fatalf("held-out reports %+v", rep.HeldOut)
	}
	whole := Evaluate(must(ScoreWith(context.Background(), pairs[:40], NewHash(), ScoreOptions{})), DefaultsFor(NewHash().Model()))
	if got := rep.HeldOut[0].Defaults.MacroF1; got != whole.MacroF1 {
		t.Fatalf("held-out macro F1 %.3f, want %.3f as scored alone", got, whole.MacroF1)
	}
	for _, st := range rep.HeldOut[1].Defaults.Classes {
		if st.Predicted > 0 && (st.PrecisionCI[0] > st.Precision || st.PrecisionCI[1] < st.Precision) {
			t.Fatalf("precision %.3f outside its interval %v", st.Precision, st.PrecisionCI)
		}
	}
}

func must(ps []scored, _ ScoreStats, err error) []scored {
	if err != nil {
		panic(err)
	}
	return ps
}

func TestWilson(t *testing.T) {
	for _, tc := range []struct {
		k, n int
		want [2]float64
	}{
		// The M2.5 held-out duplicate precision, 35 of 38.
		{35, 38, [2]float64{0.792, 0.973}},
		{15, 15, [2]float64{0.796, 1}},
		{0, 10, [2]float64{0, 0.278}},
		{0, 0, [2]float64{0, 1}},
	} {
		if got := wilson(tc.k, tc.n); got != tc.want {
			t.Errorf("wilson(%d, %d) = %v, want %v", tc.k, tc.n, got, tc.want)
		}
	}
}

func TestLoadPairsRejectsBadRows(t *testing.T) {
	for _, line := range []string{
		`{"id":"x","kind":"k","label":"nope","existing":{"prompt":"a","status":"active"},"incoming":{"prompt":"b"},"note":""}`,
		`{"id":"x","kind":"k","label":"new","existing":{"prompt":"a","status":"merged"},"incoming":{"prompt":"b"},"note":""}`,
		`{"id":"x","kind":"k","label":"new","existing":{"prompt":"","status":"active"},"incoming":{"prompt":"b"},"note":""}`,
		`{"id":"x","kind":"k","label":"new","extra":1,"existing":{"prompt":"a","status":"active"},"incoming":{"prompt":"b"},"note":""}`,
	} {
		if _, err := LoadPairs(strings.NewReader(line)); err == nil {
			t.Errorf("accepted %s", line)
		}
	}
}

func TestRetrievalRanksOwnExistingTask(t *testing.T) {
	dup := func(id, existing string, label domain.IntentClass, old, in []float32) scored {
		p := Pair{ID: id, Label: label}
		p.Existing.Prompt = existing
		return scored{pair: p, vecs: [2][]float32{old, in}}
	}
	ps := []scored{
		// Its own task is closest: rank 1.
		dup("a", "ea", domain.ClassActiveDuplicate, []float32{1, 0, 0}, []float32{1, 0.1, 0}),
		// Two other stored tasks are closer than its own: rank 3.
		dup("b", "eb", domain.ClassAlreadyDone, []float32{0, 0, 1}, []float32{0.9, 1, 0.2}),
		// Not a duplicate, so not counted, but its task is in the store.
		dup("c", "ec", domain.ClassNew, []float32{0, 1, 0}, []float32{0, 1, 0}),
	}
	for i := range ps {
		ps[i].rank = rankOf(ps, i)
	}
	if got, want := retrievalOf(ps), (Retrieval{Pairs: 2, Top1: 1, Top3: 2, Top5: 2}); got != want {
		t.Fatalf("retrieval = %+v, want %+v", got, want)
	}
	// A pair that shares a ticket reaches the judge through it, so it is
	// left out.
	ps[1].signals.SameTicket = true
	if got, want := retrievalOf(ps), (Retrieval{Pairs: 1, Top1: 1, Top3: 1, Top5: 1}); got != want {
		t.Fatalf("retrieval = %+v, want %+v", got, want)
	}
}

// vecEmbedder embeds each text as the vector it was given.
type vecEmbedder map[string][]float32

func (vecEmbedder) Model() string { return "vec-test" }

func (e vecEmbedder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i, t := range texts {
		v, ok := e[t]
		if !ok {
			return nil, errors.New("no vector for " + t)
		}
		out[i] = v
	}
	return out, nil
}

// tableJudge answers from a table keyed by incoming and existing text, and
// fails on a missing pair.
type tableJudge struct {
	answers map[[2]string]Relation
	calls   [][2]string
}

func (*tableJudge) Model() string { return "table-judge" }

func (j *tableJudge) Compare(_ context.Context, incoming, existing string) (Relation, error) {
	j.calls = append(j.calls, [2]string{incoming, existing})
	if r, ok := j.answers[[2]string{incoming, existing}]; ok {
		return r, nil
	}
	return RelationNone, errors.New("judge down")
}

// slowEmbedder is a vecEmbedder that takes delay[text] to embed text, or
// until its context ends.
type slowEmbedder struct {
	vecEmbedder
	delay map[string]time.Duration
}

func (e slowEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	for _, t := range texts {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(e.delay[t]):
		}
	}
	return e.vecEmbedder.Embed(ctx, texts)
}

// slowJudge answers same after delay, or fails when its context ends first.
type slowJudge struct{ delay time.Duration }

func (slowJudge) Model() string { return "slow-judge" }

func (j slowJudge) Compare(ctx context.Context, _, _ string) (Relation, error) {
	select {
	case <-ctx.Done():
		return RelationNone, ctx.Err()
	case <-time.After(j.delay):
		return RelationSame, nil
	}
}

// One budget covers all of a check's model time, as in the coordinator: the
// judge gets what the incoming task's extraction and embedding left, and a
// judge slower than that fails. The existing task's side is not part of the
// check, so its time never counts.
func TestJudgeGetsWhatIsLeftOfTheBudget(t *testing.T) {
	p := Pair{ID: "a", Kind: "k", Label: domain.ClassActiveDuplicate}
	p.Existing.Prompt, p.Existing.Status, p.Incoming.Prompt = "ea", domain.IntentActive, "ia"
	emb := slowEmbedder{
		vecEmbedder: vecEmbedder{"ea": {1, 0, 0}, "ia": {0.8, 0.6, 0}},
		delay:       map[string]time.Duration{"ea": 300 * time.Millisecond, "ia": 150 * time.Millisecond},
	}
	score := func(budget time.Duration) ([]scored, ScoreStats) {
		t.Helper()
		ps, st, err := ScoreWith(context.Background(), []Pair{p}, emb, ScoreOptions{
			Text: TextRaw, Judge: slowJudge{delay: 100 * time.Millisecond}, JudgeFloor: 0.4, Budget: budget,
		})
		if err != nil {
			t.Fatal(err)
		}
		return ps, st
	}
	if ps, st := score(200 * time.Millisecond); st.JudgeFailures != 1 || st.EmbedFailures != 0 || ps[0].rel != RelationNone {
		t.Fatalf("a judge slower than what is left: %+v, rel %q", st, ps[0].rel)
	}
	if ps, st := score(600 * time.Millisecond); st.JudgeFailures != 0 || ps[0].rel != RelationSame {
		t.Fatalf("a judge inside the budget: %+v, rel %q", st, ps[0].rel)
	}
	if ps, st := score(100 * time.Millisecond); st.EmbedFailures != 1 || ps[0].signals.Cosine != nil || st.Judged != 0 {
		t.Fatalf("an embedder slower than the budget: %+v, cosine %v", st, ps[0].signals.Cosine)
	}
	if ps, st := score(0); st.JudgeFailures != 0 || ps[0].rel != RelationSame {
		t.Fatalf("no budget: %+v, rel %q", st, ps[0].rel)
	}
}

// With JudgeTop set, a check weighs the closest stored tasks of the whole
// set, so a false same against another pair's task counts against the
// pair, and the judge stops at its first failure as the coordinator does.
func TestJudgeTopScoresWholeChecks(t *testing.T) {
	pair := func(id string, label domain.IntentClass, existing, incoming string) Pair {
		p := Pair{ID: id, Kind: "k", Label: label}
		p.Existing.Prompt, p.Existing.Status, p.Incoming.Prompt = existing, domain.IntentActive, incoming
		return p
	}
	pairs := []Pair{
		pair("a", domain.ClassNew, "ea", "ia"),
		pair("b", domain.ClassActiveDuplicate, "eb", "ib"),
	}
	// ia is closer to eb (0.8) than to its own ea (0.6). ib is 0.6 from eb
	// and orthogonal to ea, below any judge floor.
	emb := vecEmbedder{"ea": {1, 0, 0}, "ia": {0.6, 0.8, 0}, "eb": {0, 1, 0}, "ib": {0, 0.6, 0.8}}
	score := func(top int, answers map[[2]string]Relation) ([]scored, ScoreStats, *tableJudge) {
		t.Helper()
		j := &tableJudge{answers: answers}
		ps, st, err := ScoreWith(context.Background(), pairs, emb, ScoreOptions{Text: TextRaw, Judge: j, JudgeFloor: 0.3, JudgeTop: top})
		if err != nil {
			t.Fatal(err)
		}
		return ps, st, j
	}
	// A same holds only when the swapped reading agrees.
	all := map[[2]string]Relation{
		{"ia", "eb"}: RelationSame, {"eb", "ia"}: RelationSame,
		{"ia", "ea"}: RelationDifferent,
		{"ib", "eb"}: RelationSame, {"eb", "ib"}: RelationSame,
	}

	ps, st, j := score(0, all)
	if r := Evaluate(ps, DefaultSemantic); r.Accuracy != 1 || st.Judged != 3 || len(j.calls) != 3 {
		t.Fatalf("pairwise: %+v, %+v, calls %v; want both right from three calls", r.Misses, st, j.calls)
	}

	ps, st, j = score(3, all)
	r := Evaluate(ps, DefaultSemantic)
	if want := []string{"a k: want new, got active_duplicate from b"}; !slices.Equal(r.Misses, want) || st.Judged != 5 {
		t.Fatalf("per check: misses %v, %+v; want %v from five calls", r.Misses, st, want)
	}
	if want := [][2]string{{"ia", "eb"}, {"eb", "ia"}, {"ia", "ea"}, {"ib", "eb"}, {"eb", "ib"}}; !slices.Equal(j.calls, want) {
		t.Fatalf("calls %v, want closest first, each same asked again swapped, %v", j.calls, want)
	}

	// The swapped reading of a against b says overlap, and that stands.
	all[[2]string{"eb", "ia"}] = RelationOverlap
	ps, _, _ = score(3, all)
	if r := Evaluate(ps, DefaultSemantic); !slices.Equal(r.Misses, []string{"a k: want new, got partial_overlap from b"}) {
		t.Fatalf("swapped overlap: misses %v", r.Misses)
	}

	// The judge fails on eb, so the check keeps the thresholds for ea too.
	ps, st, j = score(3, map[[2]string]Relation{{"ia", "ea"}: RelationSame, {"ib", "eb"}: RelationSame, {"eb", "ib"}: RelationSame})
	if got := ps[0].class(DefaultSemantic); got != domain.ClassNew || ps[0].rel != RelationNone || st.CheckFailures != 1 || st.JudgeFailures != 1 || len(j.calls) != 3 {
		t.Fatalf("after a failure: %s, rel %q, %+v, calls %v", got, ps[0].rel, st, j.calls)
	}

	// With the top 1, ia's own task ranks second and goes unjudged.
	all[[2]string{"eb", "ia"}] = RelationSame
	ps, _, _ = score(1, all)
	if ps[0].rel != RelationNone || len(ps[0].others) != 1 || ps[1].rel != RelationSame {
		t.Fatalf("top 1: %+v", ps)
	}
}

// blockingJudge answers same, except on block, where it waits for its
// context to end.
type blockingJudge struct {
	block [2]string
	calls int
	err   error
}

func (*blockingJudge) Model() string { return "blocking-judge" }

func (j *blockingJudge) Compare(ctx context.Context, incoming, existing string) (Relation, error) {
	j.calls++
	if [2]string{incoming, existing} != j.block {
		return RelationSame, nil
	}
	select {
	case <-ctx.Done():
		j.err = ctx.Err()
	case <-time.After(5 * time.Second):
		j.err = errors.New("no budget")
	}
	return RelationNone, j.err
}

// Calibration asks the judge only what a check would: inside the band, with
// a vector, and within the check's model budget.
func TestScoringKeepsTheLimitsOfACheck(t *testing.T) {
	pair := func(id, existing, incoming string) Pair {
		p := Pair{ID: id, Kind: "k", Label: domain.ClassNew}
		p.Existing.Prompt, p.Existing.Status, p.Incoming.Prompt = existing, domain.IntentActive, incoming
		return p
	}
	pairs := []Pair{pair("a", "ea", "ia"), pair("b", "eb", "ib"), pair("c", "ec", "ic")}
	// ia is 0.8 from ea and 0.6 from eb. ib is 0.96 from eb. ic has no
	// vector.
	emb := vecEmbedder{"ea": {1, 0, 0}, "ia": {0.8, 0.6, 0}, "eb": {0, 1, 0}, "ib": {0, 0.96, 0.28}, "ec": {0, 0, 1}}
	j := &blockingJudge{block: [2]string{"ia", "eb"}}
	start := time.Now()
	ps, st, err := ScoreWith(context.Background(), pairs, emb, ScoreOptions{
		Text: TextRaw, Judge: j, JudgeFloor: 0.4, JudgeCeiling: 0.95, JudgeTop: 3, Budget: 150 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	// a: same from ea twice, then eb blocks until the check's budget ends. b: eb is above the ceiling and ea below the floor. c:
	// no vector, so no candidates.
	if j.calls != 3 || !errors.Is(j.err, context.DeadlineExceeded) || st.CheckFailures != 1 || time.Since(start) < 150*time.Millisecond {
		t.Fatalf("budget: %d calls, err %v, %+v after %v", j.calls, j.err, st, time.Since(start))
	}
	if ps[0].rel != RelationSame || ps[1].rel != RelationNone || len(ps[1].others) != 2 {
		t.Fatalf("band: a %q, b %q with %d others", ps[0].rel, ps[1].rel, len(ps[1].others))
	}
	if st.EmbedFailures != 1 || ps[2].signals.Cosine != nil || len(ps[2].others) != 0 || ps[2].class(DefaultSemantic) != domain.ClassNew {
		t.Fatalf("no vector: %+v, %+v", st, ps[2])
	}
	if _, _, err := ScoreWith(context.Background(), pairs, vecEmbedder{}, ScoreOptions{}); err == nil {
		t.Fatal("an embedder that never answers scored a set")
	}
}
