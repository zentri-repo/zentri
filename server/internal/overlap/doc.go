// SPDX-License-Identifier: Apache-2.0

package overlap

import (
	"context"
	"hash/fnv"
	"math"
	"strings"
	"unicode/utf8"

	"zentri.dev/zentri/pkg/symbols"
)

// Doc text is the second signal for symbol_near_duplicate (ADR-0017). Two
// symbols of one kind whose names differ count as near duplicates when the
// doc comments the indexer kept for them are close enough, whatever their
// names look like. Doc text comes from the agents' code, so it is capped
// before it reaches any scorer, it goes only to the embedder the coordinator
// already uses, and no log line carries it.

// Limits on doc matching.
const (
	// MaxDocTextBytes bounds the doc text of one symbol that a scorer sees.
	MaxDocTextBytes = 300
	// MinDocWords is the fewest content words, not counting stop words, a
	// doc text needs to take part. A shorter doc says too little to tell two
	// symbols apart.
	MinDocWords = 3
)

// DocCosineLexical is the threshold on the cosine of two doc texts for
// LexicalModel, the scorer used unless the coordinator's embedder has a
// threshold in SemanticDocCosine. It was picked with `zentri-server overlap
// calibrate-docs` on examples/symbols/docs/pairs.jsonl and scored once on
// the frozen held-out set (ADR-0017).
const DocCosineLexical = 0.47

// SemanticDocCosine is the doc threshold for each semantic embedder that was
// calibrated as DocCosineLexical was, keyed by the embedder's Model(). Each
// model spreads cosines on its own scale: two unrelated docs score a median
// of 0.28 under embeddinggemma and 0.67 under nomic-embed-text, which
// Ollama prefixes with "clustering: ". So no single semantic threshold
// holds, and an embedder missing here gets the lexical scorer, which keeps
// its doc text in the process. The untagged and latest names are the tags
// that were measured.
var SemanticDocCosine = map[string]float64{
	"ollama/embeddinggemma:300m":     0.73,
	"ollama/embeddinggemma":          0.73,
	"ollama/embeddinggemma:latest":   0.73,
	"ollama/nomic-embed-text:v1.5":   0.89,
	"ollama/nomic-embed-text":        0.89,
	"ollama/nomic-embed-text:latest": 0.89,
}

// LexicalModel names the offline doc scorer. A change to how Lexical builds
// vectors needs a new name, because stored vectors match only vectors of the
// same model name.
const LexicalModel = "doc-lexical-v1"

// Embedder turns texts into unit vectors. intents.Embedder has the same
// methods, so the coordinator's embedder is one.
type Embedder interface {
	Model() string
	Embed(ctx context.Context, texts []string) ([][]float32, error)
}

// DocScorer is how doc texts are compared: which embedder reads them, what
// text it reads, and the cosine at which two count as near duplicates.
type DocScorer struct {
	Embedder  Embedder
	Lexical   bool
	Threshold float64
}

// NewDocScorer picks the doc scorer for the coordinator's embedder. A
// semantic embedder with a calibrated threshold reads the docs, so doc text
// goes where prompts and plan summaries already go. Any other embedder,
// the offline hash default among them, gets Lexical, which scores shared
// content words and keeps every doc in the process.
func NewDocScorer(configured Embedder) DocScorer {
	if configured != nil {
		if t, ok := SemanticDocCosine[configured.Model()]; ok {
			return DocScorer{Embedder: configured, Threshold: t}
		}
	}
	return DocScorer{Embedder: Lexical{}, Lexical: true, Threshold: DocCosineLexical}
}

// CalibrationScorer is the scorer that calibrates emb: Lexical for nil or
// the hash embedder, and otherwise emb itself, with its shipped threshold or
// 0 when it has none yet.
func CalibrationScorer(emb Embedder) DocScorer {
	if emb == nil || strings.HasPrefix(emb.Model(), "hash-") {
		return NewDocScorer(nil)
	}
	return DocScorer{Embedder: emb, Threshold: SemanticDocCosine[emb.Model()]}
}

// Model is the name stored vectors are kept under.
func (d DocScorer) Model() string { return d.Embedder.Model() }

