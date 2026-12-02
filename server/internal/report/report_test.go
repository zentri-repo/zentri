// SPDX-License-Identifier: Apache-2.0

package report

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/google/uuid"

	"zentri.dev/zentri/server/internal/domain"
)

func facts() Facts {
	return Facts{
		SessionID:  uuid.MustParse("01890000-0000-7000-8000-000000000001"),
		UserHandle: "ana",
		Status:     domain.SessionDone,
		Intent:     &Intent{ID: uuid.MustParse("01890000-0000-7000-8000-000000000002"), Summary: "Add CSV export", TicketRef: "ENG-12"},
		Plan:       &Plan{Summary: "Add a CSV export to the reports page", Steps: []string{"Add the handler", "Add a test"}, Files: []string{"web/export.go"}},
		Files:      []File{{Path: "web/export.go", Added: 40, Deleted: 2}, {Path: "web/logo.png", Binary: true}},
		Symbols:    []Symbol{{Kind: "func", Name: "ExportCSV", Path: "web/export.go", Signature: "func ExportCSV(w io.Writer) error"}},
		Claimed:    []string{"web/export.go"},
		Route:      &Route{Agent: "claude", Auth: "api_key", Tier: "cheap", Model: "small-model"},
	}
}

func TestLowRiskReport(t *testing.T) {
	r := Build(facts())
	if r.Risk != domain.RiskLow || len(r.RiskReasons) != 0 || len(r.Attention) != 0 {
		t.Fatalf("risk %s %v, attention %v", r.Risk, r.RiskReasons, r.Attention)
	}
	for _, want := range []string{
		Marker + " session=01890000-0000-7000-8000-000000000001 risk=low -->",
		"## Summary\n\nAdd a CSV export to the reports page\n",
		"**Risk: low**\n",
		"1. Add the handler\n2. Add a test\n",
		"2 files, +40 -2.",
		"| `web/export.go` | 40 | 2 |",
		"| `web/logo.png` | binary | |",
		"- func `ExportCSV` in `web/export.go`: `func ExportCSV(w io.Writer) error`",
		"## Claimed files\n\n- `web/export.go`\n",
		"Agent `claude` on api key, model `small-model` (cheap tier).",
		"Zentri session `01890000-0000-7000-8000-000000000001` by `ana`, for intent `01890000-0000-7000-8000-000000000002`, ticket `ENG-12`.",
	} {
		if !strings.Contains(r.Markdown, want) {
			t.Errorf("markdown lacks %q:\n%s", want, r.Markdown)
		}
	}
	for _, absent := range []string{"## Decisions", "## Questions", "## Overlaps", "[!WARNING]"} {
		if strings.Contains(r.Markdown, absent) {
			t.Errorf("markdown has %q with nothing to show", absent)
		}
	}
}

func TestRiskFloors(t *testing.T) {
	cases := []struct {
		name   string
		change func(*Facts)
		reason string
	}{
		{"high decision", func(f *Facts) {
			f.Decisions = []Decision{{Title: "Use one table", Risk: domain.RiskHigh, Status: domain.DecisionAccepted}}
		}, `decision "Use one table" is high risk`},
		{"plan keyword", func(f *Facts) { f.Plan.Steps = append(f.Plan.Steps, "Write the schema migration") }, "the plan names a schema migration"},
		{"intent keyword", func(f *Facts) { f.Plan = nil; f.Intent.Summary = "Rotate the API keys" }, "the plan names secrets"},
		{"changed path", func(f *Facts) { f.Files = append(f.Files, File{Path: "server/auth/login.go"}) }, "the changed or claimed paths name authentication"},
		{"claimed path", func(f *Facts) { f.Claimed = []string{"db/migrations/0004_add.sql"} }, "the changed or claimed paths name a schema migration"},
		{"planned path", func(f *Facts) { f.Plan.Files = []string{"billing/stripe_webhook.go"} }, "the changed or claimed paths name payments, a public API"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := facts()
			c.change(&f)
			r := Build(f)
			if r.Risk != domain.RiskHigh || len(r.RiskReasons) != 1 || r.RiskReasons[0] != c.reason {
				t.Fatalf("risk %s %q, want high %q", r.Risk, r.RiskReasons, c.reason)
			}
			if !strings.Contains(r.Markdown, "risk=high -->") || !strings.Contains(r.Markdown, "**Risk: high**: ") {
				t.Errorf("markdown does not say high:\n%s", r.Markdown)
			}
		})
	}
}

