// SPDX-License-Identifier: Apache-2.0

// Package symbols holds the public-symbol records that a session's
// pre-commit hook sends with its snapshot (ADR-0007, section 10). The CLI
// builds them with pkg/symbols/parse. The coordinator imports only this
// package, to check records it treats as untrusted input, so it never links
// a grammar.
package symbols

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"zentri.dev/zentri/pkg/paths"
)

// Kind is what sort of public symbol a record names.
type Kind string

// The kinds. Their order is the order of the migration's CHECK list.
const (
	Func      Kind = "func"
	Type      Kind = "type"
	Component Kind = "component"
	Route     Kind = "route"
	Table     Kind = "table"
	Migration Kind = "migration"
)

// Kinds lists every kind.
var Kinds = []Kind{Func, Type, Component, Route, Table, Migration}

// Valid reports whether k is a known kind.
func (k Kind) Valid() bool { return slices.Contains(Kinds, k) }

// Langs lists the languages a record may name. "other" is the regex
// fallback for any other file.
var Langs = []string{"go", "typescript", "tsx", "javascript", "jsx", "python", "sql", "other"}

// Limits from ADR-0007, section 10.
const (
	MaxPerSnapshot = 1000 // records in one snapshot
	MaxName        = 200  // bytes of Name
	MaxNormalized  = 200  // bytes of Normalized
	MaxSignature   = 200  // characters of Signature
	MaxDoc         = 300  // characters of Doc
)

// Symbol is one public symbol that a session added or changed.
type Symbol struct {
	Kind Kind   `json:"kind"`
	Name string `json:"name"`
	// Normalized is Normalize(Kind, Name). The coordinator recomputes it
	// and stores its own value.
	Normalized string `json:"normalized"`
	Path       string `json:"path"` // repository-relative, as paths.Normalize returns it
	Lang       string `json:"lang"`
	Signature  string `json:"signature"` // one line, at most MaxSignature characters
	Doc        string `json:"doc"`       // one line, at most MaxDoc characters
}

// Validation errors. Validate wraps them with the field at fault.
var (
	ErrKind       = errors.New("unknown kind")
	ErrName       = errors.New("name is empty, too long, or not one line of valid UTF-8")
	ErrNormalized = errors.New("name normalizes to nothing")
	ErrPath       = errors.New("path is not a canonical repository-relative path")
	ErrLang       = errors.New("unknown lang")
	ErrSignature  = errors.New("signature is too long or not one line of valid UTF-8")
	ErrDoc        = errors.New("doc is too long or not one line of valid UTF-8")
)

// Validate checks a record from an untrusted client. It does not compare
// Normalized with Normalize(Kind, Name); the coordinator overwrites it.
func (s Symbol) Validate() error {
	switch {
	case !s.Kind.Valid():
		return fmt.Errorf("kind %q: %w", clip(string(s.Kind), 40), ErrKind)
	case s.Name == "" || len(s.Name) > MaxName || !oneLine(s.Name) || strings.TrimSpace(s.Name) != s.Name:
		return fmt.Errorf("name: %w", ErrName)
	case Normalize(s.Kind, s.Name) == "":
		return fmt.Errorf("name: %w", ErrNormalized)
	case !canonicalPath(s.Path):
		return fmt.Errorf("path: %w", ErrPath)
	case !slices.Contains(Langs, s.Lang):
		return fmt.Errorf("lang %q: %w", clip(s.Lang, 40), ErrLang)
	case utf8.RuneCountInString(s.Signature) > MaxSignature || !oneLine(s.Signature):
		return fmt.Errorf("signature: %w", ErrSignature)
	case utf8.RuneCountInString(s.Doc) > MaxDoc || !oneLine(s.Doc):
		return fmt.Errorf("doc: %w", ErrDoc)
	}
	return nil
}

func canonicalPath(p string) bool {
	n, err := paths.Normalize(p, paths.Options{})
	return err == nil && n == p
}

// oneLine reports whether s is valid UTF-8 with no control characters,
// newlines and tabs included.
func oneLine(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	return strings.IndexFunc(s, unicode.IsControl) < 0
}

// OneLine collapses runs of white space in s to one space, drops other
// control characters, and cuts the result to n characters. Parsers use it
// for Signature and Doc.
func OneLine(s string, n int) string {
	s = strings.ToValidUTF8(s, "")
	var b strings.Builder
	space := false
	for _, r := range s {
		switch {
		case unicode.IsSpace(r):
			space = b.Len() > 0
			continue
		case unicode.IsControl(r):
			continue
		}
		if space {
			b.WriteByte(' ')
			space = false
		}
		b.WriteRune(r)
	}
	return clip(b.String(), n)
}

