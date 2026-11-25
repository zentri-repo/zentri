// SPDX-License-Identifier: Apache-2.0

package modelclient_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode"

	"zentri.dev/zentri/server/internal/modelclient"
)

// testKey is built at runtime so no key-shaped literal sits in the source.
func testKey() modelclient.Secret {
	return modelclient.NewSecret("sk-" + "test-not-a-real-key")
}

// captured is what a fake model server received.
type captured struct {
	method, path, auth, contentType string
	body                            map[string]any
}

// fakeServer answers every request with status and body, and reports each
// request it got on the returned channel.
func fakeServer(t *testing.T, status int, body string) (*httptest.Server, <-chan captured) {
	t.Helper()
	reqs := make(chan captured, 16)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := captured{method: r.Method, path: r.URL.Path, auth: r.Header.Get("Authorization"), contentType: r.Header.Get("Content-Type")}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &c.body)
		select {
		case reqs <- c:
		default:
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv, reqs
}

func received(t *testing.T, reqs <-chan captured) captured {
	t.Helper()
	select {
	case c := <-reqs:
		return c
	default:
		t.Fatal("fake server got no request")
		return captured{}
	}
}

// caller drives one client against base.
type caller struct {
	name     string
	sendsKey bool
	call     func(context.Context) error
}

func callers(t *testing.T, base string, key modelclient.Secret, timeout time.Duration) []caller {
	t.Helper()
	ollama, err := modelclient.NewOllama(modelclient.OllamaConfig{BaseURL: base, Timeout: timeout})
	if err != nil {
		t.Fatal(err)
	}
	openai, err := modelclient.NewOpenAIEmbedder(modelclient.OpenAIConfig{BaseURL: base + "/v1", Model: "text-embedding-3-small", APIKey: key, Timeout: timeout})
	if err != nil {
		t.Fatal(err)
	}
	llm, err := modelclient.NewLLM(modelclient.LLMConfig{BaseURL: base + "/v1", Model: "gpt-test", APIKey: key, Timeout: timeout})
	if err != nil {
		t.Fatal(err)
	}
	return []caller{
		{"ollama", false, func(ctx context.Context) error { _, err := ollama.Embed(ctx, []string{"fix login"}); return err }},
		{"openai", true, func(ctx context.Context) error { _, err := openai.Embed(ctx, []string{"fix login"}); return err }},
		{"llm", true, func(ctx context.Context) error { _, err := llm.Extract(ctx, "fix login"); return err }},
	}
}

func TestModelClientsDoNotFollowRedirects(t *testing.T) {
	var hits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	t.Cleanup(target.Close)
	for _, code := range []int{http.StatusFound, http.StatusTemporaryRedirect} {
		redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, target.URL+r.URL.Path, code)
		}))
		t.Cleanup(redirector.Close)
		for _, c := range callers(t, redirector.URL, testKey(), time.Second) {
			t.Run(fmt.Sprintf("%s/%d", c.name, code), func(t *testing.T) {
				if err := c.call(t.Context()); !errors.Is(err, modelclient.ErrRedirect) {
					t.Fatalf("err = %v, want ErrRedirect", err)
				}
			})
		}
	}
	if n := hits.Load(); n != 0 {
		t.Fatalf("redirect target got %d requests, want 0", n)
	}
}

func TestModelKeysAreNotLogged(t *testing.T) {
	key := testKey()
	sawKey := make(chan bool, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		sawKey <- auth == "Bearer "+key.Reveal()
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprintf(w, "invalid credentials: %s (key %s)", auth, strings.TrimPrefix(auth, "Bearer "))
	}))
	t.Cleanup(srv.Close)
	for _, c := range callers(t, srv.URL, key, time.Second) {
		if !c.sendsKey {
			continue
		}
		t.Run(c.name, func(t *testing.T) {
			err := c.call(t.Context())
			if !<-sawKey {
				t.Fatal("server did not receive the key, so the echo proves nothing")
			}
			var se *modelclient.StatusError
			if !errors.As(err, &se) || se.Code != http.StatusInternalServerError {
				t.Fatalf("err = %v, want StatusError 500", err)
			}
			if !strings.Contains(se.Snippet, "Bearer [REDACTED]") {
				t.Fatalf("snippet %q does not show the redacted echo", se.Snippet)
			}
			var logged bytes.Buffer
			slog.New(slog.NewJSONHandler(&logged, nil)).Error("model call failed", "err", err, "status", se)
			for _, out := range []string{err.Error(), logged.String()} {
				if strings.Contains(out, key.Reveal()) {
					t.Fatalf("key leaked: %s", out)
				}
			}
		})
	}
}

func TestModelClientsTimeOut(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(func() { close(release); srv.Close() })
	for _, c := range callers(t, srv.URL, testKey(), 50*time.Millisecond) {
		t.Run(c.name, func(t *testing.T) {
			start := time.Now()
			err := c.call(t.Context())
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("err = %v, want DeadlineExceeded", err)
			}
			if d := time.Since(start); d > 2*time.Second {
				t.Fatalf("call took %v, want about 50ms", d)
			}
		})
	}
}

