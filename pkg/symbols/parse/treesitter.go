// SPDX-License-Identifier: Apache-2.0

package parse

import (
	"errors"
	"fmt"
	"iter"
	"strings"
	"sync"
	"time"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars/javascript"
	"github.com/odvcencio/gotreesitter/grammars/python"
	"github.com/odvcencio/gotreesitter/grammars/tsx"
	"github.com/odvcencio/gotreesitter/grammars/typescript"

	"zentri.dev/zentri/pkg/symbols"
)

const (
	// parseTimeout is how long tree-sitter may parse one file. A parse that
	// runs out of time is rejected and the file falls back to regexes. The
	// largest hand-written 1 MiB files measured parse in under half of it.
	parseTimeout = time.Second
	// parseDeadline is when parseTree stops waiting for a parse. Tree-sitter
	// checks its timeout only between parse steps, and a single step can
	// run far past it: closing a JSX element with 40,000 attributes takes
	// seconds and 170,000 take most of a minute, as flattening the
	// attribute list is quadratic. The grace past parseTimeout lets a parse
	// that does stop on time finish on its own.
	parseDeadline = parseTimeout + parseTimeout/4
)

// lazyPool builds a language's parser pool on first use, so a commit that
// touches no Python never loads the Python grammar.
func lazyPool(lang func() *gts.Language) func() *gts.ParserPool {
	return sync.OnceValue(func() *gts.ParserPool {
		return gts.NewParserPool(lang(), gts.WithParserPoolTimeoutMicros(uint64(parseTimeout/time.Microsecond)))
	})
}

var (
	tsPool  = lazyPool(typescript.Language)
	tsxPool = lazyPool(tsx.Language)
	jsPool  = lazyPool(javascript.Language)
	pyPool  = lazyPool(python.Language)
)

var errRejected = errors.New("syntax error or parse limit")

// tree is one file and its syntax tree, valid only inside the walk that
// parseTree runs.
type tree struct {
	*file
	grammar *gts.Language
	root    *gts.Node
}

// parseTree parses f with the pool's grammar and walks the tree. A tree with
// a syntax error, or one the parser stopped early, is rejected rather than
// half read, so the file falls back to regexes.
func parseTree(f *file, pool *gts.ParserPool, walk func(t *tree) []symbols.Symbol) ([]symbols.Symbol, error) {
	tr, err := parseBefore(pool, f.src, parseDeadline)
	if err != nil {
		return nil, err
	}
	defer tr.Release()
	root := tr.RootNode()
	if root == nil || root.HasError() || tr.ParseStoppedEarly() {
		return nil, errRejected
	}
	return walk(&tree{file: f, grammar: pool.Language(), root: root}), nil
}

// parseBefore parses src with pool, or gives up after d. A parse it gives
// up on runs to its end on its own goroutine and releases its tree there;
// the process that runs a commit hook exits soon after, so nothing waits on
// it.
func parseBefore(pool *gts.ParserPool, src []byte, d time.Duration) (*gts.Tree, error) {
	type result struct {
		tree *gts.Tree
		err  error
	}
	// done is unbuffered: a result is handed over only while parseBefore
	// still waits, and otherwise the goroutine sees abandon and releases it.
	done := make(chan result)
	abandon := make(chan struct{})
	go func() {
		var r result
		defer func() {
			// A panic here is on a goroutine of its own, out of reach of
			// the recover in file.parse, and would end the process.
			if v := recover(); v != nil {
				r = result{err: fmt.Errorf("tree-sitter: panic: %v", v)}
			}
			select {
			case done <- r:
			case <-abandon:
				if r.tree != nil {
					r.tree.Release()
				}
			}
		}()
		r.tree, r.err = pool.Parse(src)
	}()
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case r := <-done:
		return r.tree, r.err
	case <-timer.C:
		close(abandon)
		return nil, errRejected
	}
}

func (t *tree) kind(n *gts.Node) string { return n.Type(t.grammar) }

