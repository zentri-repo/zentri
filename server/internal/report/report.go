// SPDX-License-Identifier: Apache-2.0

// Package report builds a session's pull request report (M9 slice A,
// ADR-0020): what the coordinator knows about the work, with a risk label
// and the markdown that `zt done --pr` sends as the pull request body.
//
// Build is pure. Service reads the facts from one database snapshot.
package report

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"zentri.dev/zentri/server/internal/decisions"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/oneline"
	"zentri.dev/zentri/server/internal/secretscan"
)

// Limits on what one report shows. GitHub refuses a pull request body over
// 65,536 characters, so the markdown stays well under it.
const (
	MaxMarkdown  = 60_000
	MaxFileRows  = 50
	MaxSymbols   = 40
	MaxListItems = 20
	MaxLine      = 300
)

// Marker opens every report's markdown. Tools find the report and its risk
// in a pull request body by it, without parsing the rest.
const Marker = "<!-- zentri:report v1"

// Facts is what the coordinator holds about one session.
type Facts struct {
	SessionID  uuid.UUID
	UserHandle string
	Status     domain.SessionStatus
	Intent     *Intent
	Plan       *Plan
	Files      []File
	Symbols    []Symbol
	// Claimed lists every path the session ever claimed, released ones too.
	Claimed   []string
	Decisions []Decision
	Questions []Question
	Overlaps  []Overlap
	Route     *Route
}

// Intent is the work the session ran for.
type Intent struct {
	ID        uuid.UUID `json:"id"`
	Summary   string    `json:"summary"`
	TicketRef string    `json:"ticket_ref"`
}

// Plan is the session's latest plan.
type Plan struct {
	Summary string   `json:"summary"`
	Steps   []string `json:"steps"`
	Files   []string `json:"files"`
}

// File is one changed file of the latest snapshot.
type File struct {
	Path    string `json:"path"`
	Added   int    `json:"added"`
	Deleted int    `json:"deleted"`
	Binary  bool   `json:"binary"`
}

// Symbol is a public symbol the latest snapshot adds or changes.
type Symbol struct {
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Path      string `json:"path"`
	Signature string `json:"signature"`
}

// Decision is one decision the session proposed.
type Decision struct {
	ID         uuid.UUID             `json:"id"`
	Title      string                `json:"title"`
	Risk       domain.Risk           `json:"risk"`
	RiskReason string                `json:"risk_reason,omitempty"`
	Status     domain.DecisionStatus `json:"status"`
	// Replaced is true when a later decision of the session supersedes it.
	Replaced bool `json:"replaced"`
}

// Question is one question the session asked, with its answer.
type Question struct {
	ID       uuid.UUID             `json:"id"`
	Text     string                `json:"text"`
	Blocking bool                  `json:"blocking"`
	Status   domain.QuestionStatus `json:"status"`
	Answer   string                `json:"answer,omitempty"`
	// Reused is true when the coordinator reused an earlier answer.
	Reused bool `json:"reused,omitempty"`
}

// Overlap is one overlap notice the session got, as one line.
type Overlap struct {
	Kind  domain.NoticeKind `json:"kind"`
	Text  string            `json:"text"`
	Count int               `json:"count"`
}

// Route is how the model router handled the session (ADR-0011).
type Route struct {
	Agent   string `json:"agent"`
	Auth    string `json:"auth"`
	Tier    string `json:"tier,omitempty"`
	Model   string `json:"model,omitempty"`
	Skipped string `json:"skipped,omitempty"`
}

// Report is a session's pull request report.
type Report struct {
	SessionID  uuid.UUID            `json:"session_id"`
	UserHandle string               `json:"user_handle"`
	Status     domain.SessionStatus `json:"status"`
	// Risk is never lower than the session's highest decision risk, the
	// keyword floor on its plan, or what its paths name.
	Risk        domain.Risk `json:"risk"`
	RiskReasons []string    `json:"risk_reasons"`
	// Attention lists what a reviewer should settle before merging. A run
	// on a factory runner opens its pull request as a draft when it is not
	// empty (ADR-0019, section 5).
	Attention []string   `json:"attention"`
	Intent    *Intent    `json:"intent"`
	Plan      *Plan      `json:"plan"`
	Files     []File     `json:"files"`
	Symbols   []Symbol   `json:"symbols"`
	Claimed   []string   `json:"claimed_paths"`
	Decisions []Decision `json:"decisions"`
	Questions []Question `json:"questions"`
	Overlaps  []Overlap  `json:"overlaps"`
	Route     *Route     `json:"route"`
	// Markdown is the pull request body.
	Markdown string `json:"markdown"`
	// Redacted is true when the secret scan replaced something.
	Redacted bool `json:"redacted"`
	// Truncated is true when a list or the markdown was cut to fit.
	Truncated bool `json:"truncated"`
}

