// SPDX-License-Identifier: Apache-2.0

package decisions

import (
	"strings"
	"testing"

	"zentri.dev/zentri/server/internal/domain"
)

func valid() Input {
	return Input{Title: "Use Postgres for the queue", Context: "We need a queue.", Decision: "Use a Postgres table.",
		Consequences: "One less service."}
}

func TestCheckRejectsBadInput(t *testing.T) {
	long := strings.Repeat("x", MaxFieldBytes+1)
	for name, mutate := range map[string]func(*Input){
		"no title":         func(in *Input) { in.Title = "" },
		"two-line title":   func(in *Input) { in.Title = "a\nb" },
		"long title":       func(in *Input) { in.Title = strings.Repeat("t", MaxTitleBytes+1) },
		"blank context":    func(in *Input) { in.Context = "  " },
		"no decision":      func(in *Input) { in.Decision = "" },
		"no consequences":  func(in *Input) { in.Consequences = "" },
		"long alternative": func(in *Input) { in.Alternatives = long },
		"bad risk":         func(in *Input) { in.Risk = "medium" },
		"NUL":              func(in *Input) { in.Context = "a\x00b" },
	} {
		in := valid()
		mutate(&in)
		if _, err := check(in); err == nil {
			t.Errorf("%s: check passed", name)
		}
	}
}

// The server raises a low decision that names a risky area and never lowers
// a high one.
func TestRiskFloor(t *testing.T) {
	for _, c := range []struct {
		title, decision string
		stated, want    domain.Risk
		reason          string
	}{
		{"Use Postgres for the queue", "Use a table.", domain.RiskLow, domain.RiskLow, ""},
		{"Rotate API keys monthly", "Rotate them.", domain.RiskLow, domain.RiskHigh, "secrets"},
		{"Queue design", "Add a schema migration for the jobs table.", domain.RiskLow, domain.RiskHigh, "a schema migration"},
		{"Switch login to OIDC", "Use OIDC.", "", domain.RiskHigh, "authentication"},
		{"Purge old rows", "Purge rows older than a year.", domain.RiskLow, domain.RiskHigh, "deleting data"},
		{"Stripe checkout", "Move billing to Stripe.", domain.RiskLow, domain.RiskHigh, "payments"},
		{"Version the public API", "Ship v2.", domain.RiskLow, domain.RiskHigh, "a public API"},
		{"Pick a font", "Use Inter.", domain.RiskHigh, domain.RiskHigh, ""},
		// Words that only contain a risky word do not count.
		{"Author list", "Sort authors by name.", domain.RiskLow, domain.RiskLow, ""},
	} {
		in := valid()
		in.Title, in.Decision, in.Risk = c.title, c.decision, c.stated
		got, err := check(in)
		if err != nil {
			t.Fatalf("%q: %v", c.title, err)
		}
		r := reason(got.reasons, false)
		if got.risk != c.want || !strings.Contains(r, c.reason) || (c.reason == "" && r != "") {
			t.Errorf("%q: risk %s reason %q, want %s %q", c.title, got.risk, r, c.want, c.reason)
		}
	}
}

func TestCheckRedactsSecrets(t *testing.T) {
	in := valid()
	in.Context = "The token is ghp_" + strings.Repeat("a", 36)
	got, err := check(in)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got.context, "ghp_") || len(got.redacted) == 0 {
		t.Errorf("context %q redacted %v", got.context, got.redacted)
	}
}

func TestCheckReview(t *testing.T) {
	if _, _, _, err := checkReview(ReviewInput{Verdict: "maybe"}); err == nil {
		t.Error("bad verdict passed")
	}
	if _, _, _, err := checkReview(ReviewInput{Verdict: domain.VerdictApproved, Comment: strings.Repeat("c", MaxCommentBytes+1)}); err == nil {
		t.Error("long comment passed")
	}
	if v, c, _, err := checkReview(ReviewInput{Verdict: domain.VerdictRejected, Comment: "no"}); err != nil || v != domain.VerdictRejected || c != "no" {
		t.Errorf("review = %s %q %v", v, c, err)
	}
}
