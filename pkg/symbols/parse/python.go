// SPDX-License-Identifier: Apache-2.0

package parse

import (
	"slices"
	"strings"

	gts "github.com/odvcencio/gotreesitter"

	"zentri.dev/zentri/pkg/symbols"
)

func pyFile(f *file) ([]symbols.Symbol, error) {
	return parseTree(f, pyPool(), pyWalk)
}

// pyWalk collects a module's public top-level functions and classes and
// the routes its decorators register.
func pyWalk(t *tree) []symbols.Symbol {
	all := pyAll(t)
	var out []symbols.Symbol
	for n := range named(t.root) {
		def := n
		if t.kind(n) == "decorated_definition" {
			def = t.field(n, "definition")
		}
		var k symbols.Kind
		switch t.kind(def) {
		case "function_definition":
			k = symbols.Func
		case "class_definition":
			k = symbols.Type
		default:
			continue
		}
		name := t.text(t.field(def, "name"))
		if strings.HasPrefix(name, "_") && !all[name] {
			continue
		}
		out = append(out, t.symbol(k, name, pySignature(t, def), pyDocstring(t, def)))
	}
	for d := range t.descendants(t.root, "decorator") {
		out = append(out, pyRoutes(t, d)...)
	}
	return out
}

// pyAll is the set of names in the module's __all__ list or tuple.
func pyAll(t *tree) map[string]bool {
	all := make(map[string]bool)
	for n := range named(t.root) {
		stmts := []*gts.Node{n}
		if t.kind(n) == "expression_statement" {
			stmts = slices.Collect(named(n))
		}
		for _, a := range stmts {
			if k := t.kind(a); k != "assignment" && k != "augmented_assignment" {
				continue
			}
			if t.text(t.field(a, "left")) != "__all__" {
				continue
			}
			right := t.field(a, "right")
			if k := t.kind(right); k != "list" && k != "tuple" {
				continue
			}
			for s := range named(right) {
				if v, ok := t.stringValue(s); ok {
					all[v] = true
				}
			}
		}
	}
	return all
}

// pySignature is a def or class line: its text up to the body, without the
// colon.
func pySignature(t *tree, def *gts.Node) string {
	sig := strings.TrimSpace(t.upTo(def, t.field(def, "body")))
	return strings.TrimSuffix(sig, ":")
}

// pyDocstring is the string literal that opens a def or class body.
func pyDocstring(t *tree, def *gts.Node) string {
	body := t.field(def, "body")
	if body == nil {
		return ""
	}
	for first := range named(body) {
		if t.kind(first) == "comment" {
			continue
		}
		if t.kind(first) == "expression_statement" && first.ChildCount() > 0 {
			first = first.Child(0)
		}
		s, _ := t.stringValue(first)
		return s
	}
	return ""
}

// pyRoutes reads a route decorator: @app.get("/x") and @router.post("/x")
// name their method, and @app.route("/x", methods=["GET", "POST"]) lists
// its methods, or has none for a route that takes any method.
func pyRoutes(t *tree, d *gts.Node) []symbols.Symbol {
	var call *gts.Node
	for c := range named(d) {
		call = c
		break
	}
	if t.kind(call) != "call" {
		return nil
	}
	fn := t.field(call, "function")
	if t.kind(fn) != "attribute" {
		return nil
	}
	method := t.text(t.field(fn, "attribute"))
	routeCall := method == "route" || method == "api_route"
	if !routeCall && !slices.Contains(pyRouteMethods, method) {
		return nil
	}
	var p string
	var methods []string
	for a := range named(t.field(call, "arguments")) {
		switch t.kind(a) {
		case "comment":
		case "keyword_argument":
			if t.text(t.field(a, "name")) == "methods" {
				for m := range named(t.field(a, "value")) {
					if v, ok := t.stringValue(m); ok {
						methods = append(methods, v)
					}
				}
			}
		default:
			if p == "" {
				p, _ = t.stringValue(a)
				if !strings.HasPrefix(p, "/") {
					return nil
				}
			}
		}
	}
	if p == "" {
		return nil
	}
	switch {
	case !routeCall:
		methods = []string{method}
	case len(methods) == 0:
		methods = []string{""}
	}
	sig := t.firstLine(d)
	var doc string
	if parent := d.Parent(); t.kind(parent) == "decorated_definition" {
		doc = pyDocstring(t, t.field(parent, "definition"))
	}
	out := make([]symbols.Symbol, 0, len(methods))
	for _, m := range methods {
		out = append(out, t.symbol(symbols.Route, routeName(m, p), sig, doc))
	}
	return out
}