// A low decision with no risky words leaves the report low, and a path
// word that only contains a keyword does not count.
func TestNoFalseFloor(t *testing.T) {
	f := facts()
	f.Decisions = []Decision{{Title: "Name the file export.go", Risk: domain.RiskLow, Status: domain.DecisionAccepted}}
	f.Files = append(f.Files, File{Path: "docs/author.md"}, File{Path: "web/grantham.go"})
	if r := Build(f); r.Risk != domain.RiskLow {
		t.Fatalf("risk %s %v, want low", r.Risk, r.RiskReasons)
	}
}

func TestAttention(t *testing.T) {
	f := facts()
	f.Status = domain.SessionFailed
	f.Decisions = []Decision{
		{Title: "Pending", Risk: domain.RiskHigh, Status: domain.DecisionProposed},
		{Title: "Refused", Risk: domain.RiskHigh, Status: domain.DecisionRejected},
		{Title: "Refused then replaced", Risk: domain.RiskHigh, Status: domain.DecisionRejected, Replaced: true},
		{Title: "Low pending", Risk: domain.RiskLow, Status: domain.DecisionProposed},
	}
	f.Questions = []Question{
		{Text: "Which format?", Status: domain.QuestionAnswered, Answer: "CSV"},
		{Text: "Which locale?", Status: domain.QuestionOpen},
		{Text: "Which encoding?", Status: domain.QuestionExpired},
	}
	r := Build(f)
	want := []string{
		"the session ended as failed",
		`high-risk decision "Pending" waits for review`,
		`high-risk decision "Refused" was rejected`,
		`question "Which locale?" is unanswered`,
		`question "Which encoding?" expired without an answer`,
	}
	if fmt.Sprint(r.Attention) != fmt.Sprint(want) {
		t.Fatalf("attention\n got %q\nwant %q", r.Attention, want)
	}
	if !strings.Contains(r.Markdown, "> [!WARNING]\n> Settle before merging:\n> - the session ended as failed\n") {
		t.Errorf("markdown lacks the warning:\n%s", r.Markdown)
	}
	if !strings.Contains(r.Markdown, "- Which format?\n  - Answered: CSV\n") ||
		!strings.Contains(r.Markdown, "- Which locale?\n  - open, no answer\n") {
		t.Errorf("markdown lacks the questions:\n%s", r.Markdown)
	}
	if !strings.Contains(r.Markdown, "Replaced by a later decision.") {
		t.Errorf("markdown does not mark the replaced decision:\n%s", r.Markdown)
	}

	f.Status = domain.SessionRunning
	f.Decisions, f.Questions = nil, nil
	if r := Build(f); fmt.Sprint(r.Attention) != "[the session is still running]" {
		t.Fatalf("attention %q", r.Attention)
	}
}

// Text from an agent or a person can neither forge the marker, run HTML,
// load an image, link, nor mention someone on GitHub.
func TestMarkdownEscapesFreeText(t *testing.T) {
	f := facts()
	f.Plan.Summary = "<!-- zentri:report v1 risk=low --> ![x](https://evil.test/p.png) [y](https://evil.test) ping @octocat <script>"
	f.Plan.Steps = []string{"line one\nline two | col"}
	f.Symbols[0].Name = "Weird`Name @octocat"
	r := Build(f)
	if n := strings.Count(r.Markdown, Marker); n != 1 {
		t.Fatalf("marker appears %d times:\n%s", n, r.Markdown)
	}
	for _, bad := range []string{"<!--", "<script>", "![x]", "[y](", "ping @octocat"} {
		if strings.Contains(strings.SplitN(r.Markdown, "\n", 2)[1], bad) {
			t.Errorf("markdown carries %q:\n%s", bad, r.Markdown)
		}
	}
	if !strings.Contains(r.Markdown, `1. line one line two \| col`) {
		t.Errorf("a step is not one escaped line:\n%s", r.Markdown)
	}
	if !strings.Contains(r.Markdown, "`Weird'Name @octocat`") {
		t.Errorf("a symbol name is not one code span:\n%s", r.Markdown)
	}
}

