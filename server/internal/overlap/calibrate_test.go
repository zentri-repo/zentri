// SPDX-License-Identifier: Apache-2.0

package overlap

import (
	"context"
	"math"
	"os"
	"strings"
	"testing"

	"zentri.dev/zentri/pkg/symbols"
)

func TestWilson(t *testing.T) {
	for _, tc := range []struct {
		k, n      int
		low, high float64
	}{
		{0, 0, 0, 1},
		{0, 10, 0, 0.2775},
		{10, 10, 0.7225, 1},
		{5, 10, 0.2366, 0.7634},
		{78, 112, 0.6058, 0.7743},
	} {
		got := Wilson(tc.k, tc.n)
		if math.Abs(got.Low-tc.low) > 5e-4 || math.Abs(got.High-tc.high) > 5e-4 || got.N != tc.n {
			t.Errorf("Wilson(%d, %d) = %+v, want [%.4f, %.4f]", tc.k, tc.n, got, tc.low, tc.high)
		}
	}
}

func scored(label string, exact bool, sim float64) Scored {
	return Scored{Pair: Pair{Label: label}, Exact: exact, Similarity: sim}
}

// A pair is flagged the way Classify matches: exact after Normalize, or at
// or above the threshold.
func TestAtFlagsAsClassifyMatches(t *testing.T) {
	pairs := []Scored{
		scored(LabelNearDuplicate, false, 0.7), // TP
		scored(LabelNearDuplicate, true, 0.1),  // TP: exact
		scored(LabelNearDuplicate, false, 0.5), // FN
		scored(LabelDistinct, false, 0.6),      // FP: at the threshold
		scored(LabelDistinct, false, 0.2),      // TN
	}
	p := At(pairs, 0.6)
	if p.TP != 2 || p.FP != 1 || p.FN != 1 || p.TN != 1 {
		t.Fatalf("At = %+v", p)
	}
	if want := 1.25 * (2.0 / 3) * (2.0 / 3) / (0.25*(2.0/3) + 2.0/3); math.Abs(p.F05-want) > 1e-12 {
		t.Fatalf("F0.5 = %v, want %v", p.F05, want)
	}
	mine := Symbol{Kind: symbols.Func, Normalized: "a"}
	if Classify(mine, Symbol{Kind: symbols.Func, Normalized: "b"}, NearDuplicateSimilarity) != Near {
		t.Fatal("Classify does not match at NearDuplicateSimilarity, which At counts as flagged")
	}
}

func TestBestPrefersTheQuieterThresholdOnATie(t *testing.T) {
	pts := []Point{{Threshold: 0.5, F05: 0.7}, {Threshold: 0.6, F05: 0.8}, {Threshold: 0.7, F05: 0.8}, {Threshold: 0.8, F05: 0.6}}
	if b := Best(pts); b.Threshold != 0.7 {
		t.Fatalf("Best = %v, want 0.7", b.Threshold)
	}
}

func TestSweepCoversTheRange(t *testing.T) {
	pts := Sweep(nil, SweepLow, SweepHigh, SweepStep)
	if len(pts) != 66 || pts[0].Threshold != 0.3 || pts[len(pts)-1].Threshold != 0.95 {
		t.Fatalf("Sweep: %d points from %v to %v", len(pts), pts[0].Threshold, pts[len(pts)-1].Threshold)
	}
}

// The held-out set never moves the pick.
func TestCalibratePicksOnTuningOnly(t *testing.T) {
	tuning := Set{Name: "tuning", Pairs: []Scored{
		scored(LabelNearDuplicate, false, 0.9), scored(LabelDistinct, false, 0.4),
	}}
	a := Calibrate(tuning, nil)
	b := Calibrate(tuning, []Set{{Name: "heldout", Pairs: []Scored{
		scored(LabelNearDuplicate, false, 0.35), scored(LabelDistinct, false, 0.92),
	}}})
	if a.Threshold != b.Threshold || a.Threshold != 0.9 {
		t.Fatalf("thresholds %v and %v, want 0.9 both", a.Threshold, b.Threshold)
	}
	if h := b.HeldOut[0]; h.Chosen.TP != 0 || h.Chosen.FP != 1 || len(h.Misses) != 2 {
		t.Fatalf("held out = %+v", h)
	}
}

func TestLoadPairsRejectsTypos(t *testing.T) {
	good := `{"id":"x1","kind":"func","category":"abbrev","label":"near_duplicate","a":"LoadConfig","b":"LoadCfg","note":""}`
	if ps, err := LoadPairs(strings.NewReader(good + "\n\n")); err != nil || len(ps) != 1 {
		t.Fatalf("LoadPairs = %v, %v", ps, err)
	}
	for _, bad := range []string{
		strings.Replace(good, `"note"`, `"notes"`, 1),
		strings.Replace(good, `"func"`, `"function"`, 1),
		strings.Replace(good, `near_duplicate`, `near-duplicate`, 1),
		strings.Replace(good, `"LoadCfg"`, `""`, 1),
	} {
		if _, err := LoadPairs(strings.NewReader(bad)); err == nil {
			t.Errorf("LoadPairs accepted %s", bad)
		}
	}
}

// The frozen sets load, are balanced, and hold no pair that is the same
// name after Normalize, which would be overlap_symbol and not a test of the
// threshold.
func TestLabeledSetsLoad(t *testing.T) {
	for path, want := range map[string]int{
		"../../../examples/symbols/pairs.jsonl":         240,
		"../../../examples/symbols/heldout/pairs.jsonl": 200,
	} {
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		ps, err := LoadPairs(f)
		_ = f.Close()
		if err != nil || len(ps) != want {
			t.Fatalf("%s: %d pairs, %v", path, len(ps), err)
		}
		near := 0
		for _, p := range ps {
			if p.Label == LabelNearDuplicate {
				near++
			}
		}
		if near*2 != want {
			t.Errorf("%s: %d of %d are near_duplicate", path, near, want)
		}
		sc, err := Score(context.Background(), ps, func(context.Context, string, string) (float64, error) { return 0, nil })
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range sc {
			if s.Exact {
				t.Errorf("%s: %s is the same name after Normalize: %q", path, s.ID, s.NormalizedA)
			}
		}
	}
}
