// SPDX-License-Identifier: Apache-2.0

package plans

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"zentri.dev/zentri/pkg/paths"
	"zentri.dev/zentri/pkg/symbols"
	"zentri.dev/zentri/server/internal/apperr"
)

// githubToken is a fake credential the secret scan recognizes.
var githubToken = "ghp_" + strings.Repeat("Q7", 18)

func wantUnprocessable(t *testing.T, name string, err error) {
	t.Helper()
	var e *apperr.Error
	if !errors.As(err, &e) || e.Status != 422 {
		t.Errorf("%s: err = %v, want a 422", name, err)
	}
}

func TestCheckPlanRefusesBadInput(t *testing.T) {
	ok := PlanInput{Summary: "Add invoice parsing"}
	many := func(n int, s string) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = s
		}
		return out
	}
	for name, edit := range map[string]func(*PlanInput){
		"empty summary":          func(p *PlanInput) { p.Summary = "" },
		"blank summary":          func(p *PlanInput) { p.Summary = " \n\t" },
		"long summary":           func(p *PlanInput) { p.Summary = strings.Repeat("a", MaxSummaryBytes+1) },
		"NUL in summary":         func(p *PlanInput) { p.Summary = "a\x00b" },
		"too many steps":         func(p *PlanInput) { p.Steps = many(MaxSteps+1, "step") },
		"blank step":             func(p *PlanInput) { p.Steps = []string{"one", "  "} },
		"long step":              func(p *PlanInput) { p.Steps = []string{strings.Repeat("s", MaxStepBytes+1)} },
		"too many files":         func(p *PlanInput) { p.Files = many(MaxFiles+1, "a.go") },
		"dot path":               func(p *PlanInput) { p.Files = []string{"./a.go"} },
		"double slash":           func(p *PlanInput) { p.Files = []string{"a//b.go"} },
		"parent path":            func(p *PlanInput) { p.Files = []string{"../a.go"} },
		"absolute path":          func(p *PlanInput) { p.Files = []string{"/etc/passwd"} },
		"two trailing slashes":   func(p *PlanInput) { p.Files = []string{"api//"} },
		"too many symbols":       func(p *PlanInput) { p.Symbols = make([]PlanSymbol, MaxPlanSymbols+1) },
		"unknown kind":           func(p *PlanInput) { p.Symbols = []PlanSymbol{{Kind: "class", Name: "Invoice"}} },
		"name on two lines":      func(p *PlanInput) { p.Symbols = []PlanSymbol{{Kind: symbols.Func, Name: "a\nb"}} },
		"name with outer spaces": func(p *PlanInput) { p.Symbols = []PlanSymbol{{Kind: symbols.Func, Name: " Parse"}} },
		"name of no words":       func(p *PlanInput) { p.Symbols = []PlanSymbol{{Kind: symbols.Func, Name: "__"}} },
	} {
		in := ok
		edit(&in)
		_, err := checkPlan(in, paths.Options{})
		wantUnprocessable(t, name, err)
	}
}

func TestCheckPlanNormalizesAndRedacts(t *testing.T) {
	got, err := checkPlan(PlanInput{
		Summary: "Use " + githubToken + " to fetch invoices",
		Steps:   []string{"parse", "store " + githubToken},
		Files:   []string{"Api/", "b.go", "API/", "a.go", "b.go"},
		Symbols: []PlanSymbol{{Kind: symbols.Func, Name: "ParseInvoice"}, {Kind: symbols.Func, Name: "parse_invoice"},
			{Kind: symbols.Type, Name: "ParseInvoice"}},
	}, paths.Options{CaseInsensitive: true})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"a.go", "api/", "b.go"}; !slices.Equal(got.files, want) {
		t.Errorf("files = %v, want %v", got.files, want)
	}
	want := []storedSymbol{{symbols.Func, "ParseInvoice", "parse_invoice"}, {symbols.Type, "ParseInvoice", "parse_invoice"}}
	if !slices.Equal(got.symbols, want) {
		t.Errorf("symbols = %v, want %v", got.symbols, want)
	}
	if strings.Contains(got.summary, githubToken) || strings.Contains(got.steps[1], githubToken) {
		t.Errorf("plan keeps the credential: %q, %q", got.summary, got.steps)
	}
	if !slices.Equal(got.redacted, []string{"github_token"}) {
		t.Errorf("redacted = %v, want one github_token", got.redacted)
	}

	clean, err := checkPlan(PlanInput{Summary: "Plain"}, paths.Options{})
	if err != nil || len(clean.redacted) != 0 || clean.files == nil || clean.summary != "Plain" {
		t.Errorf("clean plan = %+v, %v", clean, err)
	}
}

