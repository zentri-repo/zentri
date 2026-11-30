// SPDX-License-Identifier: Apache-2.0

package telemetry

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestMetricsHandlerExposesCoordinatorMetrics(t *testing.T) {
	m := NewMetrics()
	m.ObserveHTTP("GET /v1/me", "GET", 200, 5*time.Millisecond)
	m.Claims("granted", 2)
	m.SessionAbandoned()
	m.RateLimited("session")
	m.SlackDeliveriesPruned(3)

	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body, _ := io.ReadAll(rec.Body)
	for _, want := range []string{
		`zentri_http_requests_total{code="200",method="GET",route="GET /v1/me"} 1`,
		`zentri_claims_total{outcome="granted"} 2`,
		`zentri_sessions_abandoned_total 1`,
		`zentri_rate_limited_total{limiter="session"} 1`,
		`zentri_slack_deliveries_pruned_total 3`,
		`go_goroutines`,
	} {
		if !strings.Contains(string(body), want) {
			t.Errorf("metrics output lacks %q", want)
		}
	}
}

func TestNilMetricsIsSafe(t *testing.T) {
	var m *Metrics
	m.ObserveHTTP("x", "GET", 200, time.Second)
	m.Claims("granted", 1)
	m.SessionAbandoned()
	m.RateLimited("x")
	m.SlackDeliveriesPruned(1)
}

func TestTracingOffWithoutEndpoint(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	tr, err := SetupTracing(context.Background(), "test")
	if err != nil {
		t.Fatal(err)
	}
	if tr.Enabled() {
		t.Fatal("tracing turned on without an endpoint")
	}
	h := http.NotFoundHandler()
	if tr.Wrap(h) == nil || tr.Shutdown(context.Background()) != nil {
		t.Fatal("disabled tracing must pass handlers through")
	}
}

func TestTracingOnWithEndpoint(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://127.0.0.1:1")
	tr, err := SetupTracing(context.Background(), "test")
	if err != nil {
		t.Fatal(err)
	}
	if !tr.Enabled() {
		t.Fatal("tracing stayed off with an endpoint set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_ = tr.Shutdown(ctx)
}
