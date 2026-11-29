// SPDX-License-Identifier: Apache-2.0

package parse

import (
	"bytes"
	"cmp"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"zentri.dev/zentri/pkg/symbols"
)

// pattern finds one sort of declaration in raw source text.
type pattern struct {
	re *regexp.Regexp
	// emit gives the record's kind and name for one match, from its
	// submatches. An empty name drops the match.
	emit func(f *file, m []string) (symbols.Kind, string)
	// stmt makes the signature run from the match to the next ";", for
	// SQL. Otherwise it is the line that holds the match.
	stmt bool
}

// scanner returns a fallback that runs pats over a file.
func scanner(pats []pattern) func(f *file) []symbols.Symbol {
	return func(f *file) []symbols.Symbol { return scan(f, pats) }
}

// scan runs pats over f.src and returns the records in source order.
func scan(f *file, pats []pattern) []symbols.Symbol {
	type hit struct {
		at int
		s  symbols.Symbol
	}
	var hits []hit
	for _, p := range pats {
		for _, loc := range p.re.FindAllSubmatchIndex(f.src, -1) {
			m := make([]string, len(loc)/2)
			for i := range m {
				if loc[2*i] >= 0 {
					m[i] = string(f.src[loc[2*i]:loc[2*i+1]])
				}
			}
			k, name := p.emit(f, m)
			if name == "" {
				continue
			}
			hits = append(hits, hit{loc[0], f.symbol(k, name, signatureAt(f.src, loc[0], p.stmt), "")})
		}
	}
	slices.SortStableFunc(hits, func(a, b hit) int { return cmp.Compare(a.at, b.at) })
	out := make([]symbols.Symbol, len(hits))
	for i, h := range hits {
		out[i] = h.s
	}
	return out
}

// sigWindow bounds the source bytes a signature is cut from, before
// OneLine cuts it to MaxSignature characters.
const sigWindow = 2048

// signatureAt is the raw signature for a match at offset at: the line that
// holds it, or with stmt the text from it to the next ";" or blank line.
// It looks no further than sigWindow bytes, so a minified file with one
// long line costs no more than a short one.
func signatureAt(src []byte, at int, stmt bool) string {
	lo, hi := max(0, at-sigWindow/4), min(len(src), at+sigWindow)
	start, end := at, hi
	if stmt {
		if i := bytes.IndexByte(src[at:hi], ';'); i >= 0 {
			end = at + i + 1
		}
		if i := bytes.Index(src[at:end], []byte("\n\n")); i >= 0 {
			end = at + i
		}
	} else {
		start = lo + bytes.LastIndexByte(src[lo:at], '\n') + 1
		if i := bytes.IndexByte(src[at:hi], '\n'); i >= 0 {
			end = at + i
		}
		// The parsers end a signature before the body, so drop the "{" or
		// ":" that opens it here too. A file that fails to parse then gives
		// the signatures it gave before the syntax error, and Changed does
		// not report every declaration in it.
		return strings.TrimSpace(strings.TrimRight(strings.TrimSpace(string(src[start:end])), "{:"))
	}
	return string(src[start:end])
}

func kindOf(k symbols.Kind) func(*file, []string) (symbols.Kind, string) {
	return func(_ *file, m []string) (symbols.Kind, string) { return k, m[1] }
}

// firstNonEmpty returns the first non-empty string, for patterns whose
// alternatives capture the same thing in different groups.
func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}

// routeName is "METHOD /path", or "/path" for a route that takes any
// method: no method given, or Express's all and chi's Any.
func routeName(method, p string) string {
	if method == "" || strings.EqualFold(method, "all") || strings.EqualFold(method, "any") {
		return p
	}
	return strings.ToUpper(method) + " " + p
}

func capitalized(name string) bool {
	r, _ := utf8.DecodeRuneInString(name)
	return unicode.IsUpper(r)
}

// ---- Go ----

const goIdent = `[\p{L}_][\p{L}\p{N}_]*`
const goExported = `\p{Lu}[\p{L}\p{N}_]*`

// goRoutes run over every Go file, parsed or not.
var goRoutes = []pattern{
	// net/http: mux.HandleFunc("GET /users/{id}", h), http.Handle("/x", h).
	{re: regexp.MustCompile(`\.(?:HandleFunc|Handle)\(\s*"([^"\n]+)"`), emit: goMuxRoute},
	// chi, gin, echo, fiber: r.Get("/x", h), e.GET("/x", h).
	{re: regexp.MustCompile(`\.(Get|Post|Put|Patch|Delete|Head|Options|Connect|Trace|Any|GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS|CONNECT|TRACE)\(\s*"(/[^"\n]*)"\s*,`), emit: func(_ *file, m []string) (symbols.Kind, string) {
		return symbols.Route, routeName(m[1], m[2])
	}},
}

