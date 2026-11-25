// SPDX-License-Identifier: Apache-2.0

package intents

import (
	"context"
	"os"
	"strings"
	"testing"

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
	// Paraphrases are a quarter of the set and hash-v1 catches none, so its
	// macro F1 sits near 0.6.
	if d.MacroF1 < 0.60 {
		t.Errorf("macro F1 %.3f fell below 0.60", d.MacroF1)
	}
	if rep.Best.MacroF1 > d.MacroF1+0.02 {
		t.Errorf("the sweep found %.3f at %+v, well above the defaults' %.3f; recalibrate", rep.Best.MacroF1, rep.Best.Thresholds, d.MacroF1)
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
