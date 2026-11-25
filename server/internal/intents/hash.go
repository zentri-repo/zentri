// SPDX-License-Identifier: Apache-2.0

package intents

import (
	"context"
	"hash/fnv"
	"math"
	"strings"
)

// Dimensions is the fixed vector size (ADR-0006).
const Dimensions = 768

// HashModel names the offline embedder. Changing how Hash builds vectors
// needs a new name, because stored vectors match only vectors of the same
// model name.
const HashModel = "hash-v1"

// Embedder turns texts into unit vectors of Dimensions entries.
type Embedder interface {
	Model() string
	Embed(ctx context.Context, texts []string) ([][]float32, error)
}

// HashOptions tune the hash embedder. Only calibration changes them.
type HashOptions struct {
	BigramWeight float64
	Stem         bool
}

// hashV1 are the options behind HashModel, chosen by calibration
// (docs/adr/0006-intent-pipeline.md).
var hashV1 = HashOptions{BigramWeight: 0.5, Stem: true}

// Hash is the offline embedder: a signed feature-hashed bag of word unigrams
// and bigrams, L2-normalized. It is deterministic and needs no network. It
// scores shared wording, not shared meaning, so it catches re-pasted and
// lightly edited prompts and misses paraphrases.
type Hash struct {
	opt   HashOptions
	model string
}

// NewHash returns the shipped hash embedder.
func NewHash() Hash { return Hash{opt: hashV1, model: HashModel} }

// NewHashWith returns a hash embedder with other options, for calibration.
func NewHashWith(opt HashOptions) Hash { return Hash{opt: opt, model: "hash-calibration"} }

// Model implements Embedder.
func (h Hash) Model() string { return h.model }

// Embed implements Embedder. It never fails.
func (h Hash) Embed(_ context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i, t := range texts {
		out[i] = h.vector(t)
	}
	return out, nil
}

func (h Hash) vector(text string) []float32 {
	v := make([]float64, Dimensions)
	add := func(feature string, w float64) {
		f := fnv.New64a()
		_, _ = f.Write([]byte(feature))
		x := f.Sum64()
		if x>>63 == 1 {
			w = -w
		}
		v[x%Dimensions] += w
	}
	prev := ""
	for _, t := range strings.Fields(text) {
		if h.opt.Stem {
			t = stem(t)
		}
		add("u:"+t, 1)
		if prev != "" && h.opt.BigramWeight > 0 {
			add("b:"+prev+" "+t, h.opt.BigramWeight)
		}
		prev = t
	}
	if norm(v) == 0 {
		// No words, or signs that cancel exactly. A vector of zeros has no
		// cosine, so fall back to one feature for the whole text.
		add("t:"+text, 1)
	}
	n := norm(v)
	out := make([]float32, Dimensions)
	for i, x := range v {
		out[i] = float32(x / n)
	}
	return out
}

func norm(v []float64) float64 {
	var s float64
	for _, x := range v {
		s += x * x
	}
	return math.Sqrt(s)
}

// stem strips a few English suffixes so "exports", "exported", and
// "exporting" share a feature. It is deliberately crude.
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

// cosine of two unit vectors.
func cosine(a, b []float32) float64 {
	var s float64
	for i := range a {
		s += float64(a[i]) * float64(b[i])
	}
	return s
}
