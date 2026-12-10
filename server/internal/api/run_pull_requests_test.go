// SPDX-License-Identifier: Apache-2.0

package api

import (
	"strings"
	"testing"

	"zentri.dev/zentri/server/internal/report"
)

func TestPRTitle(t *testing.T) {
	long := strings.Repeat("word ", 40)
	cases := map[string]struct {
		intent *report.Intent
		plan   *report.Plan
		want   string
	}{
		"summary":                {&report.Intent{Summary: "Rotate the\nwebhook keys"}, nil, "Rotate the webhook keys"},
		"ticket in front":        {&report.Intent{Summary: "add retry to uploader", TicketRef: "LED-512"}, nil, "LED-512: add retry to uploader"},
		"ticket already named":   {&report.Intent{Summary: "fix led-512 retry", TicketRef: "LED-512"}, nil, "fix led-512 retry"},
		"summary redacted":       {&report.Intent{Summary: "set token=" + strings.Repeat("Q7", 8) + " in ci"}, nil, "set token=[REDACTED:assignment] in ci"},
		"plan first line":        {&report.Intent{}, &report.Plan{Summary: "  Fix the retry loop\nthen the docs"}, "Fix the retry loop"},
		"plan with ticket":       {&report.Intent{TicketRef: "OPS-7"}, &report.Plan{Summary: "Fix the retry loop"}, "OPS-7: Fix the retry loop"},
		"summary beats plan":     {&report.Intent{Summary: "from intent"}, &report.Plan{Summary: "from plan"}, "from intent"},
		"neither":                {&report.Intent{TicketRef: "OPS-7"}, nil, "zentri/run-1"},
		"plan after blank line":  {nil, &report.Plan{Summary: " \n x"}, "x"},
		"blank plan":             {nil, &report.Plan{Summary: " \n "}, "zentri/run-1"},
		"bidi and control chars": {&report.Intent{Summary: "a\u202eb\tc"}, nil, "ab c"},
		"ticket counts to limit": {&report.Intent{Summary: long, TicketRef: "LED-512"}, nil, oneLineCut("LED-512: " + strings.TrimSpace(long))},
	}
	for name, tc := range cases {
		got := prTitle(report.Report{Intent: tc.intent, Plan: tc.plan}, "zentri/run-1")
		if got != tc.want {
			t.Errorf("%s: got %q, want %q", name, got, tc.want)
		}
		if n := len([]rune(got)); n > maxPRTitle {
			t.Errorf("%s: %d runes", name, n)
		}
	}
}

func oneLineCut(s string) string {
	r := []rune(s)
	return string(r[:maxPRTitle-1]) + "…"
}
