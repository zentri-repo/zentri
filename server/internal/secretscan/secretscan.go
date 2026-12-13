// SPDX-License-Identifier: Apache-2.0

// Package secretscan redacts credentials from text that an agent sends to
// the coordinator for other sessions to read, such as notes (threat T18).
// It matches known credential shapes only. It cannot find a secret that
// looks like ordinary text, so it narrows a leak and never proves there was
// none.
package secretscan

import (
	"regexp"
	"slices"
)

type rule struct {
	kind string
	re   *regexp.Regexp
	// wrap keeps the rule's two submatches around the redaction mark, such as
	// an assignment's key name. A rule without it redacts the whole match.
	wrap bool
}

var rules = []rule{
	{kind: "private_key", re: regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?(?:-----END [A-Z0-9 ]*PRIVATE KEY-----|$)`)},
	{kind: "zentri_token", re: regexp.MustCompile(`\bzt_[usairb]_[0-9A-Za-z]{20,}|\bzt(?:inv|join)_[0-9A-Za-z_-]{8,}`)},
	{kind: "aws_access_key", re: regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`)},
	{kind: "github_token", re: regexp.MustCompile(`\bgh[pousr]_[0-9A-Za-z]{36,255}\b|\bgithub_pat_[0-9A-Za-z_]{22,255}\b`)},
	{kind: "gitlab_token", re: regexp.MustCompile(`\bglpat-[0-9A-Za-z_-]{20,}`)},
	{kind: "slack_token", re: regexp.MustCompile(`\bxox[abprs]-[0-9A-Za-z-]{10,}`)},
	{kind: "stripe_key", re: regexp.MustCompile(`\b[rs]k_(?:live|test)_[0-9A-Za-z]{16,}\b`)},
	{kind: "google_api_key", re: regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}`)},
	{kind: "api_key", re: regexp.MustCompile(`\bsk-[0-9A-Za-z_-]{20,}`)},
	{kind: "jwt", re: regexp.MustCompile(`\beyJ[0-9A-Za-z_-]{8,}\.[0-9A-Za-z_-]{8,}\.[0-9A-Za-z_-]{8,}`)},
	{kind: "url_credentials", re: regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://[^\s:/@]+:)[^\s/@]+(@)`), wrap: true},
	{kind: "bearer", re: regexp.MustCompile(`(?i)(\bbearer\s+)[0-9A-Za-z._~+/-]{16,}=*()`), wrap: true},
	{
		kind: "assignment",
		re:   regexp.MustCompile(`(?i)((?:\b|_)(?:password|passwd|pwd|secret|client[_-]?secret|api[_-]?key|access[_-]?key|auth[_-]?token|token)["']?\s*[:=]\s*["']?)[^\s"'\[][^\s"']{7,}()`),
		wrap: true,
	},
}

// Redact replaces every credential it recognizes in s with
// "[REDACTED:<kind>]" and returns the result with the sorted kinds it found.
// Text with no match comes back unchanged with no kinds.
func Redact(s string) (string, []string) {
	var kinds []string
	for _, r := range rules {
		if !r.re.MatchString(s) {
			continue
		}
		mark := "[REDACTED:" + r.kind + "]"
		if r.wrap {
			mark = "${1}" + mark + "${2}"
		}
		s = r.re.ReplaceAllString(s, mark)
		kinds = append(kinds, r.kind)
	}
	slices.Sort(kinds)
	return s, kinds
}
