// SPDX-License-Identifier: Apache-2.0

// Package telemetry holds the coordinator's logger, Prometheus metrics, and
// optional OpenTelemetry tracing.
package telemetry

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
)

// NewLogger returns a JSON logger that redacts tokens and invite codes from
// every message and attribute before writing.
func NewLogger(w io.Writer, level slog.Leveler) *slog.Logger {
	return slog.New(slog.NewJSONHandler(w, &slog.HandlerOptions{Level: level, ReplaceAttr: redactAttr}))
}

func redactAttr(_ []string, a slog.Attr) slog.Attr {
	switch a.Value.Kind() {
	case slog.KindString:
		if s := a.Value.String(); ContainsSecret(s) {
			a.Value = slog.StringValue(Redact(s))
		}
	case slog.KindAny:
		a.Value = redactAny(a.Value.Any())
	}
	return a
}

// redactAny turns errors and Stringers into redacted strings. Other values
// pass through unless their JSON form holds a secret, in which case the
// whole value becomes a redacted string.
func redactAny(v any) slog.Value {
	switch x := v.(type) {
	case error:
		return slog.StringValue(Redact(x.Error()))
	case fmt.Stringer:
		return slog.StringValue(Redact(x.String()))
	case []byte:
		return slog.StringValue(Redact(string(x)))
	}
	b, err := json.Marshal(v)
	if err != nil {
		return slog.StringValue(Redact(fmt.Sprint(v)))
	}
	if ContainsSecret(string(b)) {
		return slog.StringValue(Redact(string(b)))
	}
	return slog.AnyValue(v)
}
