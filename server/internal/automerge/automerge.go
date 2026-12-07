// SPDX-License-Identifier: Apache-2.0

// Package automerge decides whether a pull request may merge without a
// person, as the second check zentri/automerge-eligible (ADR-0022). The
// check only answers. GitHub's native auto-merge performs the merge, and
// Zentri never holds merge rights.
//
// Decide is pure. Service loads what it reads.
package automerge

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/mergecheck"
)

// Limits.
const (
	// MaxBudgets bounds the budgets of one project.
	MaxBudgets = 50
	// MaxMetricsPerReport bounds the values in one report call.
	MaxMetricsPerReport = 100
	// MaxResultsPerCommit bounds the values stored for one commit, so a
	// leaked token cannot grow the table without end.
	MaxResultsPerCommit = 1000
	// MaxReasons bounds the reasons a verdict lists.
	MaxReasons = 100
)

// BudgetsFile is the file a team keeps its budgets in. A lead pushes it to
// the coordinator with zt automerge budgets. A pull request that changes
// it is never eligible, since it could loosen its own budgets.
const BudgetsFile = "zentri.budgets.yml"

var metricName = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,63}$`)

// Budget is one limit on one metric. Exactly one of Max and Min is set.
type Budget struct {
	Metric string   `json:"metric" yaml:"metric"`
	Max    *float64 `json:"max,omitempty" yaml:"max,omitempty"`
	Min    *float64 `json:"min,omitempty" yaml:"min,omitempty"`
}

// ValidateBudgets checks a project's budgets. Errors name the budget by
// index and never echo a value.
func ValidateBudgets(bs []Budget) error {
	if len(bs) > MaxBudgets {
		return fmt.Errorf("budgets: at most %d", MaxBudgets)
	}
	seen := map[string]bool{}
	for i, b := range bs {
		if err := CheckMetric(b.Metric); err != nil {
			return fmt.Errorf("budgets[%d].metric: %w", i, err)
		}
		if seen[b.Metric] {
			return fmt.Errorf("budgets[%d].metric: named twice", i)
		}
		seen[b.Metric] = true
		if (b.Max == nil) == (b.Min == nil) {
			return fmt.Errorf("budgets[%d]: want exactly one of max and min", i)
		}
		for _, v := range []*float64{b.Max, b.Min} {
			if v != nil && !finite(*v) {
				return fmt.Errorf("budgets[%d]: want a finite number", i)
			}
		}
	}
	return nil
}

// CheckMetric accepts a metric name: lowercase letters, digits, dots,
// dashes and underscores, at most 64 bytes, starting with a letter or
// digit. The names are safe to print in a public check run.
func CheckMetric(name string) error {
	if !metricName.MatchString(name) {
		return errors.New("want 1 to 64 of a-z, 0-9, '.', '_', '-', starting with a letter or digit")
	}
	return nil
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

// Metric is one value CI reported.
type Metric struct {
	Name  string  `json:"name"`
	Value float64 `json:"value"`
}

// ValidateMetrics checks one report's values.
func ValidateMetrics(ms []Metric) error {
	if len(ms) == 0 {
		return errors.New("metrics: required")
	}
	if len(ms) > MaxMetricsPerReport {
		return fmt.Errorf("metrics: at most %d", MaxMetricsPerReport)
	}
	for i, m := range ms {
		if err := CheckMetric(m.Name); err != nil {
			return fmt.Errorf("metrics[%d].name: %w", i, err)
		}
		if !finite(m.Value) {
			return fmt.Errorf("metrics[%d].value: want a finite number", i)
		}
	}
	return nil
}

// Worst returns the worst reported value of each metric for the budgets
// that name it: the highest for a max budget, the lowest for a min one. A
// signal that says worse always wins over one that says better.
func Worst(bs []Budget, ms []Metric) map[string]float64 {
	kind := map[string]bool{} // metric -> is a max budget
	for _, b := range bs {
		kind[b.Metric] = b.Max != nil
	}
	out := map[string]float64{}
	for _, m := range ms {
		isMax, ok := kind[m.Name]
		if !ok {
			continue
		}
		cur, seen := out[m.Name]
		if !seen || (isMax && m.Value > cur) || (!isMax && m.Value < cur) {
			out[m.Name] = m.Value
		}
	}
	return out
}

// ProtectedPath reports whether a changed path can change how the check
// itself is judged, or how agents work: the budgets file, CI configuration
// that reports the metrics, or a skill (ADR-0023). A pull request that
// touches one is never eligible, so a person reviews every skill change.
func ProtectedPath(p string) bool {
	k := strings.ToLower(strings.TrimPrefix(strings.ReplaceAll(p, `\`, "/"), "./"))
	if k == BudgetsFile {
		return true
	}
	for _, dir := range []string{".github", "zentri/skills", "adapters/skills"} {
		if k == dir || strings.HasPrefix(k, dir+"/") {
			return true
		}
	}
	return false
}

// Session is what the check reads about the branch's session, from its
// pull request report (ADR-0020).
type Session struct {
	ID   uuid.UUID
	Risk domain.Risk
	// HighDecisions counts the session's high-risk decisions, in any
	// status. An accepted one still needs a person to merge.
	HighDecisions int
	// Overlaps counts the overlap notices the session got.
	Overlaps int
	// Attention counts what the report says to settle before merging.
	Attention int
}

// Facts are what a verdict reads.
type Facts struct {
	Enabled    bool
	Budgets    []Budget
	MergeCheck mergecheck.Verdict
	// Session is nil when the branch names no single session.
	Session *Session
	// Files are the changed paths as sent.
	Files []string
	// Results are every value reported for the head commit.
	Results []Metric
}

// Rule names why a pull request is not eligible.
type Rule string

// Rules (ADR-0022).
const (
	RuleDisabled       Rule = "disabled"
	RuleMergeCheck     Rule = "merge_check"
	RuleSession        Rule = "session"
	RuleRisk           Rule = "risk"
	RuleDecision       Rule = "decision"
	RuleOverlap        Rule = "overlap"
	RuleAttention      Rule = "attention"
	RuleProtectedPath  Rule = "protected_path"
	RuleBudgetMissing  Rule = "budget_missing"
	RuleBudgetExceeded Rule = "budget_exceeded"
)

// Reason is one reason a pull request is not eligible. Detail is worded by
// the coordinator and holds no agent or outside text, since a check run
// can be public.
type Reason struct {
	Rule   Rule    `json:"rule"`
	Detail string  `json:"detail"`
	Path   *string `json:"path,omitempty"`
	Metric string  `json:"metric,omitempty"`
}

// Verdict is the answer to an eligibility check.
type Verdict struct {
	Conclusion mergecheck.Conclusion `json:"conclusion"`
	// Summary is Markdown, at most mergecheck.MaxSummaryBytes.
	Summary   string     `json:"summary"`
	SessionID *uuid.UUID `json:"session_id"`
	// MergeCheck is the merge check's own conclusion.
	MergeCheck mergecheck.Conclusion `json:"merge_check"`
	// Risk is the report's label, or empty without a session.
	Risk    domain.Risk `json:"risk,omitempty"`
	Reasons []Reason    `json:"reasons"`
	// ReasonsOmitted counts the reasons left out of Reasons.
	ReasonsOmitted int `json:"reasons_omitted"`
	// Budgets lists each budget with the worst value reported, in the
	// project's order.
	Budgets []BudgetResult `json:"budgets"`
}

// BudgetResult is one budget as the verdict judged it.
type BudgetResult struct {
	Budget
	// Value is the worst reported value, or nil when none was reported.
	Value *float64 `json:"value"`
	Pass  bool     `json:"pass"`
}

// Decide applies ADR-0022. A pull request is eligible only when every one
// of these holds, and no single signal can outvote another:
//   - the check is enabled for the project;
//   - the merge check passes, on a session branch, so every edited file
//     was claimed;
//   - the session's report says risk low, it has no high-risk decision in
//     any status, no overlap notice, and nothing left to settle;
//   - no changed path is the budgets file or CI configuration;
//   - every budget has a reported value for the head commit, and the
//     worst one passes.
func Decide(f Facts) Verdict {
	var rs []Reason
	add := func(r Reason) { rs = append(rs, r) }
	if !f.Enabled {
		add(Reason{Rule: RuleDisabled, Detail: "Auto-merge eligibility is off for this project. A lead turns it on with `zt automerge enable`."})
	}
	if f.MergeCheck.Conclusion != mergecheck.Success {
		add(Reason{Rule: RuleMergeCheck, Detail: fmt.Sprintf("The merge check failed with %d %s.",
			len(f.MergeCheck.Findings)+f.MergeCheck.FindingsOmitted, plural(len(f.MergeCheck.Findings)+f.MergeCheck.FindingsOmitted, "finding", "findings"))})
	}
	s := f.Session
	if s == nil {
		add(Reason{Rule: RuleSession, Detail: "The branch is not the branch of one Zentri session, so nothing shows that every edited file was claimed."})
	} else {
		if s.Risk != domain.RiskLow {
			add(Reason{Rule: RuleRisk, Detail: "The session's report is labelled `risk: high`."})
		}
		if s.HighDecisions > 0 {
			add(Reason{Rule: RuleDecision, Detail: fmt.Sprintf("The session has %d high-risk %s. A person merges those.", s.HighDecisions, plural(s.HighDecisions, "decision", "decisions"))})
		}
		if s.Overlaps > 0 {
			add(Reason{Rule: RuleOverlap, Detail: fmt.Sprintf("The session got %d overlap %s.", s.Overlaps, plural(s.Overlaps, "notice", "notices"))})
		}
		if s.Attention > 0 {
			add(Reason{Rule: RuleAttention, Detail: fmt.Sprintf("The report lists %d %s to settle before merging.", s.Attention, plural(s.Attention, "item", "items"))})
		}
	}
	for _, p := range f.Files {
		if ProtectedPath(p) {
			add(Reason{Rule: RuleProtectedPath, Path: &p, Detail: "The pull request changes the budgets file or CI configuration, which decide this check."})
		}
	}

	worst := Worst(f.Budgets, f.Results)
	results := make([]BudgetResult, 0, len(f.Budgets))
	for _, b := range f.Budgets {
		r := BudgetResult{Budget: b}
		v, ok := worst[b.Metric]
		if ok {
			r.Value = &v
			r.Pass = (b.Max == nil || v <= *b.Max) && (b.Min == nil || v >= *b.Min)
		}
		switch {
		case !ok:
			add(Reason{Rule: RuleBudgetMissing, Metric: b.Metric, Detail: fmt.Sprintf("No value of `%s` was reported for this commit.", b.Metric)})
		case !r.Pass:
			add(Reason{Rule: RuleBudgetExceeded, Metric: b.Metric, Detail: fmt.Sprintf("`%s` is %s, %s.", b.Metric, num(v), limit(b))})
		}
		results = append(results, r)
	}

	v := Verdict{Conclusion: mergecheck.Success, MergeCheck: f.MergeCheck.Conclusion, Reasons: rs, Budgets: results}
	if s != nil {
		v.SessionID, v.Risk = &s.ID, s.Risk
	}
	if len(rs) > 0 {
		v.Conclusion = mergecheck.Failure
	}
	if len(rs) > MaxReasons {
		v.Reasons, v.ReasonsOmitted = rs[:MaxReasons:MaxReasons], len(rs)-MaxReasons
	}
	if v.Reasons == nil {
		v.Reasons = []Reason{}
	}
	v.Summary = summary(v, rs)
	return v
}

// Rules returns the distinct rules of a verdict, sorted, for the audit row.
func (v Verdict) Rules() []string {
	out := []string{}
	for _, r := range v.Reasons {
		if !slices.Contains(out, string(r.Rule)) {
			out = append(out, string(r.Rule))
		}
	}
	slices.Sort(out)
	return out
}

func limit(b Budget) string {
	if b.Max != nil {
		return "over its max of " + num(*b.Max)
	}
	return "under its min of " + num(*b.Min)
}

func num(v float64) string { return strconv.FormatFloat(v, 'g', -1, 64) }

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func summary(v Verdict, rs []Reason) string {
	var b strings.Builder
	if v.Conclusion == mergecheck.Success {
		b.WriteString("**Zentri: eligible for auto-merge.**\n\n")
	} else {
		b.WriteString("**Zentri: not eligible for auto-merge.** A person reviews and merges this pull request.\n\n")
	}
	if len(v.Budgets) > 0 {
		b.WriteString("| Budget | Limit | Worst reported | |\n|---|---|---|---|\n")
		for _, r := range v.Budgets {
			lim := "max " + numPtr(r.Max)
			if r.Min != nil {
				lim = "min " + numPtr(r.Min)
			}
			val, mark := "none", "fail"
			if r.Value != nil {
				val = num(*r.Value)
			}
			if r.Pass {
				mark = "pass"
			}
			fmt.Fprintf(&b, "| `%s` | %s | %s | %s |\n", r.Metric, lim, val, mark)
		}
		b.WriteString("\n")
	}
	const tailRoom = 64
	for i, r := range rs {
		line := "- **" + string(r.Rule) + "**"
		if r.Path != nil {
			line += " " + codeSpan(*r.Path)
		}
		line += ": " + r.Detail
		if b.Len()+len(line)+1+tailRoom > mergecheck.MaxSummaryBytes {
			n := len(rs) - i
			fmt.Fprintf(&b, "\n%d more %s not listed.\n", n, plural(n, "reason is", "reasons are"))
			break
		}
		b.WriteString(line)
		b.WriteString("\n")
	}
	return b.String()
}

func numPtr(v *float64) string {
	if v == nil {
		return ""
	}
	return num(*v)
}

// codeSpan renders an untrusted path literally, as the merge check does.
func codeSpan(s string) string {
	longest, run := 0, 0
	for _, r := range s {
		if r == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	fence := strings.Repeat("`", longest+1)
	if strings.HasPrefix(s, "`") || strings.HasSuffix(s, "`") || strings.HasPrefix(s, " ") || strings.HasSuffix(s, " ") {
		s = " " + s + " "
	}
	return fence + s + fence
}