func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// Normalize is the name the overlap match compares. It splits camelCase,
// PascalCase, snake_case, kebab-case and dotted names into lowercase words
// joined by "_", so ParseHTTPRequest, parse_http_request and
// Parse.HTTPRequest all give parse_http_request. A route gives its
// lowercase method, a space, and its path with each parameter written as
// {}; a name without a method gets "any". A migration drops a leading
// version number. The result is cut to MaxNormalized bytes.
func Normalize(k Kind, name string) string {
	var out string
	switch k {
	case Route:
		out = normalizeRoute(name)
	case Migration:
		w := words(name)
		if len(w) > 1 && isDigits(w[0]) {
			w = w[1:]
		}
		out = strings.Join(w, "_")
	default:
		out = strings.Join(words(name), "_")
	}
	if len(out) > MaxNormalized {
		out = strings.ToValidUTF8(out[:MaxNormalized], "")
	}
	return out
}

// words splits name at every rune that is not a letter or digit, and at
// case changes inside a run: "parseHTTPRequest2" gives parse, http,
// request2.
func words(name string) []string {
	var out []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			out = append(out, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	rs := []rune(name)
	for i, r := range rs {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			flush()
			continue
		}
		if len(cur) > 0 && unicode.IsUpper(r) {
			prev := cur[len(cur)-1]
			nextLower := i+1 < len(rs) && unicode.IsLower(rs[i+1])
			if unicode.IsLower(prev) || unicode.IsDigit(prev) || (unicode.IsUpper(prev) && nextLower) {
				flush()
			}
		}
		cur = append(cur, r)
	}
	flush()
	return out
}

func isDigits(s string) bool {
	return s != "" && strings.IndexFunc(s, func(r rune) bool { return r < '0' || r > '9' }) < 0
}

var methods = []string{"get", "head", "post", "put", "patch", "delete", "options", "trace", "connect", "any", "all"}

// normalizeRoute turns "GET /v1/users/:id/" into "get /v1/users/{}".
func normalizeRoute(name string) string {
	fields := strings.Fields(name)
	method, path := "any", ""
	switch {
	case len(fields) == 0:
		return ""
	case len(fields) >= 2 && slices.Contains(methods, strings.ToLower(fields[0])):
		method, path = strings.ToLower(fields[0]), strings.Join(fields[1:], "")
	default:
		path = strings.Join(fields, "")
	}
	if method == "all" {
		method = "any"
	}
	if i := strings.IndexAny(path, "?#"); i >= 0 {
		path = path[:i]
	}
	var segs []string
	for seg := range strings.SplitSeq(strings.ToLower(path), "/") {
		switch {
		case seg == "":
			continue
		case isParam(seg):
			seg = "{}"
		}
		segs = append(segs, seg)
	}
	return method + " /" + strings.Join(segs, "/")
}

// isParam reports whether a path segment is a parameter in one of the
// common router syntaxes: :id, {id}, {id...}, <id>, <int:id>, [id],
// [...slug], [[...slug]], *, *rest, and $id.
func isParam(seg string) bool {
	switch {
	case strings.HasPrefix(seg, ":"), strings.HasPrefix(seg, "*"), strings.HasPrefix(seg, "$"):
		return true
	case strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "}"):
		return true
	case strings.HasPrefix(seg, "<") && strings.HasSuffix(seg, ">"):
		return true
	case strings.HasPrefix(seg, "[") && strings.HasSuffix(seg, "]"):
		return true
	}
	return false
}

// Key identifies a symbol within one file for Diff.
type Key struct {
	Kind Kind
	Name string
}

// Diff returns the records in head that base lacks or whose signature
// changed: what a session added or changed in one file. Pass nil base for a
// new file. The result keeps head's order.
func Diff(base, head []Symbol) []Symbol {
	old := make(map[Key]string, len(base))
	for _, s := range base {
		old[Key{s.Kind, s.Name}] = s.Signature
	}
	var out []Symbol
	for _, s := range head {
		if sig, ok := old[Key{s.Kind, s.Name}]; ok && sig == s.Signature {
			continue
		}
		out = append(out, s)
	}
	return out
}
