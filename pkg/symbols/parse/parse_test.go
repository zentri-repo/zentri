// SPDX-License-Identifier: Apache-2.0

package parse_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"zentri.dev/zentri/pkg/symbols"
	"zentri.dev/zentri/pkg/symbols/parse"
)

var update = flag.Bool("update", false, "rewrite the .golden.json files from the parser's output")

// testdata holds one input per case. A file's path relative to testdata is
// the path File sees, so next/app/api/users/[id]/route.ts reads as a
// Next.js route. Each input's records are in <input>.golden.json. The
// changed directory holds <name>.base.<ext> and <name>.head.<ext> pairs for
// Changed, a missing base meaning a new file.
const testdata = "../testdata"

func TestFileGolden(t *testing.T) {
	for rel, src := range inputs(t) {
		if strings.HasPrefix(rel, "changed/") {
			continue
		}
		t.Run(rel, func(t *testing.T) {
			checkGolden(t, rel, parse.File(rel, src))
		})
	}
}

func TestChangedGolden(t *testing.T) {
	heads, err := filepath.Glob(filepath.Join(testdata, "changed", "*.head.*"))
	if err != nil || len(heads) == 0 {
		t.Fatalf("no changed cases: %v", err)
	}
	for _, head := range heads {
		name := strings.Replace(filepath.Base(head), ".head.", ".", 1)
		rel := "changed/" + name
		t.Run(rel, func(t *testing.T) {
			base, err := os.ReadFile(strings.Replace(head, ".head.", ".base.", 1))
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				t.Fatal(err)
			}
			checkGolden(t, rel, parse.Changed(rel, base, readFile(t, head)))
		})
	}
}

// inputs maps each testdata input's slash path to its content.
func inputs(tb testing.TB) map[string][]byte {
	tb.Helper()
	out := map[string][]byte{}
	err := filepath.WalkDir(testdata, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasSuffix(p, ".golden.json") {
			return err
		}
		rel, err := filepath.Rel(testdata, p)
		if err != nil {
			return err
		}
		out[filepath.ToSlash(rel)] = readFile(tb, p)
		return nil
	})
	if err != nil {
		tb.Fatal(err)
	}
	return out
}