// goPatterns is the fallback for Go files go/parser rejects.
var goPatterns = append([]pattern{
	{re: regexp.MustCompile(`(?m)^func[ \t]+(` + goExported + `)[ \t]*[\[(]`), emit: kindOf(symbols.Func)},
	{re: regexp.MustCompile(`(?m)^func[ \t]*\([ \t]*(?:` + goIdent + `[ \t]+)?\*?[ \t]*(` + goExported + `)(?:\[[^\]\n]*\])?[ \t]*\)[ \t]*(` + goExported + `)[ \t]*[\[(]`), emit: func(_ *file, m []string) (symbols.Kind, string) {
		return symbols.Func, m[1] + "." + m[2]
	}},
	{re: regexp.MustCompile(`(?m)^type[ \t]+(` + goExported + `)\b`), emit: kindOf(symbols.Type)},
}, goRoutes...)

// goMuxRoute reads a net/http pattern: "[METHOD ][HOST]/[PATH]".
func goMuxRoute(_ *file, m []string) (symbols.Kind, string) {
	method, rest := "", strings.TrimSpace(m[1])
	if i := strings.IndexAny(rest, " \t"); i >= 0 {
		method, rest = rest[:i], strings.TrimSpace(rest[i:])
	}
	slash := strings.IndexByte(rest, '/')
	if slash < 0 {
		return symbols.Route, ""
	}
	return symbols.Route, routeName(method, rest[slash:])
}

// ---- TypeScript and JavaScript ----

const jsIdent = `[\p{L}_$][\p{L}\p{N}_$]*`

// jsPatterns is the fallback for TS and JS files the parser rejects or that
// are too large to parse.
var jsPatterns = []pattern{
	{re: regexp.MustCompile(`(?m)^[ \t]*export[ \t]+(?:default[ \t]+)?(?:declare[ \t]+)?(?:async[ \t]+)?function\b[ \t]*\*?[ \t]*(` + jsIdent + `)`), emit: jsFunc},
	{re: regexp.MustCompile(`(?m)^[ \t]*export[ \t]+(?:default[ \t]+)?(?:declare[ \t]+)?(?:abstract[ \t]+)?class[ \t]+(` + jsIdent + `)`), emit: kindOf(symbols.Type)},
	{re: regexp.MustCompile(`(?m)^[ \t]*export[ \t]+(?:declare[ \t]+)?(?:interface|type|(?:const[ \t]+)?enum)[ \t]+(` + jsIdent + `)`), emit: kindOf(symbols.Type)},
	{re: regexp.MustCompile(`(?m)^[ \t]*export[ \t]+(?:declare[ \t]+)?(?:const|let|var)[ \t]+(` + jsIdent + `)[^=\n]*=[ \t]*(?:async[ \t]*)?(\(|function\b|` + jsIdent + `[ \t]*=>)?`), emit: func(f *file, m []string) (symbols.Kind, string) {
		if k := jsKind(f, m[1]); k == symbols.Component || m[2] != "" {
			return k, m[1]
		}
		return symbols.Func, ""
	}},
	{re: regexp.MustCompile(`\b(` + jsIdent + `)\.(get|post|put|patch|delete|head|options|all)\([ \t]*(?:'(/[^'\n]*)'|"(/[^"\n]*)"|` + "`(/[^`$\\n]*)`" + `)[ \t]*,`), emit: func(_ *file, m []string) (symbols.Kind, string) {
		if httpClients[m[1]] {
			return symbols.Route, ""
		}
		return symbols.Route, routeName(m[2], firstNonEmpty(m[3], m[4], m[5]))
	}},
}

func jsFunc(f *file, m []string) (symbols.Kind, string) { return jsKind(f, m[1]), m[1] }

// jsKind is the kind of an exported function or const: a capitalized one
// in a .tsx or .jsx file is a component.
func jsKind(f *file, name string) symbols.Kind {
	if (f.lang.name == "tsx" || f.lang.name == "jsx") && capitalized(name) {
		return symbols.Component
	}
	return symbols.Func
}

// httpClients are receivers whose get and post calls fetch a URL instead of
// registering a route.
var httpClients = map[string]bool{
	"axios": true, "http": true, "https": true, "fetch": true, "got": true, "ky": true,
	"superagent": true, "request": true, "client": true, "api": true, "$": true, "$http": true,
}

