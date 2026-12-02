// SPDX-License-Identifier: Apache-2.0

package overlap

import (
	"context"
	"errors"
	"math"
	"os"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/google/uuid"

	"zentri.dev/zentri/pkg/symbols"
	"zentri.dev/zentri/server/internal/domain"
)

// named is an embedder known only by its model name.
type named string

func (n named) Model() string { return string(n) }

func (named) Embed(context.Context, []string) ([][]float32, error) {
	return nil, errors.New("not called")
}

func lexicalCosine(t *testing.T, nameA, docA, nameB, docB string) float64 {
	t.Helper()
	sc := NewDocScorer(nil)
	a, b := sc.Text(nameA, docA), sc.Text(nameB, docB)
	if a == "" || b == "" {
		t.Fatalf("no doc text: %q, %q", a, b)
	}
	vs, err := sc.Embedder.Embed(context.Background(), []string{a, b})
	if err != nil {
		t.Fatal(err)
	}
	return Cosine(vs[0], vs[1])
}

func TestDocText(t *testing.T) {
	lexical, semantic := NewDocScorer(nil), DocScorer{Embedder: named("ollama/embeddinggemma:300m")}
	for _, tc := range []struct {
		name, symbol, doc, lexical, semantic string
	}{
		{"drops the leading name", "ParseInvoice", "ParseInvoice parses an invoice file.",
			"parses invoice file", "parses an invoice file."},
		{"drops a method's bare name", "CurrencyConverter.Convert", "Convert turns an amount into another currency.",
			"turns amount another currency", "turns an amount into another currency."},
		{"keeps a name that is not the symbol's", "Load", "Reads config from disk.",
			"reads config disk", "Reads config from disk."},
		{"too few content words", "Get", "Get returns the value.", "", ""},
		{"empty", "Get", "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := lexical.Text(tc.symbol, tc.doc); got != tc.lexical {
				t.Errorf("lexical text = %q, want %q", got, tc.lexical)
			}
			if got := semantic.Text(tc.symbol, tc.doc); got != tc.semantic {
				t.Errorf("semantic text = %q, want %q", got, tc.semantic)
			}
		})
	}
}

// Doc text comes from the agents' code, so no scorer reads more than
// MaxDocTextBytes of it, and a cut never splits a rune.
func TestDocTextIsCapped(t *testing.T) {
	doc := strings.Repeat("überprüfung ", 60)
	for _, sc := range []DocScorer{NewDocScorer(nil), {Embedder: named("ollama/embeddinggemma:300m")}} {
		got := sc.Text("Check", doc)
		if len(got) > MaxDocTextBytes || len(got) < MaxDocTextBytes-20 || !utf8.ValidString(got) {
			t.Errorf("%s: %d bytes, valid %v", sc.Model(), len(got), utf8.ValidString(got))
		}
	}
	long := strings.Repeat("é", MaxDocTextBytes)
	if got := capBytes(long, MaxDocTextBytes-1); len(got) > MaxDocTextBytes-1 || !utf8.ValidString(got) {
		t.Errorf("capBytes split a rune: %d bytes", len(got))
	}
}

// Only an embedder with a calibrated doc threshold reads doc text. Any
// other one, the offline hash default and an unmeasured semantic model
// among them, gets the lexical scorer, so doc text stays in the process.
func TestNewDocScorer(t *testing.T) {
	for _, tc := range []struct {
		emb       Embedder
		lexical   bool
		threshold float64
	}{
		{nil, true, DocCosineLexical},
		{named("hash-v2-d768"), true, DocCosineLexical},
		{named("openai/text-embedding-3-small@768"), true, DocCosineLexical},
		{named("ollama/embeddinggemma:300m"), false, SemanticDocCosine["ollama/embeddinggemma:300m"]},
		{named("ollama/nomic-embed-text"), false, SemanticDocCosine["ollama/nomic-embed-text:v1.5"]},
	} {
		sc := NewDocScorer(tc.emb)
		if sc.Lexical != tc.lexical || sc.Threshold != tc.threshold {
			t.Errorf("NewDocScorer(%v) = lexical %v at %v, want %v at %v", tc.emb, sc.Lexical, sc.Threshold, tc.lexical, tc.threshold)
		}
		if tc.lexical && sc.Model() != LexicalModel {
			t.Errorf("NewDocScorer(%v) stores vectors as %q", tc.emb, sc.Model())
		}
	}
	for model, th := range SemanticDocCosine {
		if th <= 0 || th >= 1 || !strings.HasPrefix(model, "ollama/") {
			t.Errorf("SemanticDocCosine[%q] = %v", model, th)
		}
	}
}

