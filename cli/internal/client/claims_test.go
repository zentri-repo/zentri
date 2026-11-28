// SPDX-License-Identifier: Apache-2.0

package client

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestClaimSendsPathsAndReadsDenialsAndDigest(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/sessions/s1/claims" {
			t.Errorf("request %s %s", r.Method, r.URL.Path)
		}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &got)
		_, _ = io.WriteString(w, `{"granted":[{"path":"a.go","session_id":"s1","expires_at":"2026-01-01T00:00:00Z"}],
			"denied":[{"path":"b.go","holder":{"session_id":"s2","user_id":"u2","user_handle":"bob","intent_summary":"fix login",
			"acquired_at":"2026-01-01T00:00:00Z","expires_at":"2026-01-01T00:30:00Z"}}],"digest":"1 new notice"}`)
	}))
	defer srv.Close()
	c, err := New(srv.URL, "zt_s_FAKE-test-token")
	if err != nil {
		t.Fatal(err)
	}
	res, err := c.Claim(context.Background(), "s1", ClaimInput{Paths: []string{"a.go", "b.go"}, AlreadyEdited: true})
	if err != nil {
		t.Fatal(err)
	}
	if got["already_edited"] != true || len(got["paths"].([]any)) != 2 {
		t.Errorf("body = %v", got)
	}
	if len(res.Granted) != 1 || res.Granted[0].Path != "a.go" {
		t.Errorf("granted = %+v", res.Granted)
	}
	if len(res.Denied) != 1 || res.Denied[0].Holder.UserHandle != "bob" || res.Denied[0].Holder.IntentSummary != "fix login" {
		t.Errorf("denied = %+v", res.Denied)
	}
	if res.Digest != "1 new notice" {
		t.Errorf("digest = %q", res.Digest)
	}
}

func TestClaimOmitsAlreadyEditedWhenFalse(t *testing.T) {
	var raw string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		raw = string(b)
		_, _ = io.WriteString(w, `{"granted":[],"denied":[]}`)
	}))
	defer srv.Close()
	c, _ := New(srv.URL, "zt_s_FAKE-test-token")
	if _, err := c.Claim(context.Background(), "s1", ClaimInput{Paths: []string{"a.go"}}); err != nil {
		t.Fatal(err)
	}
	if raw != `{"paths":["a.go"]}` {
		t.Errorf("body = %s", raw)
	}
}

func TestErrorCarriesRetryAfter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "3")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"error":{"code":"rate_limited","message":"slow down"}}`)
	}))
	defer srv.Close()
	c, _ := New(srv.URL, "zt_s_FAKE-test-token")
	_, err := c.Claim(context.Background(), "s1", ClaimInput{Paths: []string{"a.go"}})
	var e *Error
	if !errors.As(err, &e) || e.Status != http.StatusTooManyRequests || e.RetryAfter != 3*time.Second {
		t.Fatalf("err = %#v", err)
	}
}

func TestHeartbeatDigestAsksForTheDigestAndHeartbeatSendsNoBody(t *testing.T) {
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(b))
		_, _ = io.WriteString(w, `{"session":{},"claims_extended":0,"digest":"news"}`)
	}))
	defer srv.Close()
	c, _ := New(srv.URL, "zt_s_FAKE-test-token")
	d, err := c.HeartbeatDigest(context.Background(), "s1")
	if err != nil || d != "news" {
		t.Fatalf("HeartbeatDigest = %q, %v", d, err)
	}
	if err := c.Heartbeat(context.Background(), "s1"); err != nil {
		t.Fatal(err)
	}
	if len(bodies) != 2 || bodies[0] != `{"digest":true}` || bodies[1] != "" {
		t.Errorf("bodies = %q", bodies)
	}
}
