// SPDX-License-Identifier: Apache-2.0

package plans

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"zentri.dev/zentri/pkg/paths"
	"zentri.dev/zentri/pkg/symbols"
	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/overlap"
	"zentri.dev/zentri/server/internal/secretscan"
)

// Plan limits (ADR-0007, section 10).
const (
	MaxSummaryBytes = 2048
	MaxSteps        = 30
	MaxStepBytes    = 500
	MaxFiles        = 200
	MaxPlanSymbols  = 100
)

// Snapshot limits (ADR-0007, section 10).
const (
	MaxNumstat    = 5000
	MaxPatchBytes = 512 << 10
)

// PlanSymbol is a symbol a plan says it will add or change.
type PlanSymbol struct {
	Kind symbols.Kind `json:"kind"`
	Name string       `json:"name"`
}

// PlanInput is a plan as a session sends it.
type PlanInput struct {
	Summary string       `json:"summary"`
	Steps   []string     `json:"steps"`
	Files   []string     `json:"files"`
	Symbols []PlanSymbol `json:"symbols"`
}

// storedSymbol is a plan symbol as plans.symbols holds it.
type storedSymbol struct {
	Kind       symbols.Kind `json:"kind"`
	Name       string       `json:"name"`
	Normalized string       `json:"normalized"`
}

// plan is a checked, normalized, and redacted plan.
type plan struct {
	summary  string
	steps    []string
	files    []string
	symbols  []storedSymbol
	redacted []string
}

func unprocessable(format string, a ...any) error {
	return apperr.Unprocessable(fmt.Sprintf(format, a...))
}

// checkPlan validates a plan, normalizes its files and symbols, and redacts
// credentials from its summary and steps.
func checkPlan(in PlanInput, opt paths.Options) (plan, error) {
	switch {
	case len(in.Summary) == 0 || len(in.Summary) > MaxSummaryBytes:
		return plan{}, unprocessable("summary must be 1 to %d bytes", MaxSummaryBytes)
	case strings.TrimSpace(in.Summary) == "" || !text(in.Summary):
		return plan{}, unprocessable("summary must be text that is not blank")
	case len(in.Steps) > MaxSteps:
		return plan{}, unprocessable("at most %d steps", MaxSteps)
	case len(in.Files) > MaxFiles:
		return plan{}, unprocessable("at most %d files", MaxFiles)
	case len(in.Symbols) > MaxPlanSymbols:
		return plan{}, unprocessable("at most %d symbols", MaxPlanSymbols)
	}
	for i, s := range in.Steps {
		if len(s) == 0 || len(s) > MaxStepBytes || strings.TrimSpace(s) == "" || !text(s) {
			return plan{}, unprocessable("steps[%d] must be 1 to %d bytes of text that is not blank", i, MaxStepBytes)
		}
	}
	files, err := planFiles(in.Files, opt)
	if err != nil {
		return plan{}, err
	}
	syms, err := planSymbols(in.Symbols)
	if err != nil {
		return plan{}, err
	}

	p := plan{files: files, symbols: syms, steps: make([]string, len(in.Steps))}
	var kinds []string
	p.summary, kinds = secretscan.Redact(in.Summary)
	for i, s := range in.Steps {
		var k []string
		p.steps[i], k = secretscan.Redact(s)
		kinds = append(kinds, k...)
	}
	p.redacted = sortedUnique(kinds)
	return p, nil
}

// planFiles checks and normalizes plan files. A directory keeps its
// trailing "/". The result is sorted with no repeats.
func planFiles(in []string, opt paths.Options) ([]string, error) {
	out := make([]string, 0, len(in))
	for i, f := range in {
		dir := strings.HasSuffix(f, "/")
		p := strings.TrimSuffix(f, "/")
		if !canonical(p) {
			return nil, unprocessable("files[%d] must be a canonical repository path, or one ending in /", i)
		}
		n, err := paths.Normalize(p, opt)
		if err != nil {
			return nil, unprocessable("files[%d]: %v", i, err)
		}
		if dir {
			n += "/"
		}
		out = append(out, n)
	}
	return sortedUnique(out), nil
}

// planSymbols checks plan symbols and drops repeats of a kind and
// normalized name, keeping the first spelling.
func planSymbols(in []PlanSymbol) ([]storedSymbol, error) {
	out := make([]storedSymbol, 0, len(in))
	for i, s := range in {
		switch {
		case !s.Kind.Valid():
			return nil, unprocessable("symbols[%d].kind must be one of %v", i, symbols.Kinds)
		case s.Name == "" || len(s.Name) > symbols.MaxName || !oneLine(s.Name) || strings.TrimSpace(s.Name) != s.Name:
			return nil, unprocessable("symbols[%d].name must be 1 to %d bytes on one line", i, symbols.MaxName)
		}
		n := symbols.Normalize(s.Kind, s.Name)
		if n == "" {
			return nil, unprocessable("symbols[%d].name normalizes to nothing", i)
		}
		if slices.ContainsFunc(out, func(o storedSymbol) bool { return o.Kind == s.Kind && o.Normalized == n }) {
			continue
		}
		out = append(out, storedSymbol{Kind: s.Kind, Name: s.Name, Normalized: n})
	}
	return out, nil
}

