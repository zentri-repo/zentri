// SPDX-License-Identifier: Apache-2.0

package modelclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
)

// Dimensions is the length of every vector an Embedder returns. The
// intents table stores vector(768).
const Dimensions = 768

const (
	embedResponseLimit = 4 << 20
	nomicModel         = "nomic-embed-text"
)

// Embedder turns texts into vectors.
type Embedder interface {
	// Model names the model. It is stored as embedding_model, and only
	// vectors with the same name are compared.
	Model() string
	// Embed returns one vector of Dimensions entries per text, in order.
	Embed(ctx context.Context, texts []string) ([][]float32, error)
}

var (
	_ Embedder = (*Ollama)(nil)
	_ Embedder = (*OpenAIEmbedder)(nil)
)

// OllamaConfig configures an Ollama embedder.
type OllamaConfig struct {
	BaseURL string        // e.g. http://ollama:11434, without /v1
	Model   string        // default "nomic-embed-text"
	Prefix  *string       // nil: "clustering: " for nomic-embed-text models, else ""
	Timeout time.Duration // per call, default 5s
	Cache   Cache         // optional, for calibration
}

// Ollama embeds through Ollama's native /api/embed endpoint.
type Ollama struct {
	endpoint endpoint
	model    string
	prefix   string
}

// NewOllama returns an Ollama embedder.
func NewOllama(cfg OllamaConfig) (*Ollama, error) {
	model := cfg.Model
	if model == "" {
		model = nomicModel
	}
	var prefix string
	switch {
	case cfg.Prefix != nil:
		prefix = *cfg.Prefix
	case strings.HasPrefix(model, nomicModel):
		prefix = "clustering: "
	}
	ep, err := newEndpoint(cfg.BaseURL, "/api/embed", Secret{}, cfg.Timeout, embedResponseLimit, cfg.Cache)
	if err != nil {
		return nil, err
	}
	return &Ollama{endpoint: ep, model: model, prefix: prefix}, nil
}

// Model returns "ollama/<model>".
func (o *Ollama) Model() string { return "ollama/" + o.model }

// ollamaEmbedRequest always asks for Dimensions. Ollama truncates a larger
// Matryoshka model (qwen3-embedding has 1024) and renormalizes, and a model
// that is natively 768 answers as without the field.
type ollamaEmbedRequest struct {
	Model      string   `json:"model"`
	Input      []string `json:"input"`
	Truncate   bool     `json:"truncate"`
	Dimensions int      `json:"dimensions"`
}

// Embed implements Embedder.
func (o *Ollama) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return [][]float32{}, nil
	}
	input := make([]string, len(texts))
	for i, t := range texts {
		input[i] = o.prefix + t
	}
	body, err := o.endpoint.post(ctx, ollamaEmbedRequest{Model: o.model, Input: input, Truncate: true, Dimensions: Dimensions})
	if err != nil {
		return nil, err
	}
	var resp struct {
		Embeddings [][]float64 `json:"embeddings"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrSchema, err)
	}
	return toVectors(resp.Embeddings, len(texts))
}

// OpenAIConfig configures an OpenAI-compatible embedder.
type OpenAIConfig struct {
	BaseURL string // includes /v1, e.g. https://api.openai.com/v1
	Model   string // required
	APIKey  Secret // optional, for local servers
	// SendDimensions is "auto" (the default: send dimensions only for
	// text-embedding-3 models), "always", or "never".
	SendDimensions string
	Timeout        time.Duration // per call, default 5s
	Cache          Cache         // optional, for calibration
}

// OpenAIEmbedder embeds through an OpenAI-compatible /embeddings endpoint.
type OpenAIEmbedder struct {
	endpoint   endpoint
	model      string
	dimensions int // 0 leaves the field out of the request
}

// NewOpenAIEmbedder returns an OpenAI-compatible embedder.
func NewOpenAIEmbedder(cfg OpenAIConfig) (*OpenAIEmbedder, error) {
	if cfg.Model == "" {
		return nil, errors.New("modelclient: OpenAI embedding model is required")
	}
	var dims int
	switch cfg.SendDimensions {
	case "", "auto":
		if strings.HasPrefix(cfg.Model, "text-embedding-3") {
			dims = Dimensions
		}
	case "always":
		dims = Dimensions
	case "never":
	default:
		return nil, fmt.Errorf("modelclient: SendDimensions %q is not auto, always, or never", cfg.SendDimensions)
	}
	ep, err := newEndpoint(cfg.BaseURL, "/embeddings", cfg.APIKey, cfg.Timeout, embedResponseLimit, cfg.Cache)
	if err != nil {
		return nil, err
	}
	return &OpenAIEmbedder{endpoint: ep, model: cfg.Model, dimensions: dims}, nil
}

// Model returns "openai/<model>@768".
func (e *OpenAIEmbedder) Model() string { return fmt.Sprintf("openai/%s@%d", e.model, Dimensions) }

type openAIEmbedRequest struct {
	Model          string   `json:"model"`
	Input          []string `json:"input"`
	EncodingFormat string   `json:"encoding_format"`
	Dimensions     int      `json:"dimensions,omitempty"`
}

// Embed implements Embedder.
func (e *OpenAIEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return [][]float32{}, nil
	}
	body, err := e.endpoint.post(ctx, openAIEmbedRequest{
		Model:          e.model,
		Input:          texts,
		EncodingFormat: "float",
		Dimensions:     e.dimensions,
	})
	if err != nil {
		return nil, err
	}
	var resp struct {
		Data []struct {
			Index     int       `json:"index"`
			Embedding []float64 `json:"embedding"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrSchema, err)
	}
	if len(resp.Data) != len(texts) {
		return nil, fmt.Errorf("%w: got %d embeddings for %d texts", ErrSchema, len(resp.Data), len(texts))
	}
	ordered := make([][]float64, len(texts))
	seen := make([]bool, len(texts))
	for _, d := range resp.Data {
		if d.Index < 0 || d.Index >= len(texts) || seen[d.Index] {
			return nil, fmt.Errorf("%w: embedding index %d is out of range or repeated", ErrSchema, d.Index)
		}
		seen[d.Index] = true
		ordered[d.Index] = d.Embedding
	}
	return toVectors(ordered, len(texts))
}

// toVectors checks raw vectors and narrows them to float32. JSON cannot
// carry NaN or Inf, but a finite float64 can overflow float32, and a tiny
// one can underflow to zero.
func toVectors(raw [][]float64, want int) ([][]float32, error) {
	if len(raw) != want {
		return nil, fmt.Errorf("%w: got %d embeddings for %d texts", ErrSchema, len(raw), want)
	}
	out := make([][]float32, len(raw))
	for i, r := range raw {
		if len(r) != Dimensions {
			return nil, fmt.Errorf("%w: embedding %d has %d, want %d", ErrDimensions, i, len(r), Dimensions)
		}
		v := make([]float32, Dimensions)
		nonzero := false
		for j, x := range r {
			if math.IsNaN(x) || math.Abs(x) > math.MaxFloat32 {
				return nil, fmt.Errorf("%w: embedding %d holds a value outside float32", ErrBadVector, i)
			}
			v[j] = float32(x)
			nonzero = nonzero || v[j] != 0
		}
		if !nonzero {
			return nil, fmt.Errorf("%w: embedding %d is all zeros", ErrBadVector, i)
		}
		out[i] = v
	}
	return out, nil
}