func checkGolden(t *testing.T, rel string, got []symbols.Symbol) {
	t.Helper()
	for _, s := range got {
		if err := s.Validate(); err != nil {
			t.Errorf("%s %q fails Validate: %v", s.Kind, s.Name, err)
		}
	}
	if got == nil {
		got = []symbols.Symbol{}
	}
	b, err := json.MarshalIndent(got, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	b = append(b, '\n')
	golden := filepath.Join(testdata, filepath.FromSlash(rel)+".golden.json")
	if *update {
		if err := os.WriteFile(golden, b, 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	if want := readFile(t, golden); !bytes.Equal(b, want) {
		t.Errorf("records differ from %s (rerun with -update to accept):\ngot:\n%s", golden, b)
	}
}

func readFile(tb testing.TB, p string) []byte {
	tb.Helper()
	b, err := os.ReadFile(p) //nolint:gosec // test inputs under testdata
	if err != nil {
		tb.Fatal(err)
	}
	return b
}

func TestFileRejectsBadPaths(t *testing.T) {
	src := []byte("package x\n\nfunc Exported() {}\n")
	for _, p := range []string{"", "/abs/x.go", "../x.go", "a/../../x.go", "a\x00b.go", "bad\xff.go"} {
		if got := parse.File(p, src); got != nil {
			t.Errorf("File(%q) = %v, want nil", p, got)
		}
	}
	if got := parse.File(`a\b.go`, src); len(got) != 1 || got[0].Path != "a/b.go" {
		t.Errorf(`File("a\\b.go") = %v, want one record at a/b.go`, got)
	}
}

// TestFileFallsBackPastOneMiB checks that a file too large to parse still
// gives its exports, from the regexes.
func TestFileFallsBackPastOneMiB(t *testing.T) {
	src := tsModule(1<<20 + 1)
	got := parse.File("big.ts", src)
	if len(got) == 0 {
		t.Fatal("no records from a file over 1 MiB")
	}
	want := map[string]bool{"parseInvoice0": false, "Invoice0": false, "GET /invoices0/:id": false}
	for _, s := range got {
		if _, ok := want[s.Name]; ok {
			want[s.Name] = true
		}
		if s.Doc != "" {
			t.Errorf("%s has doc %q; the fallback reads no docs, so the file was parsed", s.Name, s.Doc)
		}
	}
	for name, found := range want {
		if !found {
			t.Errorf("no record for %s", name)
		}
	}
}

// TestFileBoundsSlowParse checks that a file tree-sitter takes far too long
// on still gives its records inside the commit hook's 5 s budget. Closing a
// JSX element with this many attributes takes tree-sitter about 13 s, in one
// step that its own timeout does not interrupt.
func TestFileBoundsSlowParse(t *testing.T) {
	src := []byte("export const Wide = () => <div " + strings.Repeat("a={1} ", 512<<10/6) + "/>;\n")
	start := time.Now()
	got := parse.File("wide.tsx", src)
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("File took %v, over the 5 s budget", d)
	}
	if len(got) != 1 || got[0].Name != "Wide" || got[0].Kind != symbols.Component {
		t.Errorf("File = %+v, want the component Wide", got)
	}
}

func TestFileDedupesAndCaps(t *testing.T) {
	var b strings.Builder
	b.WriteString("package big\n\n")
	for i := range symbols.MaxPerSnapshot + 500 {
		fmt.Fprintf(&b, "func Exported%d() {}\n", i)
	}
	got := parse.File("big.go", []byte(b.String()))
	if len(got) != symbols.MaxPerSnapshot {
		t.Fatalf("got %d records, want the cap of %d", len(got), symbols.MaxPerSnapshot)
	}
	if got[0].Name != "Exported0" {
		t.Errorf("first record is %s, want Exported0", got[0].Name)
	}

	// Two declarations of one name, as TypeScript overloads are, give
	// the first one's record.
	dup := parse.File("o.ts", []byte("export function f(a: string): string;\nexport function f(a: number): number;\nexport function f(a: any) { return a; }\n"))
	if len(dup) != 1 || dup[0].Signature != "export function f(a: string): string;" {
		t.Errorf("overloads gave %+v, want one record with the first signature", dup)
	}
}

// FuzzFile checks that File and Changed never panic and that every record
// they return passes Validate. go test runs the seeds; go test -fuzz
// explores from them.
func FuzzFile(f *testing.F) {
	for rel, src := range inputs(f) {
		f.Add(rel, src)
	}
	f.Add("x.go", []byte("package x\nfunc (*) F() {}\nfunc (a.B) C() {}\ntype"))
	f.Add("x.ts", []byte("export default function () {}\nexport { a as default };\nexport const [a, b] = c;"))
	f.Add("app/route.tsx", []byte("export { x as GET, : , }\nexport const { POST } = h;"))
	f.Add("x.py", []byte("@app.route(methods=['GET'])\ndef f(): pass\n__all__ = [x, 'y', f'z']"))
	f.Add("migrations/1.sql", []byte("CREATE TABLE \"\" (); ALTER TABLE . ;/*"))
	f.Fuzz(func(t *testing.T, path string, src []byte) {
		for _, s := range parse.File(path, src) {
			if err := s.Validate(); err != nil {
				t.Fatalf("File: %s %q: %v", s.Kind, s.Name, err)
			}
		}
		for _, s := range parse.Changed(path, src[:len(src)/2], src) {
			if err := s.Validate(); err != nil {
				t.Fatalf("Changed: %s %q: %v", s.Kind, s.Name, err)
			}
		}
	})
}

// tsModule is a TypeScript module of at least n bytes with unique exports,
// the shape of a large generated client or a bundled API surface.
func tsModule(n int) []byte {
	var b bytes.Buffer
	b.WriteString("import express from \"express\";\nconst app = express();\n\n")
	for i := 0; b.Len() < n; i++ {
		fmt.Fprintf(&b, `/** Parses invoice %[1]d from JSON. */
export function parseInvoice%[1]d(raw: string, opts?: { strict: boolean }): Invoice%[1]d {
  const v = JSON.parse(raw) as Invoice%[1]d;
  if (opts?.strict && !v.id) {
    throw new Error("missing id");
  }
  return { ...v, lines: v.lines.map((l) => ({ amount: l.amount * 2 })) };
}

export interface Invoice%[1]d {
  id: string;
  lines: { amount: number }[];
}

export const total%[1]d = (inv: Invoice%[1]d): number => inv.lines.reduce((s, l) => s + l.amount, 0);

app.get("/invoices%[1]d/:id", (req, res) => res.json(parseInvoice%[1]d(req.body)));

`, i)
	}
	return b.Bytes()
}

// goModule is a Go file of at least n bytes with unique exports.
func goModule(n int) []byte {
	var b bytes.Buffer
	b.WriteString("package big\n\nimport \"net/http\"\n\n")
	for i := 0; b.Len() < n; i++ {
		fmt.Fprintf(&b, `// Invoice%[1]d is a bill.
type Invoice%[1]d struct {
	ID    string
	Lines []int
}

// Total%[1]d adds up the lines.
func (inv *Invoice%[1]d) Total%[1]d() int {
	t := 0
	for _, l := range inv.Lines {
		t += l
	}
	return t
}

// Parse%[1]d reads an invoice.
func Parse%[1]d(b []byte, mux *http.ServeMux) (*Invoice%[1]d, error) {
	mux.HandleFunc("GET /invoices%[1]d/{id}", nil)
	if len(b) == 0 {
		return nil, nil
	}
	return &Invoice%[1]d{ID: string(b)}, nil
}

`, i)
	}
	return b.Bytes()
}

// The benchmarks time the whole File call. The 1MiB ones read a file just
// under the 1 MiB parse limit, and parsed checks that the parser read it;
// TSOver1MiB reads one just over it, which takes the regex fallback.
func BenchmarkFileTS1MiB(b *testing.B) {
	benchFile(b, "big.ts", parsed(b, "big.ts", tsModule(1<<20-64<<10)))
}
func BenchmarkFileTSOver1MiB(b *testing.B) { benchFile(b, "big.ts", tsModule(1<<20+1)) }
func BenchmarkFileGo1MiB(b *testing.B) {
	benchFile(b, "big.go", parsed(b, "big.go", goModule(1<<20-64<<10)))
}
func BenchmarkFileTypicalTS(b *testing.B) {
	benchFile(b, "kinds.ts", readFile(b, testdata+"/ts/kinds.ts"))
}
func BenchmarkFileTypicalPython(b *testing.B) {
	benchFile(b, "service.py", readFile(b, testdata+"/py/service.py"))
}
func BenchmarkFileTypicalGo(b *testing.B) {
	benchFile(b, "kinds.go", readFile(b, testdata+"/go/kinds.go"))
}

func benchFile(b *testing.B, path string, src []byte) {
	b.Helper()
	b.SetBytes(int64(len(src)))
	n := 0
	for b.Loop() {
		n = len(parse.File(path, src))
	}
	if n == 0 {
		b.Fatal("no records")
	}
	b.ReportMetric(float64(n), "records")
}

// parsed returns src after checking that File reads it with the parser:
// the regex fallback reads no docs, and every generated export has one.
func parsed(b *testing.B, path string, src []byte) []byte {
	b.Helper()
	for _, s := range parse.File(path, src) {
		if s.Doc != "" {
			return src
		}
	}
	b.Fatalf("%s (%d bytes) took the regex fallback, not the parser", path, len(src))
	return nil
}
