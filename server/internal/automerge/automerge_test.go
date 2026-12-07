// SPDX-License-Identifier: Apache-2.0

package automerge

import (
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/mergecheck"
)

func f64(v float64) *float64 { return &v }

// eligible returns facts that pass every rule.
func eligible() Facts {
	return Facts{
		Enabled:    true,
		Budgets:    []Budget{{Metric: "bundle_kb", Max: f64(250)}, {Metric: "coverage_pct", Min: f64(80)}},
		MergeCheck: mergecheck.Verdict{Conclusion: mergecheck.Success, Findings: []mergecheck.Finding{}},
		Session:    &Session{ID: uuid.New(), Risk: domain.RiskLow},
		Files:      []string{"web/app.ts"},
		Results:    []Metric{{"bundle_kb", 240}, {"coverage_pct", 81}},
	}
}

func rules(v Verdict) []string { return v.Rules() }

func TestDecideEligible(t *testing.T) {
	v := Decide(eligible())
	if v.Conclusion != mergecheck.Success || len(v.Reasons) != 0 {
		t.Fatalf("verdict = %+v", v)
	}
	if !strings.HasPrefix(v.Summary, "**Zentri: eligible for auto-merge.**") || !strings.Contains(v.Summary, "| `bundle_kb` | max 250 | 240 | pass |") {
		t.Errorf("summary = %q", v.Summary)
	}
	if v.SessionID == nil || v.Risk != domain.RiskLow || len(v.Budgets) != 2 || !v.Budgets[0].Pass {
		t.Errorf("verdict = %+v", v)
	}
}

// Each rule fails the check on its own, and none can be outvoted by the
// others passing (ADR-0022).
func TestDecideEachRuleFails(t *testing.T) {
	cases := map[string]struct {
		change func(*Facts)
		want   []string
	}{
		"off":              {func(f *Facts) { f.Enabled = false }, []string{"disabled"}},
		"merge check":      {func(f *Facts) { f.MergeCheck.Conclusion = mergecheck.Failure }, []string{"merge_check"}},
		"no session":       {func(f *Facts) { f.Session = nil }, []string{"session"}},
		"high risk":        {func(f *Facts) { f.Session.Risk = domain.RiskHigh }, []string{"risk"}},
		"accepted high":    {func(f *Facts) { f.Session.HighDecisions = 1 }, []string{"decision"}},
		"overlap":          {func(f *Facts) { f.Session.Overlaps = 2 }, []string{"overlap"}},
		"attention":        {func(f *Facts) { f.Session.Attention = 1 }, []string{"attention"}},
		"budgets file":     {func(f *Facts) { f.Files = append(f.Files, "zentri.budgets.yml") }, []string{"protected_path"}},
		"workflow":         {func(f *Facts) { f.Files = append(f.Files, ".github/workflows/ci.yml") }, []string{"protected_path"}},
		"missing value":    {func(f *Facts) { f.Results = f.Results[:1] }, []string{"budget_missing"}},
		"over max":         {func(f *Facts) { f.Results[0].Value = 251 }, []string{"budget_exceeded"}},
		"under min":        {func(f *Facts) { f.Results[1].Value = 79.9 }, []string{"budget_exceeded"}},
		"worse report won": {func(f *Facts) { f.Results = append(f.Results, Metric{"bundle_kb", 300}) }, []string{"budget_exceeded"}},
		"all at once": {func(f *Facts) {
			f.Enabled, f.Session, f.Results = false, nil, nil
		}, []string{"budget_missing", "disabled", "session"}},
	}
	for name, c := range cases {
		f := eligible()
		f.Results = slices.Clone(f.Results)
		c.change(&f)
		v := Decide(f)
		if v.Conclusion != mergecheck.Failure || !slices.Equal(rules(v), c.want) {
			t.Errorf("%s: %s %v, want failure %v", name, v.Conclusion, rules(v), c.want)
		}
		if !strings.HasPrefix(v.Summary, "**Zentri: not eligible for auto-merge.**") {
			t.Errorf("%s: summary = %q", name, v.Summary)
		}
	}
}

