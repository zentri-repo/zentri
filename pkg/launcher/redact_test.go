// SPDX-License-Identifier: Apache-2.0

package launcher

import "testing"

func TestRedactTokens(t *testing.T) {
	cases := map[string]string{
		"Bearer zt_u_FAKE-user-token-not-real ok":   "Bearer [REDACTED] ok",
		"zt_s_FAKE_session_x,zt_a_FAKEagentnotreal": "[REDACTED],[REDACTED]",
		"code ztinv_FAKE-invite-not-real":           "code [REDACTED]",
		"zt_i_FAKEintegrationtoken/x":               "[REDACTED]/x",
		"zt_u_short and zt_x_FAKE-other-prefix":     "zt_u_short and zt_x_FAKE-other-prefix",
		"no secret here":                            "no secret here",
	}
	for in, want := range cases {
		if got := RedactTokens(in); got != want {
			t.Errorf("RedactTokens(%q) = %q, want %q", in, got, want)
		}
	}
}
