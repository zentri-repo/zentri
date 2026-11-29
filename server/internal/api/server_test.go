// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/auth"
	"zentri.dev/zentri/server/internal/clock"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/ratelimit"
	"zentri.dev/zentri/server/internal/telemetry"
)

type fakeDB struct{ err error }

func (f fakeDB) Ping(context.Context) error { return f.err }

// fakeAuthn accepts exactly one bearer token.
type fakeAuthn struct {
	token string
	p     auth.Principal
}

func (f fakeAuthn) Authenticate(_ context.Context, bearer string) (auth.Principal, error) {
	if bearer != f.token {
		return auth.Principal{}, apperr.Unauthenticated()
	}
	return f.p, nil
}

const testToken = "zt_u_test"

func leadPrincipal() auth.Principal {
	return auth.Principal{
		TokenID: uuid.New(), Kind: domain.TokenUser, OrgID: uuid.New(), UserID: uuid.New(),
		Handle: "lee", Role: domain.RoleLead, TokenHash: []byte("lead-token-hash"),
	}
}

func sessionPrincipal() auth.Principal {
	return auth.Principal{
		TokenID: uuid.New(), Kind: domain.TokenSession, OrgID: uuid.New(), UserID: uuid.New(),
		SessionID: uuid.New(), ProjectID: uuid.New(), Scopes: auth.SessionScopes,
		TokenHash: []byte("session-token-hash"),
	}
}

func do(t *testing.T, h http.Handler, method, path, token string, body io.Reader) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, body)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func errorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var b errorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
		t.Fatalf("error body %q: %v", rec.Body.String(), err)
	}
	return b.Error.Code
}

func TestProbes(t *testing.T) {
	cases := []struct {
		path string
		db   Pinger
		want int
	}{
		{"/healthz", fakeDB{errors.New("down")}, http.StatusOK},
		{"/readyz", fakeDB{}, http.StatusOK},
		{"/readyz", fakeDB{errors.New("down")}, http.StatusServiceUnavailable},
		{"/readyz", nil, http.StatusServiceUnavailable},
	}
	for _, c := range cases {
		rec := do(t, New(Deps{DB: c.db}), http.MethodGet, c.path, "", nil)
		if rec.Code != c.want {
			t.Errorf("%s (db %v): got %d, want %d", c.path, c.db, rec.Code, c.want)
		}
	}
}

func TestMetricsCountRequestsByRoutePattern(t *testing.T) {
	m := telemetry.NewMetrics()
	s := New(Deps{DB: fakeDB{}, Metrics: m, MetricsPublic: true, Authn: fakeAuthn{token: testToken, p: leadPrincipal()}})
	do(t, s, http.MethodGet, "/v1/projects/"+uuid.NewString(), "", nil)
	rec := do(t, s, http.MethodGet, "/metrics", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("/metrics: %d", rec.Code)
	}
	body := rec.Body.String()
	want := `zentri_http_requests_total{code="401",method="GET",route="/v1/projects/{project_id}"} 1`
	if !strings.Contains(body, want) {
		t.Fatalf("/metrics lacks %s", want)
	}
}

