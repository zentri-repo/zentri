// SPDX-License-Identifier: Apache-2.0

package parse

import (
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"zentri.dev/zentri/pkg/symbols"
)

// A role reads a file whose path says what it is, beyond its language. It
// returns false when the path does not have the role.
type role func(f *file) ([]symbols.Symbol, bool)

// pathRoles are tried in order. A file with none of them gets its
// language's records.
var pathRoles = []role{testFile, migrationFile, nextAppRoute, nextPagesAPI}

// symbolsOf is every record of f, before dedupe and the cap.
func symbolsOf(f *file) []symbols.Symbol {
	for _, r := range pathRoles {
		if syms, ok := r(f); ok {
			return syms
		}
	}
	return f.langSymbols()
}

// langSymbols is f's records as its language reads them: the parser's, or
// the regexes' when the parser rejects the file.
func (f *file) langSymbols() []symbols.Symbol {
	syms, err := f.parse()
	if err != nil && f.lang.fallback != nil {
		syms = f.lang.fallback(f)
	}
	return syms
}

// testFile gives no records for tests and fixtures, which declare no API
// other code calls: Go _test.go files, Python test_*.py, *_test.py and
// conftest.py, JS and TS *.test.* and *.spec.*, and anything under a
// testdata, __tests__, __mocks__ or __fixtures__ directory.
func testFile(f *file) ([]symbols.Symbol, bool) {
	dir, base := path.Split(f.path)
	for seg := range strings.SplitSeq(dir, "/") {
		switch seg {
		case "testdata", "__tests__", "__mocks__", "__fixtures__":
			return nil, true
		}
	}
	stem := strings.TrimSuffix(base, path.Ext(base))
	switch f.lang.name {
	case "go":
		return nil, strings.HasSuffix(stem, "_test")
	case "python":
		return nil, strings.HasPrefix(stem, "test_") || strings.HasSuffix(stem, "_test") || stem == "conftest"
	case "typescript", "tsx", "javascript", "jsx":
		return nil, strings.HasSuffix(stem, ".test") || strings.HasSuffix(stem, ".spec")
	}
	return nil, false
}

// migrationFile reads a schema migration: a .sql file, or a file whose name
// starts with a digit, under a migrations, migration or migrate directory,
// or any file under alembic/versions. It gives one migration record and
// the tables its SQL creates or alters. Its functions (up, down, upgrade)
// are the same in every migration, so they are left out.
func migrationFile(f *file) ([]symbols.Symbol, bool) {
	dir, base := path.Split(f.path)
	dir = strings.TrimSuffix(dir, "/")
	stem := strings.TrimSuffix(base, path.Ext(base))
	if stem == "" || strings.HasPrefix(base, "_") || strings.HasPrefix(base, ".") {
		return nil, false
	}
	segs := strings.Split(dir, "/")
	inDir := slices.ContainsFunc(segs, func(s string) bool { return s == "migrations" || s == "migration" || s == "migrate" })
	alembic := strings.HasSuffix("/"+dir, "/alembic/versions")
	startsWithDigit := unicode.IsDigit(rune(stem[0]))
	isMigration := alembic || inDir && (path.Ext(base) == ".sql" || startsWithDigit)
	if !isMigration {
		return nil, false
	}
	// Prisma writes 20240101_init/migration.sql and Diesel writes
	// 2024-01-01-000000_init/up.sql: the directory names the migration.
	if parent := path.Base(dir); !strings.ContainsFunc(stem, unicode.IsDigit) && strings.ContainsFunc(parent, unicode.IsDigit) {
		stem = parent
	}
	return append([]symbols.Symbol{f.symbol(symbols.Migration, stem, "", "")}, sqlTables(f)...), true
}

// nextMethods are the HTTP methods a Next.js route handler can export.
var nextMethods = []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"}

var (
	nextMethodExport = regexp.MustCompile(`\bexport[ \t]+(?:async[ \t]+)?(?:function[ \t]*\*?|const|let|var)[ \t]+(GET|HEAD|POST|PUT|PATCH|DELETE|OPTIONS)\b`)
	nextListExport   = regexp.MustCompile(`\bexport[ \t]*(?:(?:const|let|var)[ \t]*)?\{([^}]*)\}`)
)