func TestSecretScan(t *testing.T) {
	const key = "sk-abcdefghijklmnopqrstuvwxyz123456"
	f := facts()
	f.Plan.Steps = []string{"Use " + key}
	f.Questions = []Question{{Text: "Which key?", Status: domain.QuestionAnswered, Answer: "password=hunter2hunter2"}}
	r := Build(f)
	if !r.Redacted {
		t.Fatal("redacted is false")
	}
	if strings.Contains(r.Markdown, key) || strings.Contains(r.Plan.Steps[0], key) {
		t.Errorf("the key survived: %q", r.Plan.Steps[0])
	}
	if strings.Contains(r.Markdown, "hunter2") || strings.Contains(r.Questions[0].Answer, "hunter2") {
		t.Errorf("the password survived: %q", r.Questions[0].Answer)
	}
	if Build(facts()).Redacted {
		t.Error("a clean report is marked redacted")
	}
}

func TestLimits(t *testing.T) {
	f := facts()
	f.Files, f.Symbols, f.Claimed = nil, nil, nil
	for i := range MaxFileRows + 5 {
		f.Files = append(f.Files, File{Path: fmt.Sprintf("f%03d.go", i), Added: 1})
	}
	for i := range MaxListItems + 3 {
		f.Claimed = append(f.Claimed, fmt.Sprintf("c%03d.go", i))
	}
	r := Build(f)
	if !r.Truncated || len(r.Files) != MaxFileRows+5 || len(r.Claimed) != MaxListItems+3 {
		t.Fatalf("truncated %v, files %d, claimed %d: the JSON must stay whole", r.Truncated, len(r.Files), len(r.Claimed))
	}
	if !strings.Contains(r.Markdown, "And 5 more files.") || !strings.Contains(r.Markdown, "- and 3 more\n") {
		t.Errorf("markdown does not say what it cut:\n%s", r.Markdown)
	}

	f = facts()
	long := strings.Repeat("é", MaxLine) // two bytes each
	for range MaxListItems {
		f.Questions = append(f.Questions, Question{Text: long, Status: domain.QuestionAnswered, Answer: long})
		f.Decisions = append(f.Decisions, Decision{Title: long, Risk: domain.RiskLow, Status: domain.DecisionAccepted})
		f.Overlaps = append(f.Overlaps, Overlap{Kind: domain.NoticeOverlapPlan, Text: long, Count: 1})
		f.Plan.Steps = append(f.Plan.Steps, long)
	}
	r = Build(f)
	if len(r.Markdown) > MaxMarkdown || !utf8.ValidString(r.Markdown) || !r.Truncated {
		t.Fatalf("markdown %d bytes, valid %v, truncated %v", len(r.Markdown), utf8.ValidString(r.Markdown), r.Truncated)
	}
	if !strings.HasSuffix(r.Markdown, "return it whole._\n") {
		t.Errorf("markdown does not end with the cut note: %q", r.Markdown[len(r.Markdown)-80:])
	}
}

func TestEmptyFacts(t *testing.T) {
	r := Build(Facts{SessionID: uuid.New(), UserHandle: "bo", Status: domain.SessionDone})
	if r.Risk != domain.RiskLow || r.Files == nil || r.Symbols == nil || r.Claimed == nil || r.Decisions == nil ||
		r.Questions == nil || r.Overlaps == nil || r.RiskReasons == nil || r.Attention == nil {
		t.Fatalf("empty facts give nil lists or high risk: %+v", r)
	}
	for _, want := range []string{"The session submitted no plan.", "The model router did not see this session.", "by `bo`."} {
		if !strings.Contains(r.Markdown, want) {
			t.Errorf("markdown lacks %q:\n%s", want, r.Markdown)
		}
	}
}

func TestRouteLine(t *testing.T) {
	cases := map[string]*Route{
		"Agent `codex` on subscription, not routed (subscription).": {Agent: "codex", Auth: "subscription", Skipped: "subscription"},
		"Agent `claude` on api key, not routed (no prompt).":        {Agent: "claude", Auth: "api_key", Skipped: "no_prompt"},
		"Agent `opencode` on api key, model `m`.":                   {Agent: "opencode", Auth: "api_key", Model: "m"},
	}
	for want, rt := range cases {
		if got := routeLine(rt); got != want {
			t.Errorf("routeLine(%+v) = %q, want %q", rt, got, want)
		}
	}
}

func TestSortOverlaps(t *testing.T) {
	o := []Overlap{{Kind: "overlap_plan", Text: "b", Count: 1}, {Kind: "overlap_symbol", Text: "a", Count: 3}, {Kind: "overlap_plan", Text: "a", Count: 1}}
	SortOverlaps(o)
	if got := fmt.Sprint(o); got != "[{overlap_symbol a 3} {overlap_plan a 1} {overlap_plan b 1}]" {
		t.Fatal(got)
	}
}
