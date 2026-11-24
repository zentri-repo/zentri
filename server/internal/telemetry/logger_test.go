// SPDX-License-Identifier: Apache-2.0

package telemetry

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"
)

// Threat T8: tokens never reach the log, wherever they appear in a record.
func TestLoggerRedactsTokens(t *testing.T) {
	secrets := []string{
		"zt_u_0123456789abcdefghijABCDEFGHIJklmnopqrstu",
		"zt_s_ZYXWVUTSRQPONMLKJIHGFEDCBAzyxwvutsrqponml",
		"zt_a_1111111111111111111111111111111111111111111",
		"zt_i_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		"ztinv_bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
	}
	for _, secret := range secrets {
		var buf bytes.Buffer
		log := NewLogger(&buf, slog.LevelDebug)
		log.Info("got header Bearer "+secret,
			"token", secret,
			"err", errors.New("lookup failed for "+secret),
			"detail", map[string]string{"auth": "Bearer " + secret},
			slog.Group("req", "authorization", "Bearer "+secret),
		)
		log.With("token", secret).Warn("with attrs")
		out := buf.String()
		if strings.Contains(out, secret[6:]) {
			t.Fatalf("log output leaks %s:\n%s", secret[:6], out)
		}
		if !strings.Contains(out, Redacted) {
			t.Fatalf("log output has no redaction marker:\n%s", out)
		}
	}
}

func TestRedactKeepsOtherText(t *testing.T) {
	in := "zt_ prefix alone, zt_x_abc, and plain words"
	if got := Redact(in); got != in {
		t.Fatalf("Redact changed text with no token: %q", got)
	}
}
