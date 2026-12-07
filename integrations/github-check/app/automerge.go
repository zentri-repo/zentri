// SPDX-License-Identifier: Apache-2.0

package app

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// budgetMetric is a budget's metric name as the coordinator stores it
// (ADR-0022, 4). Only such a name goes into the table unescaped.
var budgetMetric = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,63}$`)

// maxBudgetRows caps the budget table. A project holds at most 50.
const maxBudgetRows = 50

// automergeRun turns the eligibility verdict into a check run. Every word
// is the App's own: the coordinator's values appear only as validated
// names and numbers in the summary, or inside a code block in the text.
func automergeRun(res AutomergeResult) CheckRun {
	run := CheckRun{Conclusion: res.Conclusion}
	var b strings.Builder
	if res.Conclusion == Success {
		run.Title = "Eligible for auto-merge"
		b.WriteString("Every auto-merge rule passed (ADR-0022). If the repository allows it, GitHub may merge this pull request without a review.")
	} else {
		n := len(res.Reasons) + max(res.ReasonsOmitted, 0)
		run.Title = fmt.Sprintf("Not eligible for auto-merge: %d reasons", n)
		if n == 1 {
			run.Title = "Not eligible for auto-merge: 1 reason"
		}
		b.WriteString("A person reviews and merges this pull request. The details list each rule it failed.")
	}
	fmt.Fprintf(&b, "\n\nMerge check: %s. Risk: %s.", conclusionWord(res.MergeCheck), riskWord(res.Risk))
	if res.SessionID != nil && *res.SessionID != "" {
		b.WriteString(" Session: " + escapeMarkdown(cleanLine(*res.SessionID, 64)) + ".")
	}
	if len(res.Budgets) > 0 {
		b.WriteString("\n\n| Budget | Limit | Worst reported | |\n|---|---|---|---|\n")
		for i, r := range res.Budgets {
			if i == maxBudgetRows {
				fmt.Fprintf(&b, "\n%d more budgets not listed.\n", len(res.Budgets)-i)
				break
			}
			metric := "(invalid name)"
			if budgetMetric.MatchString(r.Metric) {
				metric = "`" + r.Metric + "`"
			}
			limit := "max " + number(r.Max)
			if r.Min != nil {
				limit = "min " + number(r.Min)
			}
			mark := "fail"
			if r.Pass {
				mark = "pass"
			}
			fmt.Fprintf(&b, "| %s | %s | %s | %s |\n", metric, limit, number(r.Value), mark)
		}
	}
	run.Summary = b.String()
	run.Text = reasonsText(res.Reasons, res.ReasonsOmitted)
	return run
}

func conclusionWord(c Conclusion) string {
	switch c {
	case Success:
		return "passed"
	case Failure:
		return "failed"
	}
	return "unknown"
}

func riskWord(r string) string {
	switch r {
	case "low", "high":
		return r
	case "":
		return "none, no session"
	}
	return "unknown"
}

// number prints a finite value, or "none".
func number(v *float64) string {
	if v == nil || math.IsNaN(*v) || math.IsInf(*v, 0) {
		return "none"
	}
	return strconv.FormatFloat(*v, 'g', -1, 64)
}

// reasonsText lists the failed rules in a code block, so a path renders as
// written and cannot inject Markdown.
func reasonsText(reasons []AutomergeReason, omitted int) string {
	if len(reasons) == 0 && omitted <= 0 {
		return ""
	}
	var lines strings.Builder
	for i, r := range reasons {
		if i > 0 {
			lines.WriteByte('\n')
		}
		lines.WriteString(cleanLine(r.Rule, 64))
		if r.Path != nil {
			lines.WriteString(" " + cleanLine(*r.Path, 4096))
		}
		if r.Metric != "" {
			lines.WriteString(" metric " + cleanLine(r.Metric, 64))
		}
		lines.WriteString(": " + cleanLine(r.Detail, 512))
	}
	if omitted > 0 {
		if len(reasons) > 0 {
			lines.WriteByte('\n')
		}
		fmt.Fprintf(&lines, "%d more reasons not listed.", omitted)
	}
	return codeBlock(lines.String())
}