func (t *tree) field(n *gts.Node, name string) *gts.Node {
	if n == nil {
		return nil
	}
	return n.ChildByFieldName(name, t.grammar)
}

func (t *tree) text(n *gts.Node) string {
	if n == nil {
		return ""
	}
	return n.Text(t.src)
}

// upTo is n's source up to the start of body, or all of n without one. It
// is a declaration's signature: the text before its block.
func (t *tree) upTo(n, body *gts.Node) string {
	start, end := n.StartByte(), n.EndByte()
	if body != nil && body.StartByte() >= start {
		end = body.StartByte()
	}
	return string(t.src[start:min(end, start+sigWindow)])
}

// firstLine is n's first line of source.
func (t *tree) firstLine(n *gts.Node) string {
	s := t.upTo(n, nil)
	line, _, _ := strings.Cut(s, "\n")
	return line
}

// named yields n's named children. Children materializes them all at once;
// Child(i) on a node with many children, such as a long array literal, is
// slow enough per call that walking them one index at a time takes
// seconds on a 1 MiB file.
func named(n *gts.Node) iter.Seq[*gts.Node] {
	return func(yield func(*gts.Node) bool) {
		for _, c := range n.Children() {
			if c.IsNamed() && !yield(c) {
				return
			}
		}
	}
}

// descendants yields every node under n of type typ, without recursion, so
// deep nesting cannot overflow the stack.
func (t *tree) descendants(n *gts.Node, typ string) iter.Seq[*gts.Node] {
	return func(yield func(*gts.Node) bool) {
		stack := []*gts.Node{n}
		for len(stack) > 0 {
			c := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if t.kind(c) == typ && !yield(c) {
				return
			}
			children := c.Children()
			for i := len(children) - 1; i >= 0; i-- {
				if children[i].IsNamed() {
					stack = append(stack, children[i])
				}
			}
		}
	}
}

// stringValue is the content of a string literal node, without quotes or
// prefixes. It returns false for a string with interpolation, whose value
// is not known until run time.
func (t *tree) stringValue(n *gts.Node) (string, bool) {
	switch t.kind(n) {
	case "string", "template_string":
	default:
		return "", false
	}
	var b strings.Builder
	for c := range named(n) {
		switch t.kind(c) {
		case "string_fragment", "string_content", "escape_sequence":
			b.WriteString(t.text(c))
		case "string_start", "string_end", "comment":
		default:
			return "", false // template_substitution, interpolation
		}
	}
	return b.String(), true
}

// docBefore is the comment block that ends on the line just above n, with
// comment markers removed: a run of // or # lines, or one /** */ block.
func (t *tree) docBefore(n *gts.Node) string {
	var lines []string
	row := n.StartPoint().Row
	for c := n.PrevSibling(); c != nil && t.kind(c) == "comment" && c.EndPoint().Row+1 == row; c = c.PrevSibling() {
		lines = append(lines, cleanComment(t.text(c)))
		row = c.StartPoint().Row
		if strings.HasPrefix(t.text(c), "/*") {
			break
		}
	}
	for i, j := 0, len(lines)-1; i < j; i, j = i+1, j-1 {
		lines[i], lines[j] = lines[j], lines[i]
	}
	return strings.Join(lines, "\n")
}

// cleanComment strips comment markers from one comment node. A JSDoc block
// stops at its first @tag.
func cleanComment(c string) string {
	if body, ok := strings.CutPrefix(c, "/*"); ok {
		body = strings.TrimSuffix(strings.TrimPrefix(body, "*"), "*/")
		var out []string
		for line := range strings.Lines(body) {
			line = strings.TrimSpace(line)
			line = strings.TrimSpace(strings.TrimPrefix(line, "*"))
			if strings.HasPrefix(line, "@") {
				break
			}
			out = append(out, line)
		}
		return strings.Join(out, "\n")
	}
	c = strings.TrimLeft(c, "/#!")
	return strings.TrimSpace(c)
}
