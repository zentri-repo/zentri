// SPDX-License-Identifier: Apache-2.0

package modelclient_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"zentri.dev/zentri/server/internal/modelclient"
)

// vector returns a Dimensions-long vector whose entries are exact in
// float32, so a decoded copy compares equal.
func vector(seed int) []float32 {
	v := make([]float32, modelclient.Dimensions)
	for i := range v {
		v[i] = float32((i+seed)%7+1) / 8
	}
	return v
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func ollamaBody(t *testing.T, vecs ...[]float32) string {
	return mustJSON(t, map[string]any{"model": "nomic-embed-text", "embeddings": vecs, "total_duration": 1234, "load_duration": 5})
}

func openAIBody(t *testing.T, indexes []int, vecs ...[]float32) string {
	data := make([]map[string]any, len(vecs))
	for i, v := range vecs {
		data[i] = map[string]any{"object": "embedding", "index": indexes[i], "embedding": v}
	}
	return mustJSON(t, map[string]any{"object": "list", "data": data, "model": "text-embedding-3-small", "usage": map[string]int{"prompt_tokens": 2, "total_tokens": 2}})
}

func TestOllamaRequestShape(t *testing.T) {
	srv, reqs := fakeServer(t, http.StatusOK, ollamaBody(t, vector(1), vector(2)))
	o, err := modelclient.NewOllama(modelclient.OllamaConfig{BaseURL: srv.URL + "/"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := o.Embed(t.Context(), []string{"fix login", "add cache"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, [][]float32{vector(1), vector(2)}) {
		t.Fatal("vectors differ from the server's")
	}
	req := received(t, reqs)
	if req.method != http.MethodPost || req.path != "/api/embed" || req.contentType != "application/json" {
		t.Fatalf("got %s %s (%s), want POST /api/embed (application/json)", req.method, req.path, req.contentType)
	}
	if req.auth != "" {
		t.Fatalf("Authorization = %q, want none", req.auth)
	}
	want := map[string]any{
		"model":    "nomic-embed-text",
		"input":    []any{"clustering: fix login", "clustering: add cache"},
		"truncate": true,
		// A Matryoshka model larger than 768 is truncated to fit.
		"dimensions": float64(768),
	}
	if !reflect.DeepEqual(req.body, want) {
		t.Fatalf("body = %v, want %v", req.body, want)
	}
	if m := o.Model(); m != "ollama/nomic-embed-text" {
		t.Fatalf("Model() = %q", m)
	}
}

func TestOllamaPrefix(t *testing.T) {
	ptr := func(s string) *string { return &s }
	for _, tc := range []struct {
		model      string
		prefix     *string
		wantInput  string
		wantModel  string
		wantSentAs string
	}{
		{"", nil, "clustering: fix login", "ollama/nomic-embed-text", "nomic-embed-text"},
		{"nomic-embed-text:v1.5", nil, "clustering: fix login", "ollama/nomic-embed-text:v1.5", "nomic-embed-text:v1.5"},
		{"mxbai-embed-large", nil, "fix login", "ollama/mxbai-embed-large", "mxbai-embed-large"},
		{"", ptr("search_document: "), "search_document: fix login", "ollama/nomic-embed-text", "nomic-embed-text"},
		{"", ptr(""), "fix login", "ollama/nomic-embed-text", "nomic-embed-text"},
	} {
		srv, reqs := fakeServer(t, http.StatusOK, ollamaBody(t, vector(0)))
		o, err := modelclient.NewOllama(modelclient.OllamaConfig{BaseURL: srv.URL, Model: tc.model, Prefix: tc.prefix})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := o.Embed(t.Context(), []string{"fix login"}); err != nil {
			t.Fatal(err)
		}
		body := received(t, reqs).body
		if input := body["input"].([]any)[0]; input != tc.wantInput || body["model"] != tc.wantSentAs {
			t.Errorf("model %q prefix %v: sent model %v input %q, want %q %q", tc.model, tc.prefix, body["model"], input, tc.wantSentAs, tc.wantInput)
		}
		if o.Model() != tc.wantModel {
			t.Errorf("Model() = %q, want %q", o.Model(), tc.wantModel)
		}
	}
}

func TestOpenAIEmbedderRequestShape(t *testing.T) {
	key := testKey()
	for _, tc := range []struct {
		model, send string
		key         modelclient.Secret
		wantDims    bool
	}{
		{"text-embedding-3-small", "", key, true},
		{"text-embedding-3-large", "auto", key, true},
		{"nomic-embed-text", "", modelclient.Secret{}, false},
		{"nomic-embed-text", "always", key, true},
		{"text-embedding-3-small", "never", key, false},
	} {
		srv, reqs := fakeServer(t, http.StatusOK, openAIBody(t, []int{0, 1}, vector(1), vector(2)))
		e, err := modelclient.NewOpenAIEmbedder(modelclient.OpenAIConfig{BaseURL: srv.URL + "/v1/", Model: tc.model, APIKey: tc.key, SendDimensions: tc.send})
		if err != nil {
			t.Fatal(err)
		}
		got, err := e.Embed(t.Context(), []string{"fix login", "add cache"})
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, [][]float32{vector(1), vector(2)}) {
			t.Fatal("vectors differ from the server's")
		}
		req := received(t, reqs)
		if req.method != http.MethodPost || req.path != "/v1/embeddings" || req.contentType != "application/json" {
			t.Fatalf("got %s %s (%s), want POST /v1/embeddings (application/json)", req.method, req.path, req.contentType)
		}
		wantAuth := ""
		if !tc.key.Empty() {
			wantAuth = "Bearer " + tc.key.Reveal()
		}
		if req.auth != wantAuth {
			t.Fatalf("%s: Authorization = %q, want %q", tc.model, req.auth, wantAuth)
		}
		want := map[string]any{
			"model":           tc.model,
			"input":           []any{"fix login", "add cache"},
			"encoding_format": "float",
		}
		if tc.wantDims {
			want["dimensions"] = 768.0
		}
		if !reflect.DeepEqual(req.body, want) {
			t.Errorf("model %q send %q: body = %v, want %v", tc.model, tc.send, req.body, want)
		}
		if m := e.Model(); m != "openai/"+tc.model+"@768" {
			t.Errorf("Model() = %q", m)
		}
	}
}

func TestOpenAIEmbedderOrdersByIndex(t *testing.T) {
	srv, _ := fakeServer(t, http.StatusOK, openAIBody(t, []int{2, 0, 1}, vector(3), vector(1), vector(2)))
	e, err := modelclient.NewOpenAIEmbedder(modelclient.OpenAIConfig{BaseURL: srv.URL + "/v1", Model: "text-embedding-3-small"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.Embed(t.Context(), []string{"a", "b", "c"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, [][]float32{vector(1), vector(2), vector(3)}) {
		t.Fatal("vectors are not in index order")
	}
}

func TestOpenAIEmbedderRejectsBadIndexes(t *testing.T) {
	for name, indexes := range map[string][]int{"repeated": {0, 0}, "out of range": {0, 2}, "negative": {-1, 0}} {
		srv, _ := fakeServer(t, http.StatusOK, openAIBody(t, indexes, vector(1), vector(2)))
		e, err := modelclient.NewOpenAIEmbedder(modelclient.OpenAIConfig{BaseURL: srv.URL + "/v1", Model: "text-embedding-3-small"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.Embed(t.Context(), []string{"a", "b"}); !errors.Is(err, modelclient.ErrSchema) {
			t.Errorf("%s: err = %v, want ErrSchema", name, err)
		}
	}
}

// vectorJSON writes dims entries of fill, with the last one set to last.
// Raw JSON lets a test send tokens like NaN that encoding/json refuses.
func vectorJSON(dims int, fill, last string) string {
	parts := make([]string, dims)
	for i := range parts {
		parts[i] = fill
	}
	parts[dims-1] = last
	return "[" + strings.Join(parts, ",") + "]"
}

// embedders builds both embedders against a server answering with the
// given vectors, each wrapped in its own envelope.
func embedders(t *testing.T, vecs ...string) map[string]modelclient.Embedder {
	t.Helper()
	data := make([]string, len(vecs))
	for i, v := range vecs {
		data[i] = `{"object":"embedding","index":` + strconv.Itoa(i) + `,"embedding":` + v + `}`
	}
	ollamaSrv, _ := fakeServer(t, http.StatusOK, `{"embeddings":[`+strings.Join(vecs, ",")+`]}`)
	openaiSrv, _ := fakeServer(t, http.StatusOK, `{"object":"list","data":[`+strings.Join(data, ",")+`]}`)
	o, err := modelclient.NewOllama(modelclient.OllamaConfig{BaseURL: ollamaSrv.URL})
	if err != nil {
		t.Fatal(err)
	}
	e, err := modelclient.NewOpenAIEmbedder(modelclient.OpenAIConfig{BaseURL: openaiSrv.URL + "/v1", Model: "text-embedding-3-small"})
	if err != nil {
		t.Fatal(err)
	}
	return map[string]modelclient.Embedder{"ollama": o, "openai": e}
}

func TestEmbeddersRejectBadVectors(t *testing.T) {
	good := vectorJSON(768, "0.5", "0.5")
	for _, tc := range []struct {
		name  string
		vecs  []string
		texts int
		want  error
	}{
		{"767 dimensions", []string{vectorJSON(767, "0.5", "0.5")}, 1, modelclient.ErrDimensions},
		{"1536 dimensions", []string{vectorJSON(1536, "0.5", "0.5")}, 1, modelclient.ErrDimensions},
		{"second vector short", []string{good, vectorJSON(10, "0.5", "0.5")}, 2, modelclient.ErrDimensions},
		{"all zeros", []string{vectorJSON(768, "0", "0")}, 1, modelclient.ErrBadVector},
		{"underflows to zeros", []string{vectorJSON(768, "1e-50", "1e-50")}, 1, modelclient.ErrBadVector},
		{"overflows float32", []string{vectorJSON(768, "0.5", "1e39")}, 1, modelclient.ErrBadVector},
		// JSON has no NaN token, so a server that writes one sends
		// malformed JSON.
		{"NaN literal", []string{vectorJSON(768, "0.5", "NaN")}, 1, modelclient.ErrSchema},
		{"Infinity literal", []string{vectorJSON(768, "0.5", "Infinity")}, 1, modelclient.ErrSchema},
		{"fewer vectors than texts", []string{good}, 2, modelclient.ErrSchema},
		{"more vectors than texts", []string{good, good}, 1, modelclient.ErrSchema},
	} {
		texts := make([]string, tc.texts)
		for i := range texts {
			texts[i] = "text"
		}
		for name, e := range embedders(t, tc.vecs...) {
			got, err := e.Embed(t.Context(), texts)
			if !errors.Is(err, tc.want) || got != nil {
				t.Errorf("%s %s: got %d vectors, err %v, want %v", name, tc.name, len(got), err, tc.want)
			}
		}
	}
}

func TestEmbeddersWithNoTextsSendNothing(t *testing.T) {
	srv, reqs := fakeServer(t, http.StatusOK, `{}`)
	o, _ := modelclient.NewOllama(modelclient.OllamaConfig{BaseURL: srv.URL})
	e, _ := modelclient.NewOpenAIEmbedder(modelclient.OpenAIConfig{BaseURL: srv.URL + "/v1", Model: "m"})
	for _, emb := range []modelclient.Embedder{o, e} {
		got, err := emb.Embed(t.Context(), nil)
		if err != nil || len(got) != 0 {
			t.Fatalf("%s: got %d vectors, err %v", emb.Model(), len(got), err)
		}
	}
	if len(reqs) != 0 {
		t.Fatalf("server got %d requests, want 0", len(reqs))
	}
}

func TestEmbedResponseCap(t *testing.T) {
	const limit = 4 << 20
	valid := ollamaBody(t, vector(1))
	for _, tc := range []struct {
		size int
		want error
	}{
		{limit, nil},
		{limit + 1, modelclient.ErrResponseTooLarge},
	} {
		srv, _ := fakeServer(t, http.StatusOK, valid+strings.Repeat(" ", tc.size-len(valid)))
		o, err := modelclient.NewOllama(modelclient.OllamaConfig{BaseURL: srv.URL})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := o.Embed(t.Context(), []string{"a"}); !errors.Is(err, tc.want) {
			t.Errorf("%d-byte body: err = %v, want %v", tc.size, err, tc.want)
		}
	}
}