// nextAppRoute reads a Next.js App Router handler, app/**/route.ts: each
// HTTP method it exports is a route at the file's directory. Route groups
// "(name)" and slots "@name" are not part of the URL, and a "_private"
// directory is not routed at all.
func nextAppRoute(f *file) ([]symbols.Symbol, bool) {
	segs := strings.Split(f.path, "/")
	base := segs[len(segs)-1]
	if !jsFamily(f) || strings.TrimSuffix(base, path.Ext(base)) != "route" {
		return nil, false
	}
	app := slices.Index(segs, "app")
	if app < 0 {
		return nil, false
	}
	var url []string
	for _, s := range segs[app+1 : len(segs)-1] {
		switch {
		case strings.HasPrefix(s, "_"):
			return nil, false
		case strings.HasPrefix(s, "(") && strings.HasSuffix(s, ")"), strings.HasPrefix(s, "@"):
			continue
		}
		url = append(url, s)
	}
	exported := map[string]bool{}
	for _, m := range nextMethodExport.FindAllSubmatch(f.src, -1) {
		exported[string(m[1])] = true
	}
	for _, m := range nextListExport.FindAllSubmatch(f.src, -1) {
		for item := range strings.SplitSeq(string(m[1]), ",") {
			// "GET", "handler as GET", or "a: GET" in a destructuring export.
			if fs := strings.Fields(strings.ReplaceAll(item, ":", " ")); len(fs) > 0 {
				exported[fs[len(fs)-1]] = true
			}
		}
	}
	var methods []string
	for _, m := range nextMethods {
		if exported[m] {
			methods = append(methods, m)
		}
	}
	return routeFile(f, "/"+strings.Join(url, "/"), methods, methods), true
}

var nextDefaultExport = regexp.MustCompile(`(?m)\bexport[ \t]+default[ \t]+(?:(?:async[ \t]+)?function\b[ \t]*\*?[ \t]*(` + jsIdent + `)|(` + jsIdent + `)[ \t]*;?[ \t]*$)`)

// nextPagesAPI reads a Next.js Pages Router API route, pages/api/**: its
// default export handles every method at the file's path, with a trailing
// /index dropped.
func nextPagesAPI(f *file) ([]symbols.Symbol, bool) {
	segs := strings.Split(f.path, "/")
	i := slices.Index(segs, "pages")
	if !jsFamily(f) || i < 0 || i+2 >= len(segs) || segs[i+1] != "api" {
		return nil, false
	}
	url := slices.Clone(segs[i+1:])
	last := len(url) - 1
	url[last] = strings.TrimSuffix(url[last], path.Ext(url[last]))
	if url[last] == "index" {
		url = url[:last]
	}
	for _, s := range url {
		if strings.HasPrefix(s, "_") {
			return nil, false
		}
	}
	var handler string
	if m := nextDefaultExport.FindSubmatch(f.src); m != nil {
		handler = firstNonEmpty(string(m[1]), string(m[2]))
	}
	return routeFile(f, "/"+strings.Join(url, "/"), []string{""}, []string{handler}), true
}

// routeFile gives one route per method at url, then the file's other
// records. handlers[i] names the function that handles methods[i], or is
// empty. The route takes its handler's signature and doc, and the handler
// is dropped: every route file has one, under the same name.
func routeFile(f *file, url string, methods, handlers []string) []symbols.Symbol {
	syms := f.langSymbols()
	isHandler := func(s symbols.Symbol) bool {
		return (s.Kind == symbols.Func || s.Kind == symbols.Component) && slices.Contains(handlers, s.Name)
	}
	out := make([]symbols.Symbol, 0, len(methods)+len(syms))
	for i, m := range methods {
		r := f.symbol(symbols.Route, routeName(m, url), "", "")
		if j := slices.IndexFunc(syms, func(s symbols.Symbol) bool { return isHandler(s) && s.Name == handlers[i] }); j >= 0 {
			r.Signature, r.Doc = syms[j].Signature, syms[j].Doc
		}
		out = append(out, r)
	}
	for _, s := range syms {
		if !isHandler(s) {
			out = append(out, s)
		}
	}
	return out
}

func jsFamily(f *file) bool {
	switch f.lang.name {
	case "typescript", "tsx", "javascript", "jsx":
		return true
	}
	return false
}
