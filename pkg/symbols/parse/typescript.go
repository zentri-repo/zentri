// SPDX-License-Identifier: Apache-2.0

package parse

import (
	"slices"
	"strings"

	gts "github.com/odvcencio/gotreesitter"

	"zentri.dev/zentri/pkg/symbols"
)

// tsParser reads TypeScript, TSX and JavaScript with the pool's grammar.
func tsParser(pool func() *gts.ParserPool) parseFunc {
	return func(f *file) ([]symbols.Symbol, error) {
		return parseTree(f, pool(), func(t *tree) []symbols.Symbol { return (&jsWalk{tree: t}).run() })
	}
}

// jsWalk collects the exports of one module.
type jsWalk struct {
	*tree
	// locals maps each top-level declaration's name to its declaration,
	// so `export default Foo` and `export { foo as bar }` can find it.
	locals map[string]jsLocal
	out    []symbols.Symbol
}

type jsLocal struct {
	stmt *gts.Node // the top-level statement, for the doc comment
	decl *gts.Node
}

func (w *jsWalk) run() []symbols.Symbol {
	w.locals = make(map[string]jsLocal)
	for stmt := range named(w.root) {
		if w.kind(stmt) != "export_statement" {
			w.declare(stmt, stmt)
		}
	}
	for stmt := range named(w.root) {
		if w.kind(stmt) == "export_statement" {
			w.export(stmt)
		}
	}
	w.routes()
	return w.out
}

// declare records the names that decl, inside top-level statement stmt,
// declares.
func (w *jsWalk) declare(stmt, decl *gts.Node) {
	switch w.kind(decl) {
	case "lexical_declaration", "variable_declaration":
		for d := range named(decl) {
			if w.kind(d) == "variable_declarator" {
				w.locals[w.text(w.field(d, "name"))] = jsLocal{stmt, d}
			}
		}
	case "ambient_declaration":
		for d := range named(decl) {
			w.declare(stmt, d)
		}
	default:
		if name := w.field(decl, "name"); name != nil {
			w.locals[w.text(name)] = jsLocal{stmt, decl}
		}
	}
}

func (w *jsWalk) export(stmt *gts.Node) {
	if decl := w.field(stmt, "declaration"); decl != nil {
		w.exportDecl(stmt, decl, "")
		return
	}
	if v := w.field(stmt, "value"); v != nil {
		// export default foo; an anonymous default has no name to index.
		if w.kind(v) == "identifier" {
			w.exportLocal(w.text(v), w.text(v))
		}
		return
	}
	if w.field(stmt, "source") != nil {
		return // a re-export; the module that declares it indexes it
	}
	for c := range named(stmt) {
		if w.kind(c) != "export_clause" {
			continue
		}
		for spec := range named(c) {
			if w.kind(spec) != "export_specifier" {
				continue
			}
			local := w.text(w.field(spec, "name"))
			name := local
			if alias := w.field(spec, "alias"); alias != nil {
				name = w.text(alias)
			}
			if name != "default" {
				w.exportLocal(local, name)
			}
		}
	}
}

func (w *jsWalk) exportLocal(local, name string) {
	if l, ok := w.locals[local]; ok {
		w.exportDecl(l.stmt, l.decl, name)
	}
}

// exportDecl adds the record for one exported declaration. stmt is the
// statement whose text starts the signature and whose comment is the doc.
// name, when set, replaces the declared name.
func (w *jsWalk) exportDecl(stmt, decl *gts.Node, name string) {
	declName := w.text(w.field(decl, "name"))
	if name == "" {
		name = declName
	}
	var k symbols.Kind
	body := w.field(decl, "body")
	start := stmt
	switch w.kind(decl) {
	case "function_declaration", "generator_function_declaration", "function_signature", "function_expression", "function":
		k = jsKind(w.file, name)
	case "class_declaration", "abstract_class_declaration", "class", "interface_declaration", "enum_declaration":
		k = symbols.Type
	case "type_alias_declaration":
		k, body = symbols.Type, nil
	case "ambient_declaration":
		for d := range named(decl) {
			w.exportDecl(stmt, d, name)
		}
		return
	case "lexical_declaration", "variable_declaration":
		for d := range named(decl) {
			if w.kind(d) == "variable_declarator" {
				w.exportDecl(stmt, d, name)
			}
		}
		return
	case "variable_declarator":
		k, body = w.declaratorKind(name, w.field(decl, "value"))
		if k == "" {
			return
		}
		if w.declarators(decl.Parent()) > 1 {
			start = decl // const a = ..., b = ...: start at this one
		}
	default:
		return
	}
	if name == "" {
		return
	}
	sig := w.upTo(start, body)
	if start != stmt && w.kind(start) == "variable_declarator" {
		sig = "const " + sig
	}
	w.out = append(w.out, w.symbol(k, name, sig, w.docBefore(stmt)))
}

// declaratorKind is the kind of an exported const: a function value is a
// func, a capitalized name in .tsx or .jsx is a component whatever its
// value, and anything else is not indexed. body is where its signature
// ends, or nil for the whole statement.
func (w *jsWalk) declaratorKind(name string, value *gts.Node) (symbols.Kind, *gts.Node) {
	k := jsKind(w.file, name)
	switch w.kind(value) {
	case "arrow_function", "function_expression", "function", "generator_function":
		return k, w.field(value, "body")
	}
	if k == symbols.Component {
		return k, nil // React.memo(Button), styled.div`...`: the whole statement
	}
	return "", nil
}

func (w *jsWalk) declarators(decl *gts.Node) int {
	if decl == nil {
		return 0
	}
	n := 0
	for d := range named(decl) {
		if w.kind(d) == "variable_declarator" {
			n++
		}
	}
	return n
}

// expressMethods are the router calls that register a route, as in
// app.get('/users', handler).
var expressMethods = []string{"get", "post", "put", "patch", "delete", "head", "options", "all"}

// routeHandlers are the node types an Express handler argument can have.
var routeHandlers = []string{"arrow_function", "function_expression", "function", "identifier", "member_expression", "call_expression"}

// routes finds Express-style route registrations anywhere in the module.
func (w *jsWalk) routes() {
	for call := range w.descendants(w.root, "call_expression") {
		fn := w.field(call, "function")
		if w.kind(fn) != "member_expression" {
			continue
		}
		method := w.text(w.field(fn, "property"))
		if !slices.Contains(expressMethods, method) || httpClients[w.lastName(w.field(fn, "object"))] {
			continue
		}
		var args []*gts.Node
		for a := range named(w.field(call, "arguments")) {
			if w.kind(a) != "comment" {
				args = append(args, a)
			}
		}
		if len(args) < 2 || !slices.Contains(routeHandlers, w.kind(args[len(args)-1])) {
			continue
		}
		p, ok := w.stringValue(args[0])
		if !ok || !strings.HasPrefix(p, "/") {
			continue
		}
		w.out = append(w.out, w.symbol(symbols.Route, routeName(method, p), w.firstLine(call), ""))
	}
}

// lastName is the last identifier of a receiver: app for app, router for
// this.router.
func (w *jsWalk) lastName(n *gts.Node) string {
	switch w.kind(n) {
	case "identifier", "this":
		return w.text(n)
	case "member_expression":
		return w.text(w.field(n, "property"))
	}
	return ""
}
