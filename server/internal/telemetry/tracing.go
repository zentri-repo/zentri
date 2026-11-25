// SPDX-License-Identifier: Apache-2.0

package telemetry

import (
	"context"
	"net/http"
	"os"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

// Tracing is the optional OpenTelemetry setup.
type Tracing struct {
	provider *sdktrace.TracerProvider
}

// SetupTracing turns on OTLP/HTTP trace export when
// OTEL_EXPORTER_OTLP_ENDPOINT is set. Otherwise it returns a Tracing that
// does nothing. The exporter reads the standard OTEL_* variables itself.
func SetupTracing(ctx context.Context, version string) (*Tracing, error) {
	if os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") == "" {
		return &Tracing{}, nil
	}
	exp, err := otlptracehttp.New(ctx)
	if err != nil {
		return nil, err
	}
	res := resource.NewSchemaless(
		attribute.String("service.name", "zentri-server"),
		attribute.String("service.version", version),
	)
	tp := sdktrace.NewTracerProvider(sdktrace.WithBatcher(exp), sdktrace.WithResource(res))
	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{}))
	return &Tracing{provider: tp}, nil
}

// Enabled reports whether traces are exported.
func (t *Tracing) Enabled() bool { return t != nil && t.provider != nil }

// Wrap adds a server span to every request when tracing is on.
func (t *Tracing) Wrap(h http.Handler) http.Handler {
	if !t.Enabled() {
		return h
	}
	// The span starts before routing, so it is named by method here. The
	// API renames it to "METHOD /pattern" once a route matches, which keeps
	// raw IDs out of span names.
	return otelhttp.NewHandler(h, "zentri-server",
		otelhttp.WithSpanNameFormatter(func(_ string, r *http.Request) string {
			return "HTTP " + r.Method
		}))
}

// Shutdown flushes pending spans.
func (t *Tracing) Shutdown(ctx context.Context) error {
	if !t.Enabled() {
		return nil
	}
	return t.provider.Shutdown(ctx)
}