func TestCalibrationScorer(t *testing.T) {
	if sc := CalibrationScorer(nil); !sc.Lexical || sc.Threshold != DocCosineLexical {
		t.Errorf("nil: %+v", sc)
	}
	if sc := CalibrationScorer(named("hash-v2-d768")); !sc.Lexical {
		t.Errorf("hash: %+v", sc)
	}
	// An unmeasured model is calibrated as itself, with nothing shipped.
	if sc := CalibrationScorer(named("openai/text-embedding-3-small@768")); sc.Lexical || sc.Threshold != 0 {
		t.Errorf("openai: %+v", sc)
	}
}

func TestLexicalScoresSharedWords(t *testing.T) {
	near := lexicalCosine(t,
		"parseCSV", "parseCSV splits comma-separated text into rows of fields.",
		"readCommaSeparated", "readCommaSeparated reads comma-separated values and splits them into rows of fields.")
	if near < DocCosineLexical {
		t.Errorf("parseCSV and readCommaSeparated: cosine %.3f, want at least %v", near, DocCosineLexical)
	}
	far := lexicalCosine(t,
		"parseCSV", "parseCSV splits comma-separated text into rows of fields.",
		"formatDate", "formatDate formats a date as an ISO 8601 string.")
	if far >= DocCosineLexical {
		t.Errorf("parseCSV and formatDate: cosine %.3f, want under %v", far, DocCosineLexical)
	}

	vs, err := Lexical{}.Embed(context.Background(), []string{"rows fields", "rows fields", ""})
	if err != nil {
		t.Fatal(err)
	}
	for i, v := range vs {
		var n float64
		for _, x := range v {
			n += float64(x) * float64(x)
		}
		if len(v) != LexicalDimensions || math.Abs(n-1) > 1e-5 {
			t.Errorf("vector %d: %d dimensions, squared norm %v", i, len(v), n)
		}
	}
	if c := Cosine(vs[0], vs[1]); math.Abs(c-1) > 1e-6 {
		t.Errorf("the same text twice: cosine %v", c)
	}
}

