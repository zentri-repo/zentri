// SPDX-License-Identifier: Apache-2.0

package decisions

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/secretscan"
)

// Input is a decision as a session proposes it.
type Input struct {
	Title        string      `json:"title"`
	Context      string      `json:"context"`
	Decision     string      `json:"decision"`
	Consequences string      `json:"consequences"`
	Alternatives string      `json:"alternatives,omitempty"`
	Risk         domain.Risk `json:"risk,omitempty"`
	Supersedes   *uuid.UUID  `json:"supersedes,omitempty"`
}

// ReviewInput is a person's verdict on a proposed decision.
type ReviewInput struct {
	Verdict domain.Verdict `json:"verdict"`
	Comment string         `json:"comment,omitempty"`
}

// checked is an Input after validation, the secret scan, and the risk floor.
type checked struct {
	title, context, decision, consequences, alternatives string
	stated, risk                                         domain.Risk
	reasons                                              []string
	supersedes                                           *uuid.UUID
	redacted                                             []string
}

func unprocessable(format string, a ...any) error {
	return apperr.Unprocessable(fmt.Sprintf(format, a...))
}

// text reports whether s is valid UTF-8 with no NUL, and not blank.
func text(s string) bool {
	return utf8.ValidString(s) && strings.IndexByte(s, 0) < 0 && strings.TrimSpace(s) != ""
}

// riskAreas are the subjects that make a decision high risk whatever the
// agent says (ADR-0009, section 4). Each matches whole words, case folded,
// in the title or the decision. This is a floor for a careless agent, not a
// defence against a hostile one.
var riskAreas = []struct {
	name string
	re   *regexp.Regexp
}{
	{"security", regexp.MustCompile(`(?i)\b(security|secure|vulnerab\w*|cve)\b`)},
	{"authentication", regexp.MustCompile(`(?i)\b(auth|authn|authz|authenticat\w*|authoriz\w*|login|log-in|sign-in|oauth\w*|oidc|sso|saml|mfa|2fa|sessions? tokens?)\b`)},
	{"permissions", regexp.MustCompile(`(?i)\b(permissions?|privileges?|access control|acls?|rbac|roles? and grants|grants?)\b`)},
	{"secrets", regexp.MustCompile(`(?i)\b(secrets?|api[ -]?keys?|private keys?)\b`)},
	{"credentials", regexp.MustCompile(`(?i)\b(credentials?|passwords?|passphrases?)\b`)},
	{"encryption", regexp.MustCompile(`(?i)\b(encrypt\w*|decrypt\w*|cipher\w*|crypto\w*|tls|certificates?)\b`)},
	{"a schema migration", regexp.MustCompile(`(?i)\b(migrations?|migrate|schema changes?|alter table|drop (table|column)|add column)\b`)},
	{"deleting data", regexp.MustCompile(`(?i)\b(delet\w* (the |all |user |customer )?data|data (deletion|loss|retention)|purg\w*|drop (the )?data|truncat\w*|wip\w* (the )?data)\b`)},
	{"payments", regexp.MustCompile(`(?i)\b(payments?|billing|invoic\w*|charges?|refunds?|checkout|stripe|paypal|pci)\b`)},
	{"a public API", regexp.MustCompile(`(?i)\b(public api|external api|api contract|breaking change|api version\w*|deprecat\w* (the )?api|webhooks?)\b`)},
}

// riskFloor lists the risky areas title or decision names.
func riskFloor(title, decision string) []string {
	return RiskAreas(title, decision)
}

// RiskAreas lists, in a fixed order, the risky areas any of texts names: the
// keyword floor of ADR-0009, section 4.2. The pull request report applies it
// to a session's plan and paths too.
func RiskAreas(texts ...string) []string {
	var out []string
	for _, a := range riskAreas {
		for _, t := range texts {
			if a.re.MatchString(t) {
				out = append(out, a.name)
				break
			}
		}
	}
	return out
}

// reason renders why the server raised the risk.
func reason(areas []string, supersedesHigh bool) string {
	var parts []string
	if len(areas) > 0 {
		parts = append(parts, "names "+strings.Join(areas, ", "))
	}
	if supersedesHigh {
		parts = append(parts, "supersedes a high-risk decision")
	}
	return strings.Join(parts, "; ")
}

func check(in Input) (checked, error) {
	if in.Risk == "" {
		in.Risk = domain.RiskLow
	}
	field := func(name, v string, required bool) error {
		if (required && len(v) == 0) || len(v) > MaxFieldBytes || (v != "" && !text(v)) {
			return unprocessable("%s must be 1 to %d bytes of text that is not blank", name, MaxFieldBytes)
		}
		return nil
	}
	switch {
	case !in.Risk.Valid():
		return checked{}, unprocessable("risk must be low or high")
	case len(in.Title) == 0 || len(in.Title) > MaxTitleBytes || !text(in.Title) || strings.ContainsAny(in.Title, "\r\n"):
		return checked{}, unprocessable("title must be one line of 1 to %d bytes", MaxTitleBytes)
	}
	for _, f := range []struct {
		name, v  string
		required bool
	}{{"context", in.Context, true}, {"decision", in.Decision, true}, {"consequences", in.Consequences, true},
		{"alternatives", in.Alternatives, false}} {
		if err := field(f.name, f.v, f.required); err != nil {
			return checked{}, err
		}
	}
	c := checked{stated: in.Risk, risk: in.Risk, supersedes: in.Supersedes}
	var kinds, k []string
	for _, f := range []struct {
		dst *string
		v   string
	}{{&c.title, in.Title}, {&c.context, in.Context}, {&c.decision, in.Decision}, {&c.consequences, in.Consequences},
		{&c.alternatives, in.Alternatives}} {
		*f.dst, k = secretscan.Redact(f.v)
		kinds = append(kinds, k...)
	}
	c.redacted = sortedUnique(kinds)
	// The floor reads the agent's words before redaction, so a redacted
	// credential still counts as naming one.
	if c.stated == domain.RiskLow {
		c.reasons = riskFloor(in.Title, in.Decision)
		if len(c.reasons) > 0 {
			c.risk = domain.RiskHigh
		}
	}
	return c, nil
}

func checkReview(in ReviewInput) (domain.Verdict, string, []string, error) {
	if !in.Verdict.Valid() {
		return "", "", nil, unprocessable("verdict must be approved or rejected")
	}
	if len(in.Comment) > MaxCommentBytes || (in.Comment != "" && !text(in.Comment)) {
		return "", "", nil, unprocessable("comment must be at most %d bytes of text", MaxCommentBytes)
	}
	c, kinds := secretscan.Redact(in.Comment)
	return in.Verdict, c, sortedUnique(kinds), nil
}

func sortedUnique(s []string) []string {
	if len(s) == 0 {
		return nil
	}
	s = slices.Clone(s)
	slices.Sort(s)
	return slices.Compact(s)
}
