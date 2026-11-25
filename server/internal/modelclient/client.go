// SPDX-License-Identifier: Apache-2.0

package modelclient

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"zentri.dev/zentri/server/internal/telemetry"
)

// Errors returned by this package wrap one of these, so callers can branch
// with errors.Is.
var (
	ErrRedirect         = errors.New("modelclient: server answered with a redirect")
	ErrResponseTooLarge = errors.New("modelclient: response body is over the size limit")
	ErrDimensions       = errors.New("modelclient: embedding has the wrong number of dimensions")
	ErrBadVector        = errors.New("modelclient: embedding holds NaN, Inf, or only zeros")
	ErrRefused          = errors.New("modelclient: model refused the request")
	ErrSchema           = errors.New("modelclient: response does not match the expected schema")
)

// StatusError is a non-2xx response. Snippet is the start of the body, at
// most 200 bytes, with the API key and Zentri tokens redacted and control
// characters removed.
type StatusError struct {
	Code    int
	Snippet string
}

func (e *StatusError) Error() string {
	if e.Snippet == "" {
		return fmt.Sprintf("modelclient: HTTP %d", e.Code)
	}
	return fmt.Sprintf("modelclient: HTTP %d: %s", e.Code, e.Snippet)
}

const (
	defaultTimeout  = 5 * time.Second
	maxSnippetBytes = 200
)

// httpClient never follows a redirect and ignores proxy environment
// variables, so requests and the key reach only the configured base URL.
var httpClient = &http.Client{
	Transport:     noProxyTransport(),
	CheckRedirect: func(*http.Request, []*http.Request) error { return ErrRedirect },
}

func noProxyTransport() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil
	return t
}

// Cache keeps successful response bodies by request, so a calibration rerun
// skips model calls it already made. The coordinator never sets one.
type Cache interface {
	Get(key string) ([]byte, bool)
	Put(key string, body []byte)
}

// endpoint is one model API URL with its key, per-call timeout, response
// body cap, and optional cache.
type endpoint struct {
	url     string
	key     Secret
	timeout time.Duration
	limit   int64
	cache   Cache
}

func newEndpoint(baseURL, path string, key Secret, timeout time.Duration, limit int64, cache Cache) (endpoint, error) {
	base, err := parseBaseURL(baseURL)
	if err != nil {
		return endpoint{}, err
	}
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	return endpoint{url: base + path, key: key, timeout: timeout, limit: limit, cache: cache}, nil
}

// parseBaseURL never puts the URL in its errors, because a rejected URL may
// hold a password.
func parseBaseURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	switch {
	case err != nil:
		return "", errors.New("modelclient: base URL does not parse")
	case u.Scheme != "http" && u.Scheme != "https":
		return "", errors.New("modelclient: base URL must use http or https")
	case u.Host == "":
		return "", errors.New("modelclient: base URL must name a host")
	case u.User != nil:
		return "", errors.New("modelclient: base URL must not hold user info")
	case strings.ContainsAny(raw, "?#"):
		return "", errors.New("modelclient: base URL must not hold a query or fragment")
	}
	return strings.TrimRight(raw, "/"), nil
}

// post sends body as JSON and returns the response body of a 2xx answer.
func (e endpoint) post(ctx context.Context, body any) ([]byte, error) {
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("modelclient: encode request: %w", err)
	}
	var key string
	if e.cache != nil {
		sum := sha256.Sum256(append([]byte(e.url+"\n"), payload...))
		key = hex.EncodeToString(sum[:])
		if data, ok := e.cache.Get(key); ok {
			return data, nil
		}
	}
	ctx, cancel := context.WithTimeout(ctx, e.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.url, bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("modelclient: build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if !e.key.Empty() {
		req.Header.Set("Authorization", "Bearer "+e.key.Reveal())
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("modelclient: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, e.limit+1))
	if err != nil {
		return nil, fmt.Errorf("modelclient: read response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, &StatusError{Code: resp.StatusCode, Snippet: snippet(data, e.key)}
	}
	if int64(len(data)) > e.limit {
		return nil, fmt.Errorf("%w: limit is %d bytes", ErrResponseTooLarge, e.limit)
	}
	if e.cache != nil {
		e.cache.Put(key, data)
	}
	return data, nil
}

// snippet strips control characters before replacing the key, so stripping
// cannot rejoin a key that was split by one.
func snippet(body []byte, key Secret) string {
	s := strings.ToValidUTF8(string(body), "�")
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	if !key.Empty() {
		s = strings.ReplaceAll(s, key.Reveal(), redacted)
	}
	s = telemetry.Redact(s)
	if len(s) <= maxSnippetBytes {
		return s
	}
	cut := maxSnippetBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}