func TestCosine(t *testing.T) {
	for _, tc := range []struct {
		a, b []float32
		want float64
	}{
		{[]float32{1, 0}, []float32{1, 0}, 1},
		{[]float32{1, 0}, []float32{0, 2}, 0},
		{[]float32{1, 1}, []float32{-1, -1}, -1},
		{[]float32{1, 0}, []float32{1, 0, 0}, 0},
		{[]float32{0, 0}, []float32{1, 0}, 0},
	} {
		if got := Cosine(tc.a, tc.b); math.Abs(got-tc.want) > 1e-9 {
			t.Errorf("Cosine(%v, %v) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestClassifyDoc(t *testing.T) {
	parse := sym(symbols.Func, "parseCSV", "a.go")
	read := sym(symbols.Func, "readCommaSeparated", "b.go")
	at, under := 0.8, 0.799
	for _, tc := range []struct {
		name   string
		theirs Symbol
		sim    float64
		doc    *float64
		want   Match
	}{
		{"doc at the threshold", read, 0.1, &at, Near},
		{"doc just under it", read, 0.1, &under, NoMatch},
		{"no doc text", read, 0.1, nil, NoMatch},
		{"other kind", sym(symbols.Type, "readCommaSeparated", "b.go"), 0.1, &at, NoMatch},
		{"names already match", sym(symbols.Func, "parse_csv", "b.go"), 1, &under, Exact},
		{"near by name without a doc", sym(symbols.Func, "parseCSVs", "b.go"), NearDuplicateSimilarity, nil, Near},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ClassifyDoc(parse, tc.theirs, tc.sim, tc.doc, 0.8); got != tc.want {
				t.Fatalf("ClassifyDoc = %v, want %v", got, tc.want)
			}
		})
	}
}

// The name edge and the doc edge can both return one pair. It is listed
// once, with its doc score.
func TestSnapshotListsADocMatchOnce(t *testing.T) {
	ben := Party{SessionID: uuid.New(), UserHandle: "ben"}
	mine := []Symbol{sym(symbols.Func, "parseCSV", "a.go"), sym(symbols.Func, "ParseInvoice", "a.go")}
	doc, low := 0.912345, 0.3
	cands := []Candidate{
		{Mine: 0, Party: ben, Source: SourceSnapshot, Symbol: sym(symbols.Func, "readCommaSeparated", "b.go"), Similarity: 0.05, DocSimilarity: &doc},
		{Mine: 1, Party: ben, Source: SourceSnapshot, Symbol: sym(symbols.Func, "ParseInvoices", "b.go"), Similarity: 0.81},
		{Mine: 1, Party: ben, Source: SourceSnapshot, Symbol: sym(symbols.Func, "ParseInvoices", "b.go"), Similarity: 0.81, DocSimilarity: &doc},
		{Mine: 0, Party: ben, Source: SourceSnapshot, Symbol: sym(symbols.Func, "formatDate", "b.go"), Similarity: 0.1, DocSimilarity: &low},
	}
	got := Snapshot(mine, cands, 0.8)
	if len(got) != 2 {
		t.Fatalf("got %d overlaps, want 2: %+v", len(got), got)
	}
	for _, o := range got {
		if o.Kind != domain.NoticeSymbolNearDuplicate || o.DocSimilarity == nil || *o.DocSimilarity != 0.912 {
			t.Errorf("%s: %+v, want a near duplicate with doc similarity 0.912", o.Other.Name, o)
		}
	}
	if got[0].Other.Name != "ParseInvoices" || got[0].Similarity != 0.81 || got[1].Similarity != 0.05 {
		t.Errorf("overlaps = %+v", got)
	}
}

func docScoredPair(label string, nameMatch bool, doc float64) DocScored {
	return DocScored{DocPair: DocPair{Label: label}, NameMatch: nameMatch, DocSimilarity: &doc}
}

// The unlabeled pairs hold the pick up: a threshold that flags more than
// MaxBackgroundRate of them is not chosen, whatever its F0.5. Held-out sets
// never move it.
func TestCalibrateDocsCapsTheBackgroundRate(t *testing.T) {
	tuning := DocSet{Name: "docs", Pairs: []DocScored{
		docScoredPair(LabelNearDuplicate, false, 0.6),
		docScoredPair(LabelNearDuplicate, false, 0.9),
		docScoredPair(LabelDistinct, false, 0.3),
	}}
	free := CalibrateDocs(NewDocScorer(nil), tuning, nil)
	if free.Threshold != 0.6 {
		t.Fatalf("with no unlabeled pairs the pick is %v, want 0.6", free.Threshold)
	}
	// 2 of 1,000 unlabeled pairs sit at 0.7, so 0.6 flags 0.2% of them.
	// Background is in ascending order, as ScoreDocs leaves it.
	for i := range 1000 {
		c := 0.1
		if i >= 998 {
			c = 0.7
		}
		tuning.Background = append(tuning.Background, c)
	}
	held := DocSet{Name: "heldout", Pairs: []DocScored{docScoredPair(LabelDistinct, false, 0.95)}}
	capped := CalibrateDocs(NewDocScorer(nil), tuning, []DocSet{held})
	// 0.71 to 0.90 tie on F0.5, and a tie goes to the quieter threshold.
	if capped.Threshold != 0.9 {
		t.Fatalf("pick = %v, want 0.9", capped.Threshold)
	}
	if c := capped.Tuning.Chosen; c.Background != 0 || c.TP != 1 || c.FN != 1 {
		t.Errorf("chosen = %+v", c)
	}
	if h := capped.HeldOut[0]; h.Chosen.FP != 1 || len(h.Misses) != 1 {
		t.Errorf("held out = %+v", h)
	}
	if capped.Shipped != DocCosineLexical || capped.Tuning.Shipped == nil {
		t.Errorf("shipped = %v, %+v", capped.Shipped, capped.Tuning.Shipped)
	}
}

// The frozen doc sets load and are balanced, and every doc is one line of
// at most symbols.MaxDoc characters, as the indexer sends it.
func TestLabeledDocSetsLoad(t *testing.T) {
	for path, want := range map[string]int{
		"../../../examples/symbols/docs/pairs.jsonl":         140,
		"../../../examples/symbols/docs/heldout/pairs.jsonl": 120,
	} {
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		ps, err := LoadDocPairs(f)
		_ = f.Close()
		if err != nil || len(ps) != want {
			t.Fatalf("%s: %d pairs, %v", path, len(ps), err)
		}
		near := 0
		for _, p := range ps {
			if p.Label == LabelNearDuplicate {
				near++
			}
			for _, d := range []string{p.DocA, p.DocB} {
				if utf8.RuneCountInString(d) > symbols.MaxDoc || symbols.OneLine(d, symbols.MaxDoc) != d {
					t.Errorf("%s: %s has a doc the indexer would not send", path, p.ID)
				}
			}
		}
		if near*2 != want {
			t.Errorf("%s: %d of %d are near_duplicate", path, near, want)
		}
	}
}