// Text is what the scorer reads of a symbol's doc, or "" when the doc
// takes no part: it has fewer than MinDocWords content words once a leading
// copy of the symbol's own name is dropped. Go docs start with the name
// ("ParseInvoice parses ..."), and two different names there would only
// pull two docs apart. The lexical scorer reads the content words alone. A
// semantic embedder reads the sentence. Either way the text is at most
// MaxDocTextBytes.
func (d DocScorer) Text(name, doc string) string {
	fields := strings.Fields(doc)
	if len(fields) > 0 && symbols.Normalize(symbols.Func, fields[0]) == symbols.Normalize(symbols.Func, bareName(name)) {
		fields = fields[1:]
	}
	content := contentWords(fields)
	if len(content) < MinDocWords {
		return ""
	}
	if d.Lexical {
		return capBytes(strings.Join(content, " "), MaxDocTextBytes)
	}
	return capBytes(strings.Join(fields, " "), MaxDocTextBytes)
}

// bareName is a method's name without its receiver: "Convert" for
// "CurrencyConverter.Convert".
func bareName(name string) string {
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		return name[i+1:]
	}
	return name
}

// contentWords splits fields into lowercase words as names are split, at
// camelCase and at every rune that is not a letter or digit, and drops stop
// words.
func contentWords(fields []string) []string {
	var out []string
	for _, f := range fields {
		for _, w := range strings.Split(symbols.Normalize(symbols.Func, f), "_") {
			if w != "" && !stopWords[w] {
				out = append(out, w)
			}
		}
	}
	return out
}

// capBytes cuts s to at most n bytes at a word boundary, or at a rune
// boundary when one word is longer than n.
func capBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := s[:n]
	if i := strings.LastIndexByte(cut, ' '); i > 0 {
		return cut[:i]
	}
	for len(cut) > 0 && !utf8.ValidString(cut) {
		cut = cut[:len(cut)-1]
	}
	return cut
}

// stopWords are English words that say nothing about what a symbol does,
// with the verbs boilerplate docs open with.
var stopWords = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`a an the and or nor but of to for in on at by with from into onto over
		under per via as is are was were be been being it its this that these those there here
		if when whether while then than so such not no any all each every some one ones own
		which who whom whose what where how why can could may might must shall should will would
		do does did done has have had i we you he she they them their our your my me us
		also only just very more most other else both either neither
		returns return returned returning gets get implements implement`) {
		stopWords[w] = true
	}
}

// Lexical is the offline doc scorer: a signed feature-hashed bag of stemmed
// content words, L2-normalized, so the cosine of two vectors is the share of
// content words two docs have in common. It never fails and needs no
// network. It reads the text that DocScorer.Text gives a lexical scorer.
type Lexical struct{}

// LexicalDimensions matches the vector column every embedding shares,
// intents.Dimensions.
const LexicalDimensions = 768

// Model implements Embedder.
func (Lexical) Model() string { return LexicalModel }

// Embed implements Embedder.
func (Lexical) Embed(_ context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i, t := range texts {
		out[i] = lexicalVector(t)
	}
	return out, nil
}

func lexicalVector(text string) []float32 {
	v := make([]float64, LexicalDimensions)
	add := func(feature string) {
		f := fnv.New64a()
		_, _ = f.Write([]byte(feature))
		x := f.Sum64()
		w := 1.0
		if x>>63 == 1 {
			w = -1
		}
		v[x%LexicalDimensions] += w
	}
	seen := map[string]bool{}
	for _, w := range strings.Fields(text) {
		if w = stem(w); !seen[w] {
			seen[w] = true
			add(w)
		}
	}
	var n float64
	for _, x := range v {
		n += x * x
	}
	if n == 0 {
		// No words, or signs that cancel exactly. A vector of zeros has no
		// cosine, so fall back to one feature for the whole text.
		add("t:" + text)
		n = 1
	}
	n = math.Sqrt(n)
	out := make([]float32, LexicalDimensions)
	for i, x := range v {
		out[i] = float32(x / n)
	}
	return out
}

// stem strips a few English suffixes so "rows", "row", and "rowed" share a
// feature. It is deliberately crude, and the same in every version of
// LexicalModel.
func stem(w string) string {
	for _, suf := range []string{"ations", "ation", "ings", "ing", "ers", "er", "ies", "ied", "es", "ed", "ly", "s"} {
		if strings.HasSuffix(w, suf) && len(w)-len(suf) >= 3 {
			base := w[:len(w)-len(suf)]
			switch suf {
			case "ies", "ied":
				return base + "y"
			case "s":
				if strings.HasSuffix(base, "s") || strings.HasSuffix(base, "u") || strings.HasSuffix(base, "i") {
					return w
				}
			}
			return base
		}
	}
	return w
}

// Cosine is the cosine of two vectors, as pgvector's 1 - (a <=> b) computes
// it: 0 when either is all zeros or the lengths differ.
func Cosine(a, b []float32) float64 {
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