func TestStatusErrorSnippetIsBoundedAndClean(t *testing.T) {
	token := "zt_u_" + "abc123def456"
	body := "\x1b[31mupstream\x00 failed\n" + token + " " + strings.Repeat("é", 300)
	srv, _ := fakeServer(t, http.StatusBadGateway, body)
	for _, c := range callers(t, srv.URL, testKey(), time.Second) {
		t.Run(c.name, func(t *testing.T) {
			var se *modelclient.StatusError
			if err := c.call(t.Context()); !errors.As(err, &se) {
				t.Fatalf("err = %v, want StatusError", err)
			}
			if se.Code != http.StatusBadGateway {
				t.Fatalf("Code = %d, want 502", se.Code)
			}
			if len(se.Snippet) > 200 {
				t.Fatalf("snippet is %d bytes, want at most 200", len(se.Snippet))
			}
			if strings.ContainsFunc(se.Snippet, unicode.IsControl) {
				t.Fatalf("snippet %q holds control characters", se.Snippet)
			}
			if strings.Contains(se.Snippet, "abc123def456") || !strings.Contains(se.Snippet, "zt_u_[REDACTED]") {
				t.Fatalf("snippet %q does not redact the Zentri token", se.Snippet)
			}
			if !strings.HasPrefix(se.Snippet, "[31mupstream failed") {
				t.Fatalf("snippet %q does not start with the body text", se.Snippet)
			}
		})
	}
}

func TestConstructorsRejectBadBaseURLs(t *testing.T) {
	password := "pw-" + "not-real"
	for _, raw := range []string{
		"",
		"ollama:11434",
		"ftp://models.internal",
		"http://",
		"http://user:" + password + "@models.internal",
		"http://models.internal/v1?api-version=1",
		"http://models.internal/v1#frag",
		"http://models.internal/v1?",
		"http://models.internal/v1#",
	} {
		_, ollamaErr := modelclient.NewOllama(modelclient.OllamaConfig{BaseURL: raw})
		_, openaiErr := modelclient.NewOpenAIEmbedder(modelclient.OpenAIConfig{BaseURL: raw, Model: "m"})
		_, llmErr := modelclient.NewLLM(modelclient.LLMConfig{BaseURL: raw, Model: "m"})
		for name, err := range map[string]error{"ollama": ollamaErr, "openai": openaiErr, "llm": llmErr} {
			if err == nil {
				t.Errorf("%s accepted base URL %q", name, raw)
			} else if strings.Contains(err.Error(), password) {
				t.Errorf("%s error leaks the password: %v", name, err)
			}
		}
	}
}

func TestConstructorsRejectBadOptions(t *testing.T) {
	base := "http://models.internal/v1"
	if _, err := modelclient.NewOpenAIEmbedder(modelclient.OpenAIConfig{BaseURL: base}); err == nil {
		t.Error("OpenAI embedder accepted an empty model")
	}
	if _, err := modelclient.NewOpenAIEmbedder(modelclient.OpenAIConfig{BaseURL: base, Model: "m", SendDimensions: "sometimes"}); err == nil {
		t.Error("OpenAI embedder accepted SendDimensions \"sometimes\"")
	}
	if _, err := modelclient.NewLLM(modelclient.LLMConfig{BaseURL: base}); err == nil {
		t.Error("LLM accepted an empty model")
	}
	if _, err := modelclient.NewLLM(modelclient.LLMConfig{BaseURL: base, Model: "m", ResponseFormat: "text"}); err == nil {
		t.Error("LLM accepted ResponseFormat \"text\"")
	}
}

type mapCache map[string][]byte

func (m mapCache) Get(k string) ([]byte, bool) { b, ok := m[k]; return b, ok }
func (m mapCache) Put(k string, b []byte)      { m[k] = b }

func TestCacheServesRepeatsAndSkipsFailures(t *testing.T) {
	cache := mapCache{}
	srv, reqs := fakeServer(t, http.StatusOK, chatBody(t, "stop", `{"verdict":"same"}`, nil))
	l, err := modelclient.NewLLM(modelclient.LLMConfig{BaseURL: srv.URL + "/v1", Model: "gpt-test", APIKey: testKey(), Cache: cache})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if rel, err := l.Compare(t.Context(), "a", "b"); err != nil || rel != modelclient.RelationSame {
			t.Fatalf("Compare = %q, %v", rel, err)
		}
	}
	received(t, reqs)
	if len(reqs) != 0 {
		t.Fatal("a repeated request reached the server")
	}
	if len(cache) != 1 {
		t.Fatalf("cache holds %d bodies, want 1", len(cache))
	}
	for k, v := range cache {
		if strings.Contains(k, testKey().Reveal()) || strings.Contains(string(v), testKey().Reveal()) {
			t.Fatal("cache holds the key")
		}
	}
	if _, err := l.Compare(t.Context(), "a", "c"); err != nil {
		t.Fatal(err)
	}
	received(t, reqs)

	failing, _ := fakeServer(t, http.StatusInternalServerError, `{"error":"down"}`)
	bad, err := modelclient.NewLLM(modelclient.LLMConfig{BaseURL: failing.URL + "/v1", Model: "gpt-test", Cache: cache})
	if err != nil {
		t.Fatal(err)
	}
	before := len(cache)
	if _, err := bad.Compare(t.Context(), "a", "b"); err == nil {
		t.Fatal("want an error from a failing server")
	}
	if len(cache) != before {
		t.Fatal("a failed answer was cached")
	}
}