// A later, better value never replaces a worse one, in either direction.
func TestWorst(t *testing.T) {
	bs := []Budget{{Metric: "p95_ms", Max: f64(100)}, {Metric: "cov", Min: f64(80)}}
	got := Worst(bs, []Metric{{"p95_ms", 120}, {"p95_ms", 90}, {"cov", 70}, {"cov", 95}, {"other", 1}})
	if got["p95_ms"] != 120 || got["cov"] != 70 || len(got) != 2 {
		t.Fatalf("worst = %v", got)
	}
}

func TestValidateBudgets(t *testing.T) {
	if err := ValidateBudgets([]Budget{{Metric: "a.b-c_1", Max: f64(1)}, {Metric: "x", Min: f64(-3)}}); err != nil {
		t.Fatal(err)
	}
	for name, bs := range map[string][]Budget{
		"both":      {{Metric: "a", Max: f64(1), Min: f64(0)}},
		"neither":   {{Metric: "a"}},
		"twice":     {{Metric: "a", Max: f64(1)}, {Metric: "a", Min: f64(0)}},
		"bad name":  {{Metric: "A b", Max: f64(1)}},
		"backtick":  {{Metric: "a`b", Max: f64(1)}},
		"nan":       {{Metric: "a", Max: f64(math.NaN())}},
		"infinity":  {{Metric: "a", Min: f64(math.Inf(-1))}},
		"too many":  slices.Repeat([]Budget{{Metric: "a", Max: f64(1)}}, MaxBudgets+1),
		"long name": {{Metric: strings.Repeat("a", 65), Max: f64(1)}},
	} {
		if ValidateBudgets(bs) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestValidateMetrics(t *testing.T) {
	if err := ValidateMetrics([]Metric{{"a", 1.5}}); err != nil {
		t.Fatal(err)
	}
	for name, ms := range map[string][]Metric{
		"empty":    {},
		"nan":      {{"a", math.NaN()}},
		"bad name": {{"-a", 1}},
		"too many": slices.Repeat([]Metric{{"a", 1}}, MaxMetricsPerReport+1),
	} {
		if ValidateMetrics(ms) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestProtectedPath(t *testing.T) {
	for _, p := range []string{"zentri.budgets.yml", "ZENTRI.budgets.yml", "./zentri.budgets.yml", ".github/workflows/ci.yml", `.github\CODEOWNERS`, ".GitHub/x",
		"zentri/skills/zentri-plan/SKILL.md", "./Zentri/Skills/x/SKILL.md", `zentri\skills\a\SKILL.md`, "zentri/skills",
		"adapters/skills/zentri-review/SKILL.md", "adapters/skills"} {
		if !ProtectedPath(p) {
			t.Errorf("%q not protected", p)
		}
	}
	for _, p := range []string{"docs/zentri.budgets.yml", "github/x", "src/.github.go",
		"zentri/skillset/x", "docs/zentri/skills/x", "adapters/skill.go", "zentri/kit.go"} {
		if ProtectedPath(p) {
			t.Errorf("%q protected", p)
		}
	}
}

// The summary prints paths as code spans and never lets one break out.
func TestSummaryEscapesPaths(t *testing.T) {
	f := eligible()
	f.Files = []string{".github/<img src=x>`@team`"}
	v := Decide(f)
	if !strings.Contains(v.Summary, "`` .github/<img src=x>`@team` ``") {
		t.Errorf("summary = %q", v.Summary)
	}
}

func TestReasonsAreBounded(t *testing.T) {
	f := eligible()
	for range MaxReasons + 5 {
		f.Files = append(f.Files, ".github/"+strings.Repeat("x", 900)+uuid.NewString())
	}
	v := Decide(f)
	if len(v.Reasons) != MaxReasons || v.ReasonsOmitted != 5 || len(v.Summary) > mergecheck.MaxSummaryBytes {
		t.Errorf("reasons %d, omitted %d, summary %d bytes", len(v.Reasons), v.ReasonsOmitted, len(v.Summary))
	}
}