// Beyond loopback, /metrics answers an admin or a metrics:read integration
// token and refuses everyone else (ADR-0008).
func TestMetricsNeedTokenBeyondLoopback(t *testing.T) {
	admin := leadPrincipal()
	admin.Role = domain.RoleAdmin
	scraper := auth.Principal{TokenID: uuid.New(), Kind: domain.TokenIntegration, OrgID: uuid.New(),
		Scopes: []string{auth.ScopeMetricsRead}, TokenHash: []byte("scraper-token-hash")}
	checks := scraper
	checks.Scopes, checks.TokenHash = []string{auth.ScopeChecksRead}, []byte("checks-token-hash")
	cases := []struct {
		name  string
		p     auth.Principal
		token string
		want  int
	}{
		{"no token", admin, "", http.StatusUnauthorized},
		{"wrong token", admin, "zt_u_wrong", http.StatusUnauthorized},
		{"admin", admin, testToken, http.StatusOK},
		{"metrics:read integration", scraper, testToken, http.StatusOK},
		{"checks:read integration", checks, testToken, http.StatusForbidden},
		{"lead", leadPrincipal(), testToken, http.StatusForbidden},
		{"session", sessionPrincipal(), testToken, http.StatusForbidden},
	}
	for _, c := range cases {
		s := New(Deps{DB: fakeDB{}, Metrics: telemetry.NewMetrics(), Authn: fakeAuthn{token: testToken, p: c.p}})
		rec := do(t, s, http.MethodGet, "/metrics", c.token, nil)
		if rec.Code != c.want {
			t.Errorf("%s: got %d, want %d", c.name, rec.Code, c.want)
		}
		if c.want == http.StatusOK && !strings.Contains(rec.Body.String(), "zentri_sessions_abandoned_total") {
			t.Errorf("%s: body is not the metrics", c.name)
		}
	}
}

func TestLoopbackAddr(t *testing.T) {
	cases := map[string]bool{
		"127.0.0.1:8080": true, "127.0.0.2:8080": true, "[::1]:8080": true, "localhost:8080": true, "LOCALHOST:1": true,
		":8080": false, "0.0.0.0:8080": false, "[::]:8080": false, "10.0.0.5:8080": false,
		"example.com:8080": false, "127.0.0.1": false, "": false,
	}
	for addr, want := range cases {
		if got := LoopbackAddr(addr); got != want {
			t.Errorf("LoopbackAddr(%q) = %v, want %v", addr, got, want)
		}
	}
}

func TestMissingOrBadTokenIs401(t *testing.T) {
	s := New(Deps{Authn: fakeAuthn{token: testToken, p: leadPrincipal()}})
	for _, tok := range []string{"", "zt_u_wrong"} {
		rec := do(t, s, http.MethodGet, "/v1/me", tok, nil)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("token %q: got %d, want 401", tok, rec.Code)
		}
		if rec.Header().Get("WWW-Authenticate") == "" {
			t.Fatal("401 without WWW-Authenticate")
		}
	}
	if rec := do(t, s, http.MethodGet, "/v1/me", testToken, nil); rec.Code != http.StatusOK {
		t.Fatalf("good token: got %d: %s", rec.Code, rec.Body)
	}
}

// A handler that answers without asking authorize() must fail closed, and
// a handler that panics must not leak the panic.
func TestHandlersFailClosed(t *testing.T) {
	table := []Route{
		{Method: "GET", Pattern: "/v1/forgot", OperationID: "forgot", Action: auth.MeRead,
			h: func(*call) (int, any, error) { return http.StatusOK, map[string]string{"leaked": "yes"}, nil }},
		{Method: "GET", Pattern: "/v1/panics", OperationID: "panics", Action: auth.MeRead,
			h: func(*call) (int, any, error) { panic("boom") }},
	}
	s := newServer(Deps{Authn: fakeAuthn{token: testToken, p: leadPrincipal()}}, table)
	for _, path := range []string{"/v1/forgot", "/v1/panics"} {
		rec := do(t, s, http.MethodGet, path, testToken, nil)
		if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "leaked") {
			t.Fatalf("%s: got %d %s, want a bare 500", path, rec.Code, rec.Body)
		}
	}
}

