// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"zentri.dev/zentri/server/internal/intents"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

// fakeEmbeddings answers /v1/embeddings with vectors of dims entries and
// records the Authorization header it saw.
func fakeEmbeddings(t *testing.T, dims int, auth *string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/embeddings" {
			http.NotFound(w, r)
			return
		}
		if auth != nil {
			*auth = r.Header.Get("Authorization")
		}
		var req struct {
			Input []string `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		type item struct {
			Index     int       `json:"index"`
			Embedding []float64 `json:"embedding"`
		}
		out := struct {
			Data []item `json:"data"`
		}{}
		for i := range req.Input {
			v := make([]float64, dims)
			v[i%dims] = 1
			out.Data = append(out.Data, item{Index: i, Embedding: v})
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestModelsFromEnvDefaultsToOffline(t *testing.T) {
	cfg, err := modelsFromEnv(env(nil), true)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Embedder.Model() != intents.HashModel || cfg.LLM != nil || cfg.Sealer != nil || cfg.Timeout != 0 ||
		cfg.Tiebreaker != nil {
		t.Fatalf("defaults = %+v", cfg)
	}
}

func TestModelsFromEnvRejectsBadConfig(t *testing.T) {
	for name, m := range map[string]map[string]string{
		"unknown embedder":     {envEmbedder: "word2vec"},
		"url with hash":        {envEmbedBaseURL: "http://127.0.0.1:1"},
		"openai without model": {envEmbedder: "openai", envEmbedBaseURL: "http://127.0.0.1:1/v1"},
		"llm model alone":      {envLLMModel: "m"},
		"llm without model":    {envLLMBaseURL: "http://127.0.0.1:1/v1"},
		"bad llm format":       {envLLMBaseURL: "http://127.0.0.1:1/v1", envLLMModel: "m", envLLMFormat: "xml"},
		"bad timeout":          {envModelTimeout: "soon"},
		"timeout too long":     {envModelTimeout: "2h"},
		"missing key file":     {envEmbedder: "openai", envEmbedBaseURL: "http://127.0.0.1:1/v1", envEmbedModel: "m", envEmbedKeyFile: "/nonexistent/key"},
		"missing data key":     {envDataKeyFile: "/nonexistent/key"},
		"embed url not http":   {envEmbedder: "ollama", envEmbedBaseURL: "file:///etc/passwd"},
	} {
		if _, err := modelsFromEnv(env(m), true); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestModelsFromEnvReadsKeysFromFiles(t *testing.T) {
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "embed.key")
	// A fake key value, made up for this test.
	if err := os.WriteFile(keyFile, []byte("fake-embed-key-for-tests\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dataKey := filepath.Join(dir, "data.key")
	if err := os.WriteFile(dataKey, bytes.Repeat([]byte{7}, 32), 0o600); err != nil {
		t.Fatal(err)
	}
	var auth string
	srv := fakeEmbeddings(t, intents.Dimensions, &auth)
	cfg, err := modelsFromEnv(env(map[string]string{
		envEmbedder: "openai", envEmbedBaseURL: srv.URL + "/v1", envEmbedModel: "text-embedding-3-small",
		envEmbedKeyFile: keyFile, envDataKeyFile: dataKey, envModelTimeout: "2s",
		envLLMBaseURL: srv.URL + "/v1", envLLMModel: "small", envLLMSteps: "extract,judge",
	}), true)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Sealer == nil || cfg.LLM == nil || cfg.Judge == nil || cfg.Tiebreaker == nil || cfg.Timeout != 2*time.Second {
		t.Fatalf("cfg = %+v", cfg)
	}
	if cfg.LLM.Model() != "openai/small" || cfg.Embedder.Model() != "openai/text-embedding-3-small@768" {
		t.Fatalf("models %s, %s", cfg.LLM.Model(), cfg.Embedder.Model())
	}
	if _, err := cfg.Embedder.Embed(context.Background(), []string{"x"}); err != nil {
		t.Fatal(err)
	}
	if auth != "Bearer fake-embed-key-for-tests" {
		t.Fatalf("Authorization = %q", auth)
	}
	// The read-only commands do not need the raw-prompt key.
	cfg, err = modelsFromEnv(env(map[string]string{envDataKeyFile: "/nonexistent/key"}), false)
	if err != nil || cfg.Sealer != nil {
		t.Fatalf("without sealer: %+v %v", cfg, err)
	}
}

func TestModelsFromEnvLLMSteps(t *testing.T) {
	base := map[string]string{envLLMBaseURL: "http://127.0.0.1:1/v1", envLLMModel: "small"}
	for steps, want := range map[string]struct{ extract, judge, phrase bool }{
		"":                  {extract: defaultExtract, judge: true},
		"judge":             {judge: true},
		"extract":           {extract: true},
		"extract,judge":     {extract: true, judge: true},
		" Judge , EXTRACT ": {extract: true, judge: true},
		"judge,phrase":      {judge: true, phrase: true},
		"phrase":            {phrase: true},
	} {
		m := maps.Clone(base)
		m[envLLMSteps] = steps
		cfg, err := modelsFromEnv(env(m), false)
		if err != nil {
			t.Fatalf("%q: %v", steps, err)
		}
		if (cfg.LLM != nil) != want.extract || (cfg.Judge != nil) != want.judge || (cfg.Phraser != nil) != want.phrase {
			t.Errorf("%q: extractor %v, judge %v, phraser %v, want %+v", steps, cfg.LLM != nil, cfg.Judge != nil,
				cfg.Phraser != nil, want)
		}
	}
	for name, m := range map[string]map[string]string{
		"unknown step":          {envLLMSteps: "summarize"},
		"other separator":       {envLLMSteps: "extract;judge"},
		"empty item":            {envLLMSteps: "judge,"},
		"steps without url":     {envLLMBaseURL: "", envLLMSteps: "judge"},
		"reasoning without url": {envLLMBaseURL: "", envLLMReasoning: "none"},
	} {
		c := maps.Clone(base)
		maps.Copy(c, m)
		if c[envLLMBaseURL] == "" {
			delete(c, envLLMModel)
		}
		if _, err := modelsFromEnv(env(c), false); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestCheckEmbedderDimensions(t *testing.T) {
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	ctx := context.Background()

	openai := func(dims int) intents.Embedder {
		srv := fakeEmbeddings(t, dims, nil)
		cfg, err := modelsFromEnv(env(map[string]string{envEmbedder: "openai", envEmbedBaseURL: srv.URL + "/v1", envEmbedModel: "m"}), false)
		if err != nil {
			t.Fatal(err)
		}
		return cfg.Embedder
	}
	if err := checkEmbedder(ctx, openai(intents.Dimensions), time.Second, log); err != nil {
		t.Fatalf("768 dimensions: %v", err)
	}
	if strings.Contains(logs.String(), "near-identical") {
		t.Fatalf("a semantic embedder got the hash warning: %s", logs.String())
	}

	// The offline embedder works but says what it misses.
	if err := checkEmbedder(ctx, intents.NewHash(), time.Second, log); err != nil {
		t.Fatalf("hash: %v", err)
	}
	if !strings.Contains(logs.String(), "level=WARN") || !strings.Contains(logs.String(), "near-identical wording only") {
		t.Fatalf("no hash warning: %s", logs.String())
	}

	// The wrong size is a configuration error, so start-up stops.
	err := checkEmbedder(ctx, openai(1536), time.Second, log)
	if !errors.Is(err, errEmbedderConfig) || !strings.Contains(err.Error(), "dimensions") {
		t.Fatalf("1536 dimensions: %v", err)
	}

	// An embedder that is down only warns: intents run degraded.
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "overloaded", http.StatusServiceUnavailable)
	}))
	defer down.Close()
	cfg, err := modelsFromEnv(env(map[string]string{envEmbedder: "ollama", envEmbedBaseURL: down.URL}), false)
	if err != nil {
		t.Fatal(err)
	}
	logs.Reset()
	if err := checkEmbedder(ctx, cfg.Embedder, time.Second, log); err != nil {
		t.Fatalf("down embedder: %v", err)
	}
	if !strings.Contains(logs.String(), "reason=http_503") || strings.Contains(logs.String(), "overloaded") {
		t.Fatalf("log = %s", logs.String())
	}
}
