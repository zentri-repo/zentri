// SPDX-License-Identifier: Apache-2.0

package parse

import (
	"go/ast"
	"go/parser"
	"go/token"

	"zentri.dev/zentri/pkg/symbols"
)

// goFile reads a Go file with go/parser: exported functions, methods on
// exported types, and exported types. Routes come from goRoutes, since a
// route is a string argument the syntax tree knows nothing special about.
func goFile(f *file) ([]symbols.Symbol, error) {
	fset := token.NewFileSet()
	af, err := parser.ParseFile(fset, f.path, f.src, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	tf := fset.File(af.Pos())
	text := func(from, to token.Pos) string {
		start, end := tf.Offset(from), tf.Offset(to)
		return string(f.src[start:min(end, start+sigWindow)])
	}
	var out []symbols.Symbol
	for _, d := range af.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			name := d.Name.Name
			if !ast.IsExported(name) {
				continue
			}
			if d.Recv != nil && len(d.Recv.List) > 0 {
				recv := recvName(d.Recv.List[0].Type)
				if !ast.IsExported(recv) {
					continue
				}
				name = recv + "." + name
			}
			end := d.End()
			if d.Body != nil {
				end = d.Body.Lbrace
			}
			out = append(out, f.symbol(symbols.Func, name, text(d.Pos(), end), d.Doc.Text()))
		case *ast.GenDecl:
			if d.Tok != token.TYPE {
				continue
			}
			for _, s := range d.Specs {
				ts, ok := s.(*ast.TypeSpec)
				if !ok || !ast.IsExported(ts.Name.Name) {
					continue
				}
				end := ts.End()
				switch t := ts.Type.(type) {
				case *ast.StructType:
					end = t.Fields.Opening
				case *ast.InterfaceType:
					end = t.Methods.Opening
				}
				doc := ts.Doc
				if doc == nil && len(d.Specs) == 1 {
					doc = d.Doc
				}
				out = append(out, f.symbol(symbols.Type, ts.Name.Name, "type "+text(ts.Pos(), end), doc.Text()))
			}
		}
	}
	return append(out, scan(f, goRoutes)...), nil
}

// recvName is the type name in a method receiver: T for T, *T, T[K] and
// (*T[K, V]).
func recvName(e ast.Expr) string {
	for {
		switch t := e.(type) {
		case *ast.Ident:
			return t.Name
		case *ast.StarExpr:
			e = t.X
		case *ast.ParenExpr:
			e = t.X
		case *ast.IndexExpr:
			e = t.X
		case *ast.IndexListExpr:
			e = t.X
		default:
			return ""
		}
	}
}
