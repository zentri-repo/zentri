// SPDX-License-Identifier: Apache-2.0

// Package parse finds the public symbols in source files, for the snapshot
// that a session's pre-commit hook sends (ADR-0007, section 10). Only the
// zentri binary links it; the coordinator imports pkg/symbols alone.
//
// Two tables drive it. pathRoles reads files whose path says what they are
// (tests, migrations, Next.js route handlers). languages reads every other
// file by extension, each language with regexes as its fallback, and
// "other" as the last entry.
package parse

import (
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"zentri.dev/zentri/pkg/paths"
	"zentri.dev/zentri/pkg/symbols"
)

// maxParse is the largest file a language parser sees. Larger files go
// straight to the language's regexes.
const maxParse = 1 << 20

// A parseFunc returns the records in one file, or an error when it rejects
// the file. A rejected file falls back to its language's regexes.
type parseFunc func(f *file) ([]symbols.Symbol, error)

// language is how one family of files is read.
type language struct {
	name     string                         // a symbols.Langs value
	exts     []string                       // lowercase, with the dot
	parse    parseFunc                      // nil when the fallback is the whole parser
	fallback func(f *file) []symbols.Symbol // regexes; nil finds nothing
}

// languages is ordered; the first entry whose extension matches wins, and
// the last entry matches every file.
var languages = []*language{
	{name: "go", exts: []string{".go"}, parse: goFile, fallback: scanner(goPatterns)},
	{name: "typescript", exts: []string{".ts", ".mts", ".cts"}, parse: tsParser(tsPool), fallback: scanner(jsPatterns)},
	{name: "tsx", exts: []string{".tsx"}, parse: tsParser(tsxPool), fallback: scanner(jsPatterns)},
	{name: "javascript", exts: []string{".js", ".mjs", ".cjs"}, parse: tsParser(jsPool), fallback: scanner(jsPatterns)},
	{name: "jsx", exts: []string{".jsx"}, parse: tsParser(jsPool), fallback: scanner(jsPatterns)},
	{name: "python", exts: []string{".py", ".pyi"}, parse: pyFile, fallback: scanner(pyPatterns)},
	{name: "sql", exts: []string{".sql"}, fallback: sqlTables},
	{name: "other"},
}

func languageOf(p string) *language {
	ext := strings.ToLower(path.Ext(p))
	for _, l := range languages[:len(languages)-1] {
		if slices.Contains(l.exts, ext) {
			return l
		}
	}
	return languages[len(languages)-1]
}

// file is one file being indexed.
type file struct {
	path string // canonical
	src  []byte
	lang *language
}

// symbol builds a record of f. Signature and doc are collapsed to one line
// and cut to their limits here, so parsers pass raw source text.
func (f *file) symbol(k symbols.Kind, name, sig, doc string) symbols.Symbol {
	return symbols.Symbol{
		Kind:      k,
		Name:      strings.TrimSpace(name),
		Path:      f.path,
		Lang:      f.lang.name,
		Signature: symbols.OneLine(sig, symbols.MaxSignature),
		Doc:       symbols.OneLine(firstSentence(doc), symbols.MaxDoc),
	}
}

// File returns the public symbols in src, the content of the file at path.
// Every record passes Validate. A path that is not a valid
// repository-relative path gives no records. File never panics: a parser
// that panics or rejects the file gives way to the language's regexes.
func File(path string, src []byte) []symbols.Symbol {
	p, err := paths.Normalize(path, paths.Options{})
	if err != nil || len(src) == 0 {
		return nil
	}
	return finish(symbolsOf(&file{path: p, src: src, lang: languageOf(p)}))
}

// Changed returns the public symbols that head, the staged content of the
// file at path, adds or changes relative to base, its content at the
// session's base commit. Pass nil base for a new file.
func Changed(path string, base, head []byte) []symbols.Symbol {
	return symbols.Diff(File(path, base), File(path, head))
}

// parse runs f's language parser, turning a panic into a rejection.
func (f *file) parse() (syms []symbols.Symbol, err error) {
	if f.lang.parse == nil || len(f.src) > maxParse {
		return nil, errSkipped
	}
	defer func() {
		if r := recover(); r != nil {
			syms, err = nil, fmt.Errorf("parse %s: panic: %v", f.path, r)
		}
	}()
	return f.lang.parse(f)
}

var errSkipped = errors.New("no parser for this file")

// finish fills Normalized, drops records that fail Validate, keeps the
// first record for each (Kind, Name), and caps the list.
func finish(syms []symbols.Symbol) []symbols.Symbol {
	var out []symbols.Symbol
	seen := make(map[symbols.Key]bool, len(syms))
	for _, s := range syms {
		s.Normalized = symbols.Normalize(s.Kind, s.Name)
		k := symbols.Key{Kind: s.Kind, Name: s.Name}
		if seen[k] || s.Validate() != nil {
			continue
		}
		seen[k] = true
		out = append(out, s)
		if len(out) == symbols.MaxPerSnapshot {
			break
		}
	}
	return out
}

// firstSentence returns the first sentence of the first paragraph of a doc
// comment or docstring whose comment markers are already gone.
func firstSentence(doc string) string {
	var para []string
	for line := range strings.Lines(doc) {
		line = strings.TrimSpace(line)
		if line == "" {
			if len(para) > 0 {
				break
			}
			continue
		}
		para = append(para, line)
	}
	s := strings.Join(para, " ")
	for i := 0; i < len(s); i++ {
		if strings.IndexByte(".!?", s[i]) >= 0 && (i+1 == len(s) || s[i+1] == ' ') {
			return s[:i+1]
		}
	}
	return s
}
