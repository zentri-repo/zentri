// SPDX-License-Identifier: Apache-2.0

package auth

import (
	"strings"
	"testing"

	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/telemetry"
)

func TestNewTokenFormat(t *testing.T) {
	seen := map[string]bool{}
	for _, kind := range domain.TokenKinds {
		for range 50 {
			sec, err := NewToken(kind)
			if err != nil {
				t.Fatal(err)
			}
			got, ok := TokenKindOf(sec.Value)
			if !ok || got != kind {
				t.Fatalf("TokenKindOf(%s...) = %q, %v", sec.Value[:6], got, ok)
			}
			if seen[sec.Value] {
				t.Fatal("duplicate token")
			}
			seen[sec.Value] = true
			if len(sec.Hash) != 32 || !strings.HasPrefix(sec.Value, sec.DisplayPrefix) {
				t.Fatalf("bad hash or display prefix")
			}
			// The logger's pattern must catch every token we mint.
			if !telemetry.ContainsSecret(sec.Value) || strings.Contains(telemetry.Redact(sec.Value), sec.Value[5:]) {
				t.Fatalf("telemetry.Redact misses %s tokens", kind)
			}
		}
	}
}

func TestInviteCodeFormat(t *testing.T) {
	sec, err := NewInviteCode()
	if err != nil {
		t.Fatal(err)
	}
	if !ValidInviteCode(sec.Value) || !telemetry.ContainsSecret(sec.Value) {
		t.Fatalf("invite code %s... fails its own checks", sec.Value[:8])
	}
	if _, ok := TokenKindOf(sec.Value); ok {
		t.Fatal("an invite code parsed as a bearer token")
	}
}

func TestTokenKindOfRejectsMalformed(t *testing.T) {
	for _, s := range []string{
		"", "zt_u_", "zt_x_" + strings.Repeat("a", 43), "zt_u_" + strings.Repeat("a", 42),
		"zt_u_" + strings.Repeat("a", 44), "zt_u_" + strings.Repeat("-", 43), " zt_u_" + strings.Repeat("a", 43),
	} {
		if _, ok := TokenKindOf(s); ok {
			t.Errorf("TokenKindOf(%q) accepted", s)
		}
	}
}