// NumstatEntry is one changed file in a snapshot.
type NumstatEntry struct {
	Path    string `json:"path"`
	Added   int    `json:"added"`
	Deleted int    `json:"deleted"`
	Binary  bool   `json:"binary"`
}

// SnapshotInput is a snapshot as a session sends it: its work so far against
// its base commit.
type SnapshotInput struct {
	BaseCommit     string           `json:"base_commit"`
	Numstat        []NumstatEntry   `json:"numstat"`
	Symbols        []symbols.Symbol `json:"symbols"`
	Patch          string           `json:"patch"`
	PatchTruncated bool             `json:"patch_truncated"`
}

// snapshot is a checked, normalized, and redacted snapshot.
type snapshot struct {
	baseCommit string
	numstat    []NumstatEntry
	paths      []string
	symbols    []symbols.Symbol
	patch      string
	truncated  bool
	redacted   []string
}

var commitHex = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

// checkSnapshot validates a snapshot, normalizes its paths, recomputes each
// symbol's normalized name, and redacts credentials from the patch and from
// each symbol's signature and doc.
func checkSnapshot(in SnapshotInput, opt paths.Options) (snapshot, error) {
	switch {
	case !commitHex.MatchString(in.BaseCommit):
		return snapshot{}, unprocessable("base_commit must be 40 or 64 lowercase hex characters")
	case len(in.Numstat) > MaxNumstat:
		return snapshot{}, unprocessable("at most %d numstat entries", MaxNumstat)
	case len(in.Symbols) > symbols.MaxPerSnapshot:
		return snapshot{}, unprocessable("at most %d symbols", symbols.MaxPerSnapshot)
	case len(in.Patch) > MaxPatchBytes:
		return snapshot{}, unprocessable("patch must be at most %d bytes", MaxPatchBytes)
	case strings.IndexByte(in.Patch, 0) >= 0:
		return snapshot{}, unprocessable("patch must not contain NUL bytes")
	}
	out := snapshot{baseCommit: in.BaseCommit, truncated: in.PatchTruncated,
		numstat: make([]NumstatEntry, len(in.Numstat)), symbols: make([]symbols.Symbol, len(in.Symbols))}
	seen := make(map[string]bool, len(in.Numstat))
	for i, e := range in.Numstat {
		switch {
		case !canonical(e.Path):
			return snapshot{}, unprocessable("numstat[%d].path must be a canonical repository path", i)
		case seen[e.Path]:
			return snapshot{}, unprocessable("numstat[%d].path repeats an earlier entry", i)
		case e.Added < 0 || e.Deleted < 0:
			return snapshot{}, unprocessable("numstat[%d] counts must not be negative", i)
		case e.Binary && (e.Added != 0 || e.Deleted != 0):
			return snapshot{}, unprocessable("numstat[%d] is binary, so its counts must be 0", i)
		}
		seen[e.Path] = true
		e.Path, _ = paths.Normalize(e.Path, opt)
		out.numstat[i] = e
		out.paths = append(out.paths, e.Path)
	}
	out.paths = sortedUnique(out.paths)

	var kinds []string
	for i, s := range in.Symbols {
		if err := s.Validate(); err != nil {
			return snapshot{}, unprocessable("symbols[%d]: %v", i, err)
		}
		s.Normalized = symbols.Normalize(s.Kind, s.Name)
		s.Path, _ = paths.Normalize(s.Path, opt)
		// A redaction mark can be longer than the credential it replaces,
		// so the result is clipped to the limit again.
		var k1, k2 []string
		s.Signature, k1 = secretscan.Redact(s.Signature)
		s.Doc, k2 = secretscan.Redact(s.Doc)
		s.Signature, s.Doc = symbols.OneLine(s.Signature, symbols.MaxSignature), symbols.OneLine(s.Doc, symbols.MaxDoc)
		kinds = append(append(kinds, k1...), k2...)
		out.symbols[i] = s
	}
	var k []string
	out.patch, k = secretscan.Redact(in.Patch)
	out.redacted = sortedUnique(append(kinds, k...))
	return out, nil
}

// canonical reports whether p is already in canonical form, so a client
// cannot send two spellings of one file.
func canonical(p string) bool {
	n, err := paths.Normalize(p, paths.Options{})
	return err == nil && n == p
}

// text reports whether s is valid UTF-8 with no NUL byte, which Postgres
// text cannot hold. Line breaks are allowed.
func text(s string) bool { return utf8.ValidString(s) && strings.IndexByte(s, 0) < 0 }

// oneLine reports whether s is valid UTF-8 with no control characters.
func oneLine(s string) bool {
	return utf8.ValidString(s) && strings.IndexFunc(s, unicode.IsControl) < 0
}

func sortedUnique(s []string) []string {
	if s == nil {
		return []string{}
	}
	slices.Sort(s)
	return slices.Compact(s)
}

// subject is a plan as overlap matching sees it.
func (p plan) subject() overlap.PlanSubject {
	out := overlap.PlanSubject{Files: p.files, Symbols: make([]overlap.Symbol, len(p.symbols))}
	for i, s := range p.symbols {
		out.Symbols[i] = overlap.Symbol{Kind: s.Kind, Name: s.Name, Normalized: s.Normalized}
	}
	return out
}