// Build turns facts into a report. Every text field passes the secret scan
// first, so neither the JSON nor the markdown carries a credential.
func Build(f Facts) Report {
	var sc scanner
	r := Report{
		SessionID:  f.SessionID,
		UserHandle: f.UserHandle,
		Status:     f.Status,
		Files:      nonNil(f.Files),
		Claimed:    nonNil(f.Claimed),
		Decisions:  nonNil(f.Decisions),
		Questions:  nonNil(f.Questions),
		Overlaps:   nonNil(f.Overlaps),
		Route:      f.Route,
	}
	if f.Intent != nil {
		in := *f.Intent
		in.Summary, in.TicketRef = sc.scan(in.Summary), sc.scan(in.TicketRef)
		r.Intent = &in
	}
	if f.Plan != nil {
		p := Plan{Summary: sc.scan(f.Plan.Summary), Files: nonNil(f.Plan.Files)}
		for _, s := range f.Plan.Steps {
			p.Steps = append(p.Steps, sc.scan(s))
		}
		p.Steps = nonNil(p.Steps)
		r.Plan = &p
	}
	r.Symbols = make([]Symbol, 0, len(f.Symbols))
	for _, s := range f.Symbols {
		s.Signature = sc.scan(s.Signature)
		r.Symbols = append(r.Symbols, s)
	}
	for i := range r.Decisions {
		r.Decisions[i].Title = sc.scan(r.Decisions[i].Title)
	}
	for i := range r.Questions {
		r.Questions[i].Text, r.Questions[i].Answer = sc.scan(r.Questions[i].Text), sc.scan(r.Questions[i].Answer)
	}
	for i := range r.Overlaps {
		r.Overlaps[i].Text = sc.scan(r.Overlaps[i].Text)
	}
	r.Risk, r.RiskReasons = assess(r)
	r.Attention = attention(r)
	md, truncated := render(r)
	md, kinds := secretscan.Redact(md)
	r.Markdown = md
	r.Redacted = sc.redacted || len(kinds) > 0
	r.Truncated = truncated
	return r
}

type scanner struct{ redacted bool }