// Threat T16 at the HTTP layer: a session token past its burst gets 429
// with Retry-After, and another token is unaffected.
func TestRateLimitPerTokenHTTP(t *testing.T) {
	c := clock.NewFake(time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC))
	sp := sessionPrincipal()
	s := New(Deps{Clock: c, Authn: fakeAuthn{token: testToken, p: sp}})
	for i := 0; i < ratelimit.SessionToken.Burst; i++ {
		if rec := do(t, s, http.MethodGet, "/v1/me", testToken, nil); rec.Code != http.StatusOK {
			t.Fatalf("request %d: %d", i+1, rec.Code)
		}
	}
	rec := do(t, s, http.MethodGet, "/v1/me", testToken, nil)
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("past the burst: got %d, Retry-After %q", rec.Code, rec.Header().Get("Retry-After"))
	}
	if errorCode(t, rec) != "rate_limited" {
		t.Fatalf("code = %q", errorCode(t, rec))
	}
	c.Advance(time.Second)
	if rec := do(t, s, http.MethodGet, "/v1/me", testToken, nil); rec.Code != http.StatusOK {
		t.Fatalf("after refill: %d", rec.Code)
	}
}

// Failed authentication spends the client IP's anonymous budget, so
// guessing tokens is throttled.
func TestBadTokensAreThrottledByIP(t *testing.T) {
	s := New(Deps{Clock: clock.NewFake(time.Now()), Authn: fakeAuthn{token: testToken, p: leadPrincipal()}})
	for i := 0; i < ratelimit.Anonymous.Burst; i++ {
		if rec := do(t, s, http.MethodGet, "/v1/me", "zt_u_guess", nil); rec.Code != http.StatusUnauthorized {
			t.Fatalf("guess %d: %d", i+1, rec.Code)
		}
	}
	if rec := do(t, s, http.MethodGet, "/v1/me", "zt_u_guess", nil); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("guess past the burst: got %d, want 429", rec.Code)
	}
}

// Threat T16: bodies over 1 MiB are refused, whether or not the client
// declares the length.
func TestBodyLimit(t *testing.T) {
	s := New(Deps{Authn: fakeAuthn{token: testToken, p: leadPrincipal()}})
	big := `{"name":"` + strings.Repeat("a", MaxBodyBytes) + `"}`

	rec := do(t, s, http.MethodPost, "/v1/projects", testToken, strings.NewReader(big))
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("declared length: got %d, want 413", rec.Code)
	}
	// io.MultiReader hides the length, so the request is chunked.
	rec = do(t, s, http.MethodPost, "/v1/projects", testToken, io.MultiReader(strings.NewReader(big)))
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("chunked: got %d, want 413", rec.Code)
	}
}

func TestUnknownFieldsAreRejected(t *testing.T) {
	s := New(Deps{Authn: fakeAuthn{token: testToken, p: leadPrincipal()}})
	for _, body := range []string{`{"name":"web","owner":"x"}`, `{"name":"web"}{"name":"api"}`, `not json`} {
		rec := do(t, s, http.MethodPost, "/v1/projects", testToken, strings.NewReader(body))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("body %s: got %d, want 400", body, rec.Code)
		}
	}
}

func TestBadPathIDIs400(t *testing.T) {
	s := New(Deps{Authn: fakeAuthn{token: testToken, p: leadPrincipal()}})
	rec := do(t, s, http.MethodGet, "/v1/sessions/not-a-uuid", testToken, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("got %d, want 400", rec.Code)
	}
}

// zt doctor reads the coordinator's version and embedder with a user token.
// An agent's session token gets 403.
func TestServerInfoNeedsAHumanToken(t *testing.T) {
	s := New(Deps{Authn: fakeAuthn{token: testToken, p: leadPrincipal()}, EmbedderModel: "hash-test"})
	rec := do(t, s, http.MethodGet, "/v1/server", testToken, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("user token: got %d: %s", rec.Code, rec.Body)
	}
	var got serverInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.Version == "" || got.Embedder != "hash-test" {
		t.Fatalf("body %s: %+v %v", rec.Body, got, err)
	}
	s = New(Deps{Authn: fakeAuthn{token: testToken, p: sessionPrincipal()}, EmbedderModel: "hash-test"})
	if rec := do(t, s, http.MethodGet, "/v1/server", testToken, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("session token: got %d", rec.Code)
	}
}
