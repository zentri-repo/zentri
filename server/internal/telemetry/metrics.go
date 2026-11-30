// SPDX-License-Identifier: Apache-2.0

package telemetry

import (
	"net/http"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Metrics holds the coordinator's Prometheus collectors on a private
// registry. Every method is safe on a nil *Metrics, so tests and packages
// can skip metrics entirely.
type Metrics struct {
	reg          *prometheus.Registry
	httpRequests *prometheus.CounterVec
	httpDuration *prometheus.HistogramVec
	claims       *prometheus.CounterVec
	abandoned    prometheus.Counter
	rateLimited  *prometheus.CounterVec
	intents      *prometheus.CounterVec
	degraded     *prometheus.CounterVec
	deliveries   *prometheus.CounterVec
	pruned       prometheus.Counter
}

// NewMetrics registers the coordinator's metrics plus the Go runtime and
// process collectors.
func NewMetrics() *Metrics {
	m := &Metrics{
		reg: prometheus.NewRegistry(),
		httpRequests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "zentri_http_requests_total",
			Help: "HTTP requests by route pattern, method, and status code.",
		}, []string{"route", "method", "code"}),
		httpDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "zentri_http_request_duration_seconds",
			Help:    "HTTP request latency by route pattern and method.",
			Buckets: prometheus.DefBuckets,
		}, []string{"route", "method"}),
		claims: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "zentri_claims_total",
			Help: "File claim outcomes: granted, renewed, denied, released, expired.",
		}, []string{"outcome"}),
		abandoned: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "zentri_sessions_abandoned_total",
			Help: "Sessions the sweeper marked abandoned.",
		}),
		rateLimited: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "zentri_rate_limited_total",
			Help: "Requests rejected by a rate limit, by limiter.",
		}, []string{"limiter"}),
		intents: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "zentri_intents_registered_total",
			Help: "Registered intents by class and resolution.",
		}, []string{"class", "resolution"}),
		degraded: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "zentri_intent_degraded_total",
			Help: "Intent checks that fell back because a model step failed, by step.",
		}, []string{"step"}),
		deliveries: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "zentri_slack_deliveries_total",
			Help: "Slack delivery acknowledgements and expiries: delivered, retried, dead.",
		}, []string{"outcome"}),
		pruned: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "zentri_slack_deliveries_pruned_total",
			Help: "Slack delivery rows the retention prune deleted for being older than 30 days.",
		}),
	}
	m.reg.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
		m.httpRequests, m.httpDuration, m.claims, m.abandoned, m.rateLimited, m.intents, m.degraded,
	)
	m.reg.MustRegister(m.deliveries, m.pruned)
	return m
}

// Handler serves the metrics in the Prometheus text format.
func (m *Metrics) Handler() http.Handler {
	if m == nil {
		return http.NotFoundHandler()
	}
	return promhttp.HandlerFor(m.reg, promhttp.HandlerOpts{Registry: m.reg})
}

// ObserveHTTP records one finished request.
func (m *Metrics) ObserveHTTP(route, method string, code int, d time.Duration) {
	if m == nil {
		return
	}
	m.httpRequests.WithLabelValues(route, method, strconv.Itoa(code)).Inc()
	m.httpDuration.WithLabelValues(route, method).Observe(d.Seconds())
}

// Claims adds n to the count for a claim outcome.
func (m *Metrics) Claims(outcome string, n int) {
	if m == nil || n == 0 {
		return
	}
	m.claims.WithLabelValues(outcome).Add(float64(n))
}

// SessionAbandoned counts one session the sweeper abandoned.
func (m *Metrics) SessionAbandoned() {
	if m == nil {
		return
	}
	m.abandoned.Inc()
}

// RateLimited counts one rejected request.
func (m *Metrics) RateLimited(limiter string) {
	if m == nil {
		return
	}
	m.rateLimited.WithLabelValues(limiter).Inc()
}

// IntentRegistered counts one registered intent. Resolution is "none" for a
// new intent.
func (m *Metrics) IntentRegistered(class, resolution string) {
	if m == nil {
		return
	}
	if resolution == "" {
		resolution = "none"
	}
	m.intents.WithLabelValues(class, resolution).Inc()
}

// IntentDegraded counts one check whose model step failed.
func (m *Metrics) IntentDegraded(step string) {
	if m == nil {
		return
	}
	m.degraded.WithLabelValues(step).Inc()
}

// SlackDelivery counts n Slack deliveries that reached an outcome.
func (m *Metrics) SlackDelivery(outcome string, n int) {
	if m == nil || n == 0 {
		return
	}
	m.deliveries.WithLabelValues(outcome).Add(float64(n))
}

// SlackDeliveriesPruned counts n Slack delivery rows the retention prune
// deleted.
func (m *Metrics) SlackDeliveriesPruned(n int64) {
	if m == nil || n == 0 {
		return
	}
	m.pruned.Add(float64(n))
}