func (s *scanner) scan(text string) string {
	out, kinds := secretscan.Redact(text)
	if len(kinds) > 0 {
		s.redacted = true
	}
	return out
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// assess applies the three floors. Each reason says why the risk is high.
func assess(r Report) (domain.Risk, []string) {
	reasons := []string{}
	for _, d := range r.Decisions {
		if d.Risk == domain.RiskHigh {
			reasons = append(reasons, fmt.Sprintf("decision %q is high risk", oneline.Truncate(oneline.Clean(d.Title), 80)))
		}
	}
	var texts []string
	if r.Intent != nil {
		texts = append(texts, r.Intent.Summary)
	}
	if r.Plan != nil {
		texts = append(texts, r.Plan.Summary)
		texts = append(texts, r.Plan.Steps...)
	}
	if areas := decisions.RiskAreas(texts...); len(areas) > 0 {
		reasons = append(reasons, "the plan names "+strings.Join(areas, ", "))
	}
	if areas := decisions.RiskAreas(pathWords(r)...); len(areas) > 0 {
		reasons = append(reasons, "the changed or claimed paths name "+strings.Join(areas, ", "))
	}
	if len(reasons) > 0 {
		return domain.RiskHigh, reasons
	}
	return domain.RiskLow, reasons
}

// pathWords turns every path the session touched into words, so the
// keyword floor sees "server/auth/api_keys.go" as "server auth api keys go".
func pathWords(r Report) []string {
	split := strings.NewReplacer("/", " ", "_", " ", ".", " ", "-", " ")
	var out []string
	add := func(p string) { out = append(out, split.Replace(p)) }
	for _, f := range r.Files {
		add(f.Path)
	}
	for _, p := range r.Claimed {
		add(p)
	}
	if r.Plan != nil {
		for _, p := range r.Plan.Files {
			add(p)
		}
	}
	return out
}

// attention lists what is still open. The merge check blocks on some of
// these too (ADR-0009); the report names them so a reviewer sees why.
func attention(r Report) []string {
	out := []string{}
	if r.Status != domain.SessionDone {
		if r.Status.Terminal() {
			out = append(out, "the session ended as "+string(r.Status))
		} else {
			out = append(out, "the session is still "+string(r.Status))
		}
	}
	for _, d := range r.Decisions {
		if d.Risk != domain.RiskHigh || d.Replaced {
			continue
		}
		title := oneline.Truncate(oneline.Clean(d.Title), 80)
		switch d.Status {
		case domain.DecisionProposed:
			out = append(out, fmt.Sprintf("high-risk decision %q waits for review", title))
		case domain.DecisionRejected:
			out = append(out, fmt.Sprintf("high-risk decision %q was rejected", title))
		}
	}
	for _, q := range r.Questions {
		text := oneline.Truncate(oneline.Clean(q.Text), 80)
		switch q.Status {
		case domain.QuestionOpen:
			out = append(out, fmt.Sprintf("question %q is unanswered", text))
		case domain.QuestionExpired:
			out = append(out, fmt.Sprintf("question %q expired without an answer", text))
		}
	}
	return out
}

// render writes the markdown. Free text is escaped so it can neither forge
// the marker, run HTML, load an image, nor mention a GitHub user.
func render(r Report) (string, bool) {
	var b strings.Builder
	truncated := false
	fmt.Fprintf(&b, "%s session=%s risk=%s -->\n\n", Marker, r.SessionID, r.Risk)

	b.WriteString("## Summary\n\n")
	switch {
	case r.Plan != nil && strings.TrimSpace(r.Plan.Summary) != "":
		b.WriteString(esc(r.Plan.Summary))
	case r.Intent != nil && strings.TrimSpace(r.Intent.Summary) != "":
		b.WriteString(esc(r.Intent.Summary))
	default:
		b.WriteString("The session submitted no plan.")
	}
	b.WriteString("\n\n")

	fmt.Fprintf(&b, "**Risk: %s**", r.Risk)
	if len(r.RiskReasons) > 0 {
		b.WriteString(": " + esc(strings.Join(r.RiskReasons, "; ")))
	}
	b.WriteString("\n\n")
	if len(r.Attention) > 0 {
		b.WriteString("> [!WARNING]\n> Settle before merging:\n")
		for _, a := range r.Attention {
			b.WriteString("> - " + esc(a) + "\n")
		}
		b.WriteString("\n")
	}

	if r.Plan != nil && len(r.Plan.Steps) > 0 {
		b.WriteString("## Plan\n\n")
		for i, s := range r.Plan.Steps {
			fmt.Fprintf(&b, "%d. %s\n", i+1, esc(s))
		}
		b.WriteString("\n")
	}

	if len(r.Files) > 0 {
		added, deleted := 0, 0
		for _, f := range r.Files {
			added, deleted = added+f.Added, deleted+f.Deleted
		}
		fmt.Fprintf(&b, "## Changes\n\n%d files, +%d -%d.\n\n| File | Added | Deleted |\n| --- | ---: | ---: |\n", len(r.Files), added, deleted)
		for i, f := range r.Files {
			if i == MaxFileRows {
				fmt.Fprintf(&b, "\nAnd %d more files.\n", len(r.Files)-i)
				truncated = true
				break
			}
			if f.Binary {
				fmt.Fprintf(&b, "| %s | binary | |\n", code(f.Path))
				continue
			}
			fmt.Fprintf(&b, "| %s | %d | %d |\n", code(f.Path), f.Added, f.Deleted)
		}
		b.WriteString("\n")
	}

	if len(r.Symbols) > 0 {
		b.WriteString("### Public symbols\n\n")
		for i, s := range r.Symbols {
			if i == MaxSymbols {
				fmt.Fprintf(&b, "- and %d more\n", len(r.Symbols)-i)
				truncated = true
				break
			}
			fmt.Fprintf(&b, "- %s %s in %s", s.Kind, code(s.Name), code(s.Path))
			if s.Signature != "" {
				b.WriteString(": " + code(s.Signature))
			}
			b.WriteString("\n")
		}
		b.WriteString("\n")
	}

	if len(r.Decisions) > 0 {
		b.WriteString("## Decisions\n\n")
		truncated = list(&b, r.Decisions, func(d Decision) string {
			s := fmt.Sprintf("**%s** risk, %s: %s (%s)", d.Risk, d.Status, esc(d.Title), code(d.ID.String()))
			if d.RiskReason != "" {
				s += ". The coordinator raised the risk: " + esc(d.RiskReason)
			}
			if d.Replaced {
				s += ". Replaced by a later decision."
			}
			return s
		}) || truncated
	}

	if len(r.Questions) > 0 {
		b.WriteString("## Questions\n\n")
		truncated = list(&b, r.Questions, func(q Question) string {
			s := esc(q.Text)
			switch {
			case q.Status == domain.QuestionAnswered && q.Reused:
				s += "\n  - Answered by reusing an earlier answer: " + esc(q.Answer)
			case q.Status == domain.QuestionAnswered:
				s += "\n  - Answered: " + esc(q.Answer)
			default:
				s += "\n  - " + string(q.Status) + ", no answer"
			}
			return s
		}) || truncated
	}

	if len(r.Overlaps) > 0 {
		b.WriteString("## Overlaps\n\nWhat the coordinator told this session about other work:\n\n")
		truncated = list(&b, r.Overlaps, func(o Overlap) string {
			s := esc(o.Text)
			if o.Count > 1 {
				s += fmt.Sprintf(" (x%d)", o.Count)
			}
			return s
		}) || truncated
	}

	if len(r.Claimed) > 0 {
		b.WriteString("## Claimed files\n\n")
		truncated = list(&b, r.Claimed, code) || truncated
	}

	b.WriteString("## Run\n\n")
	b.WriteString(routeLine(r.Route) + "\n\n")
	b.WriteString("---\n")
	fmt.Fprintf(&b, "Zentri session %s by %s", code(r.SessionID.String()), code(r.UserHandle))
	if r.Intent != nil {
		fmt.Fprintf(&b, ", for intent %s", code(r.Intent.ID.String()))
		if r.Intent.TicketRef != "" {
			b.WriteString(", ticket " + code(r.Intent.TicketRef))
		}
	}
	b.WriteString(".\n")

	md := b.String()
	if len(md) > MaxMarkdown {
		const note = "\n\n_The report was cut to fit a pull request body. `zt` and the API return it whole._\n"
		cut := MaxMarkdown - len(note)
		for cut > 0 && !utf8.RuneStart(md[cut]) {
			cut--
		}
		md, truncated = md[:cut]+note, true
	}
	return md, truncated
}

func list[T any](b *strings.Builder, items []T, line func(T) string) bool {
	for i, it := range items {
		if i == MaxListItems {
			fmt.Fprintf(b, "- and %d more\n", len(items)-i)
			b.WriteString("\n")
			return true
		}
		b.WriteString("- " + line(it) + "\n")
	}
	b.WriteString("\n")
	return false
}

func routeLine(rt *Route) string {
	if rt == nil {
		return "The model router did not see this session."
	}
	s := "Agent " + code(rt.Agent) + " on " + strings.ReplaceAll(rt.Auth, "_", " ")
	switch {
	case rt.Model != "":
		s += ", model " + code(rt.Model)
		if rt.Tier != "" {
			s += " (" + rt.Tier + " tier)"
		}
	case rt.Skipped != "":
		s += ", not routed (" + strings.ReplaceAll(rt.Skipped, "_", " ") + ")"
	}
	return s + "."
}

// escaper backslash-escapes markdown punctuation. GitHub renders "\<" as
// "<", so no tag, comment, link, or image survives.
var escaper = strings.NewReplacer(
	`\`, `\\`, "`", "\\`", "*", `\*`, "_", `\_`, "[", `\[`, "]", `\]`,
	"<", `\<`, ">", `\>`, "|", `\|`, "#", `\#`, "!", `\!`, "~", `\~`,
	// A zero-width space after @ stops a GitHub mention.
	"@", "@\u200b",
)

// esc makes text one safe line of at most MaxLine runes.
func esc(s string) string {
	return escaper.Replace(oneline.Truncate(oneline.Clean(s), MaxLine))
}

// code renders s as an inline code span. A code span shows text as is, so
// only a backtick needs handling, and a mention inside one notifies nobody.
func code(s string) string {
	s = strings.ReplaceAll(oneline.Truncate(oneline.Clean(s), MaxLine), "`", "'")
	if s == "" {
		return "` `"
	}
	return "`" + s + "`"
}

// SortOverlaps orders overlaps by count, then kind, then text.
func SortOverlaps(o []Overlap) {
	slices.SortFunc(o, func(a, b Overlap) int {
		if a.Count != b.Count {
			return b.Count - a.Count
		}
		if c := strings.Compare(string(a.Kind), string(b.Kind)); c != 0 {
			return c
		}
		return strings.Compare(a.Text, b.Text)
	})
}
