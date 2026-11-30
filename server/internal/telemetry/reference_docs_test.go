// SPDX-License-Identifier: Apache-2.0

package telemetry

import (
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"

	"zentri.dev/zentri/internal/refdoc"
)

// TestReferenceDocsMetrics generates the metrics reference from what the
// coordinator's registry gathers.
func TestReferenceDocsMetrics(t *testing.T) {
	m := NewMetrics()
	ours := []prometheus.Collector{m.httpRequests, m.httpDuration, m.claims, m.abandoned, m.rateLimited, m.intents, m.degraded, m.deliveries, m.pruned}
	// A vector with no children gathers nothing, so a collector missing
	// from ours would drop off the page unseen.
	collector, registry := reflect.TypeFor[prometheus.Collector](), reflect.TypeFor[*prometheus.Registry]()
	typ := reflect.TypeFor[Metrics]()
	fields := 0
	for i := range typ.NumField() {
		if ft := typ.Field(i).Type; ft != registry && ft.Implements(collector) {
			fields++
		}
	}
	if fields != len(ours) {
		t.Fatalf("Metrics has %d collector fields, but the test lists %d; add the new one to ours", fields, len(ours))
	}
	for _, c := range ours {
		child(t, c)
	}
	families, err := m.reg.Gather() // sorted by name
	if err != nil {
		t.Fatal(err)
	}

	var rows [][]string
	var histograms strings.Builder
	for _, f := range families {
		name := f.GetName()
		if strings.HasPrefix(name, "go_") || strings.HasPrefix(name, "process_") {
			continue
		}
		var labels []string
		for _, l := range f.GetMetric()[0].GetLabel() {
			labels = append(labels, refdoc.Code(l.GetName()))
		}
		if len(labels) == 0 {
			labels = []string{"none"}
		}
		kind := strings.ToLower(f.GetType().String())
		rows = append(rows, []string{refdoc.Code(name), kind, strings.Join(labels, ", "), refdoc.Cell(f.GetHelp())})
		if h := f.GetMetric()[0].GetHistogram(); h != nil {
			var bounds []string
			for _, b := range h.GetBucket() {
				bounds = append(bounds, strconv.FormatFloat(b.GetUpperBound(), 'g', -1, 64))
			}
			histograms.WriteString("- " + refdoc.Code(name) + ": " + strings.Join(bounds, ", ") + ", and `+Inf`.\n")
		}
	}
	if len(rows) != len(ours) {
		t.Fatalf("the registry gathers %d coordinator metrics, but the test lists %d collectors", len(rows), len(ours))
	}

	var b strings.Builder
	b.WriteString("`zentri-server serve` exports these metrics at `GET /metrics` in the Prometheus text format. " +
		"The endpoint is public when the coordinator listens on a loopback address and needs a token otherwise; " +
		"see the [HTTP API](/reference/http-api/).\n\n")
	b.WriteString("The registry also holds the standard Go runtime (`go_`) and process (`process_`) metrics from client_golang. " +
		"They vary by Go version and operating system, so this page leaves them out.\n\n")
	b.WriteString(refdoc.Table([]string{"Metric", "Type", "Labels", "Help"}, rows))
	if histograms.Len() > 0 {
		b.WriteString("\nA histogram also exports `_bucket`, `_sum` and `_count` series. The bucket upper bounds are:\n\n")
		b.WriteString(histograms.String())
	}
	refdoc.Check(t, refdoc.Page{
		File:        "metrics.md",
		Title:       "Metrics",
		Description: "Every Prometheus metric the coordinator exports, generated from the registry.",
		Order:       7,
		Body:        b.String(),
	})
}

// child gives a vector one child with placeholder label values, so the
// registry gathers it. It finds the label count by trying each in turn.
func child(t *testing.T, c prometheus.Collector) {
	t.Helper()
	var vec *prometheus.MetricVec
	switch c := c.(type) {
	case *prometheus.CounterVec:
		vec = c.MetricVec
	case *prometheus.GaugeVec:
		vec = c.MetricVec
	case *prometheus.HistogramVec:
		vec = c.MetricVec
	case *prometheus.SummaryVec:
		vec = c.MetricVec
	default:
		return
	}
	for n := 1; n <= 10; n++ {
		if _, err := vec.GetMetricWithLabelValues(slices.Repeat([]string{"x"}, n)...); err == nil {
			return
		}
	}
	t.Fatalf("no label count up to 10 fits the %T", c)
}
