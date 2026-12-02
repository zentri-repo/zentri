// SPDX-License-Identifier: Apache-2.0

package overlap

import (
	"testing"

	"github.com/google/uuid"

	"zentri.dev/zentri/pkg/symbols"
	"zentri.dev/zentri/server/internal/domain"
)

func sym(k symbols.Kind, name, path string) Symbol {
	return Symbol{Kind: k, Name: name, Normalized: symbols.Normalize(k, name), Path: path}
}

func TestClassify(t *testing.T) {
	parse := sym(symbols.Func, "ParseInvoice", "api/invoice.go")
	for _, tc := range []struct {
		name   string
		theirs Symbol
		sim    float64
		want   Match
	}{
		{"same normalized name in another spelling", sym(symbols.Func, "parse_invoice", "b.go"), 1, Exact},
		{"same name, other kind", sym(symbols.Type, "ParseInvoice", "b.go"), 1, NoMatch},
		{"near at the threshold", sym(symbols.Func, "ParseInvoices", "b.go"), NearDuplicateSimilarity, Near},
		{"just under the threshold", sym(symbols.Func, "ParseInvoices", "b.go"), NearDuplicateSimilarity - 0.001, NoMatch},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Classify(parse, tc.theirs, tc.sim); got != tc.want {
				t.Fatalf("Classify = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestPathsOverlap(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{"api/invoice.go", "api/invoice.go", true},
		{"api/", "api/invoice.go", true},
		{"api/invoice.go", "api/", true},
		{"api/", "api/v2/", true},
		{"api/", "apiv2/x.go", false},
		{"api/invoice.go", "api/invoice.go.bak", false},
		{"api/a.go", "api/b.go", false},
	} {
		if got := PathsOverlap(tc.a, tc.b); got != tc.want {
			t.Errorf("PathsOverlap(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestSnapshotOrdersExactFirstAndDropsNonMatches(t *testing.T) {
	ben := Party{SessionID: uuid.New(), UserHandle: "ben"}
	mine := []Symbol{sym(symbols.Func, "ParseInvoice", "api/invoice.go"), sym(symbols.Type, "Invoice", "api/invoice.go")}
	cands := []Candidate{
		{Mine: 0, Party: ben, Source: SourcePlan, Symbol: sym(symbols.Func, "ParseInvoices", ""), Similarity: 0.8125},
		{Mine: 0, Party: ben, Source: SourceSnapshot, Symbol: sym(symbols.Func, "parse_invoice", "billing/parse.go"), Similarity: 1},
		{Mine: 1, Party: ben, Source: SourceSnapshot, Symbol: sym(symbols.Type, "Invoicer", "x.go"), Similarity: 0.5},
	}
	got := Snapshot(mine, cands, DocCosineLexical)
	if len(got) != 2 {
		t.Fatalf("got %d overlaps, want 2: %+v", len(got), got)
	}
	if got[0].Kind != domain.NoticeOverlapSymbol || got[0].Other.Path != "billing/parse.go" || got[0].Similarity != 1 {
		t.Errorf("first = %+v, want the exact match", got[0])
	}
	if got[1].Kind != domain.NoticeSymbolNearDuplicate || got[1].Other.Source != SourcePlan || got[1].Similarity != 0.813 {
		t.Errorf("second = %+v, want the near match from the plan at 0.813", got[1])
	}
	if got[0].Symbol.Name != "ParseInvoice" || got[0].Symbol.Path != "api/invoice.go" {
		t.Errorf("first names our symbol as %+v", got[0].Symbol)
	}
}

func TestSnapshotCapsResults(t *testing.T) {
	mine := []Symbol{sym(symbols.Func, "Run", "a.go")}
	var cands []Candidate
	for range MaxResults + 5 {
		cands = append(cands, Candidate{Party: Party{SessionID: uuid.New(), UserHandle: "x"}, Source: SourceSnapshot,
			Symbol: sym(symbols.Func, "Run", "b.go"), Similarity: 1})
	}
	if got := Snapshot(mine, cands, DocCosineLexical); len(got) != MaxResults {
		t.Fatalf("got %d overlaps, want %d", len(got), MaxResults)
	}
}

func TestPlan(t *testing.T) {
	ana := Party{SessionID: uuid.New(), UserHandle: "ana"}
	ben := Party{SessionID: uuid.New(), UserHandle: "ben"}
	high, low := 0.91, 0.40
	subject := PlanSubject{
		Files:   []string{"api/invoice.go", "billing/"},
		Symbols: []Symbol{sym(symbols.Func, "ParseInvoice", "")},
	}
	claims := []Claim{
		{Party: ana, Path: "api/invoice.go"},
		{Party: ana, Path: "billing/tax.go"},
		{Party: ana, Path: "web/app.ts"},
	}
	plans := []OtherPlan{
		{Party: ben, Files: []string{"billing/", "docs/"}, Similarity: &high},
		{Party: ana, Files: []string{"web/"}, Similarity: &low},
	}
	cands := []Candidate{
		{Mine: 0, Party: ben, Source: SourceSnapshot, Symbol: sym(symbols.Func, "parse_invoice", "b.go"), Similarity: 1},
		{Mine: 0, Party: ana, Source: SourcePlan, Symbol: sym(symbols.Func, "ParseInvoices", ""), Similarity: 0.7},
	}
	got := Plan(subject, claims, plans, cands, 0.8)
	type row struct {
		reason Reason
		who    string
		source Source
		path   string
	}
	want := []row{
		{ReasonFile, "ana", SourceClaim, "api/invoice.go"},
		{ReasonFile, "ana", SourceClaim, "billing/tax.go"},
		{ReasonFile, "ben", SourcePlan, "billing/"},
		{ReasonSymbol, "ben", SourceSnapshot, ""},
		{ReasonSimilarSymbol, "ana", SourcePlan, ""},
		{ReasonSummary, "ben", SourcePlan, ""},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d overlaps, want %d: %+v", len(got), len(want), got)
	}
	for i, w := range want {
		g := got[i]
		if g.Reason != w.reason || g.UserHandle != w.who || g.Source != w.source || g.Path != w.path {
			t.Errorf("overlap %d = %+v, want %+v", i, g, w)
		}
	}
	if s := got[4].Similarity; s == nil || *s != 0.7 {
		t.Errorf("similar_symbol similarity = %v, want 0.7", s)
	}
	if got[3].Other == nil || got[3].Other.Path != "b.go" || got[3].Symbol.Name != "ParseInvoice" {
		t.Errorf("symbol overlap = %+v, want ours and theirs named", got[3])
	}
	if s := got[5].Similarity; s == nil || *s != 0.91 {
		t.Errorf("summary similarity = %v, want 0.91", s)
	}
}

func TestPlanWithNothingToMatchIsEmptyNotNil(t *testing.T) {
	got := Plan(PlanSubject{Files: []string{"a.go"}}, nil, nil, nil, 0.8)
	if got == nil || len(got) != 0 {
		t.Fatalf("got %#v, want an empty list", got)
	}
}