// ---- Python ----

const pyIdent = `[\p{L}_][\p{L}\p{N}_]*`

// pyRouteMethods are the decorator names that register a route with the
// method in the name, as FastAPI, Flask 2 and Starlette routers do.
var pyRouteMethods = []string{"get", "post", "put", "patch", "delete", "head", "options", "trace"}

// pyPatterns is the fallback for Python files the parser rejects or that
// are too large to parse. It cannot read __all__, so it keeps names without
// a leading "_".
var pyPatterns = []pattern{
	{re: regexp.MustCompile(`(?m)^(?:async[ \t]+)?def[ \t]+(` + pyIdent + `)`), emit: pyPublic(symbols.Func)},
	{re: regexp.MustCompile(`(?m)^class[ \t]+(` + pyIdent + `)`), emit: pyPublic(symbols.Type)},
	{re: regexp.MustCompile(`(?m)^[ \t]*@[ \t]*[\p{L}\p{N}_.]+\.(get|post|put|patch|delete|head|options|trace|route|api_route)\([ \t]*[rbuRBU]?(?:'(/[^'\n]*)'|"(/[^"\n]*)")`), emit: func(_ *file, m []string) (symbols.Kind, string) {
		method := m[1]
		if !slices.Contains(pyRouteMethods, method) {
			method = ""
		}
		return symbols.Route, routeName(method, firstNonEmpty(m[2], m[3]))
	}},
}

func pyPublic(k symbols.Kind) func(*file, []string) (symbols.Kind, string) {
	return func(_ *file, m []string) (symbols.Kind, string) {
		if strings.HasPrefix(m[1], "_") {
			return k, ""
		}
		return k, m[1]
	}
}

// ---- SQL ----

const (
	sqlIdent = `(?:"[^"\n]+"|` + "`[^`\\n]+`" + `|\[[^\]\n]+\]|[\p{L}_][\p{L}\p{N}_$]*)`
	sqlName  = sqlIdent + `(?:[ \t]*\.[ \t]*` + sqlIdent + `)*`
)

var sqlPatterns = []pattern{
	{re: regexp.MustCompile(`(?i)\bcreate\s+(?:or\s+replace\s+)?(?:(?:global|local)\s+)?((?:temp|temporary)\s+)?(?:unlogged\s+)?table\s+(?:if\s+not\s+exists\s+)?(` + sqlName + `)`), stmt: true, emit: func(_ *file, m []string) (symbols.Kind, string) {
		if m[1] != "" {
			return symbols.Table, "" // a temporary table is not part of the schema
		}
		return symbols.Table, sqlUnquote(m[2])
	}},
	{re: regexp.MustCompile(`(?i)\balter\s+table\s+(?:if\s+exists\s+)?(?:only\s+)?(` + sqlName + `)`), stmt: true, emit: func(_ *file, m []string) (symbols.Kind, string) {
		return symbols.Table, sqlUnquote(m[1])
	}},
}

// sqlTables finds CREATE TABLE and ALTER TABLE in f, ignoring SQL comments.
func sqlTables(f *file) []symbols.Symbol {
	g := *f
	g.src = blankSQLComments(f.src)
	return scan(&g, sqlPatterns)
}

// blankSQLComments returns a copy of src with -- and /* */ comments turned
// into spaces, so offsets still line up.
func blankSQLComments(src []byte) []byte {
	out := bytes.Clone(src)
	for i := 0; i < len(out)-1; i++ {
		var end int
		switch {
		case out[i] == '-' && out[i+1] == '-':
			end = bytes.IndexByte(out[i:], '\n')
		case out[i] == '/' && out[i+1] == '*':
			if end = bytes.Index(out[i+2:], []byte("*/")); end >= 0 {
				end += 4
			}
		default:
			continue
		}
		if end < 0 {
			end = len(out) - i
		}
		for j := i; j < i+end; j++ {
			if out[j] != '\n' {
				out[j] = ' '
			}
		}
		i += end - 1
	}
	return out
}

// sqlUnquote turns `"billing"."Invoices"` into billing.Invoices.
func sqlUnquote(name string) string {
	parts := strings.Split(name, ".")
	for i, p := range parts {
		p = strings.TrimSpace(p)
		if len(p) >= 2 && strings.ContainsRune("\"`[", rune(p[0])) {
			p = p[1 : len(p)-1]
		}
		parts[i] = p
	}
	return strings.Join(parts, ".")
}