func goodSnapshot() SnapshotInput {
	return SnapshotInput{
		BaseCommit: strings.Repeat("a", 40),
		Numstat:    []NumstatEntry{{Path: "b.go", Added: 3, Deleted: 1}, {Path: "img.png", Binary: true}},
		Symbols: []symbols.Symbol{{Kind: symbols.Func, Name: "ParseInvoice", Normalized: "wrong", Path: "b.go",
			Lang: "go", Signature: "func ParseInvoice()"}},
		Patch: "diff --git a/b.go b/b.go\n",
	}
}

func TestCheckSnapshotRefusesBadInput(t *testing.T) {
	for name, edit := range map[string]func(*SnapshotInput){
		"short commit":     func(s *SnapshotInput) { s.BaseCommit = "abc123" },
		"upper commit":     func(s *SnapshotInput) { s.BaseCommit = strings.Repeat("A", 40) },
		"too many files":   func(s *SnapshotInput) { s.Numstat = make([]NumstatEntry, MaxNumstat+1) },
		"repeated path":    func(s *SnapshotInput) { s.Numstat = append(s.Numstat, NumstatEntry{Path: "b.go"}) },
		"negative count":   func(s *SnapshotInput) { s.Numstat[0].Deleted = -1 },
		"binary counts":    func(s *SnapshotInput) { s.Numstat[1].Added = 1 },
		"non-canonical":    func(s *SnapshotInput) { s.Numstat[0].Path = "./b.go" },
		"bad symbol":       func(s *SnapshotInput) { s.Symbols[0].Lang = "cobol" },
		"symbol path":      func(s *SnapshotInput) { s.Symbols[0].Path = "a/../b.go" },
		"too many symbols": func(s *SnapshotInput) { s.Symbols = make([]symbols.Symbol, symbols.MaxPerSnapshot+1) },
		"large patch":      func(s *SnapshotInput) { s.Patch = strings.Repeat("x", MaxPatchBytes+1) },
		"NUL in patch":     func(s *SnapshotInput) { s.Patch = "a\x00" },
	} {
		in := goodSnapshot()
		edit(&in)
		_, err := checkSnapshot(in, paths.Options{})
		wantUnprocessable(t, name, err)
	}
	if _, err := checkSnapshot(goodSnapshot(), paths.Options{}); err != nil {
		t.Errorf("good snapshot: %v", err)
	}
}

func TestCheckSnapshotNormalizesAndRedacts(t *testing.T) {
	in := goodSnapshot()
	in.Numstat[0].Path, in.Symbols[0].Path = "API/B.go", "API/B.go"
	in.Symbols[0].Signature = "func ParseInvoice() // AKIA" + strings.Repeat("Z", 16) + " " + strings.Repeat("s", 154)
	in.Patch = "+token = " + githubToken + "\n"
	got, err := checkSnapshot(in, paths.Options{CaseInsensitive: true})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"api/b.go", "img.png"}; !slices.Equal(got.paths, want) {
		t.Errorf("paths = %v, want %v", got.paths, want)
	}
	sy := got.symbols[0]
	if sy.Normalized != "parse_invoice" || sy.Path != "api/b.go" {
		t.Errorf("symbol = %+v, want it renormalized", sy)
	}
	if strings.Contains(sy.Signature, "AKIA") || utf8.RuneCountInString(sy.Signature) > symbols.MaxSignature {
		t.Errorf("signature = %q, want it redacted and within %d characters", sy.Signature, symbols.MaxSignature)
	}
	if strings.Contains(got.patch, githubToken) {
		t.Errorf("patch keeps the credential: %q", got.patch)
	}
	if want := []string{"aws_access_key", "github_token"}; !slices.Equal(got.redacted, want) {
		t.Errorf("redacted = %v, want %v", got.redacted, want)
	}
}
