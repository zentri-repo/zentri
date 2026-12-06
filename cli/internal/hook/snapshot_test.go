// SPDX-License-Identifier: Apache-2.0

package hook

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"zentri.dev/zentri/cli/internal/client"
	"zentri.dev/zentri/cli/internal/local"
	"zentri.dev/zentri/pkg/symbols"
)

// snapshotFixture is a git fixture whose session started at the initial
// commit, with time enough that only the test's own limits matter.
func snapshotFixture(t *testing.T) (*fixture, string) {
	t.Helper()
	f := gitFixture(t)
	f.tim.Commit = 10 * time.Second
	base := gitOut(t, f.wt, "rev-parse", "HEAD")
	writeFile(t, filepath.Join(f.wt, ".zentri", ".gitignore"), "*\n")
	if err := local.WriteSessionInfo(f.wt, local.SessionInfo{SessionID: sid, BaseCommit: base}); err != nil {
		t.Fatal(err)
	}
	return f, base
}

func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return strings.TrimSpace(string(out))
}

// parsed records what the hook asked the parser and answers with one func
// per file, named after the file.
type parsed struct {
	mu    sync.Mutex
	calls map[string][2]*string // path: base, head (nil base for a new file)
}

func (p *parsed) fn(path string, base, head []byte) []symbols.Symbol {
	p.mu.Lock()
	defer p.mu.Unlock()
	var b *string
	if base != nil {
		s := string(base)
		b = &s
	}
	h := string(head)
	p.calls[path] = [2]*string{b, &h}
	name := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	return []symbols.Symbol{{Kind: symbols.Func, Name: "Do" + strings.ToUpper(name[:1]) + name[1:], Lang: "go"}}
}

func onlySnapshot(t *testing.T, f *fixture) client.SnapshotInput {
	t.Helper()
	sent := f.coord.sent()
	if len(sent) != 1 {
		t.Fatalf("sent %d snapshots", len(sent))
	}
	return sent[0]
}

func TestPreCommitSendsTheStagedChangeAgainstTheBaseCommit(t *testing.T) {
	f, base := snapshotFixture(t)
	p := &parsed{calls: map[string][2]*string{}}
	f.symbols = p.fn
	writeFile(t, filepath.Join(f.wt, "src", "edit.go"), "package src // staged\n")
	writeFile(t, filepath.Join(f.wt, "src", "new.go"), "package src // new\n")
	writeFile(t, filepath.Join(f.wt, "logo.png"), "\x89PNG\x00\x01\x02")
	gitT(t, f.wt, "add", "src/edit.go", "src/new.go", "logo.png")
	gitT(t, f.wt, "rm", "-q", "src/keep.go")
	// The working tree differs from the index: the index is what commits.
	writeFile(t, filepath.Join(f.wt, "src", "edit.go"), "package src // not staged\n")
	writeFile(t, filepath.Join(f.wt, "src", "untracked.go"), "package src\n")

	_, errOut := f.run(Git, PreCommit, "")
	if strings.Contains(errOut, "snapshot not sent") {
		t.Fatalf("stderr = %q", errOut)
	}
	in := onlySnapshot(t, f)
	if in.BaseCommit != base {
		t.Errorf("base_commit = %q, want %q", in.BaseCommit, base)
	}
	got := map[string]client.NumstatEntry{}
	for _, e := range in.Numstat {
		got[e.Path] = e
	}
	want := map[string]client.NumstatEntry{
		"src/edit.go": {Path: "src/edit.go", Added: 1, Deleted: 1},
		"src/new.go":  {Path: "src/new.go", Added: 1},
		"src/keep.go": {Path: "src/keep.go", Deleted: 1},
		"logo.png":    {Path: "logo.png", Binary: true},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("numstat = %v, want %v", got, want)
	}
	if !strings.Contains(in.Patch, "diff --git a/src/edit.go b/src/edit.go") || !strings.Contains(in.Patch, "+package src // staged") ||
		strings.Contains(in.Patch, "not staged") || in.PatchTruncated {
		t.Errorf("patch (truncated %v) = %q", in.PatchTruncated, in.Patch)
	}
	if c := p.calls["src/edit.go"]; c[0] == nil || *c[0] != "package src // edit\n" || *c[1] != "package src // staged\n" {
		t.Errorf("parser saw edit.go as %v", c)
	}
	if c := p.calls["src/new.go"]; c[0] != nil || *c[1] != "package src // new\n" {
		t.Errorf("parser saw new.go as %v", c)
	}
	if _, ok := p.calls["logo.png"]; ok || len(p.calls) != 2 {
		t.Errorf("parsed %v; a binary or deleted file has no symbols", p.calls)
	}
	names := map[string]string{}
	for _, s := range in.Symbols {
		names[s.Name] = s.Path
		if s.Normalized == "" {
			t.Errorf("symbol %s has no normalized name", s.Name)
		}
	}
	if names["DoEdit"] != "src/edit.go" || names["DoNew"] != "src/new.go" || len(names) != 2 {
		t.Errorf("symbols = %+v", in.Symbols)
	}
}

func TestPreCommitPrintsEachOverlapOnItsOwnLine(t *testing.T) {
	f, _ := snapshotFixture(t)
	f.symbols = func(string, []byte, []byte) []symbols.Symbol { return nil }
	writeFile(t, filepath.Join(f.wt, "src", "edit.go"), "package src // changed\n")
	gitT(t, f.wt, "add", ".")
	ben := "0199a1b2-0000-7000-8000-0000003f4a5b"
	docSim := 0.861
	f.coord.snapshot = func(context.Context, client.SnapshotInput) (client.SnapshotResult, error) {
		return client.SnapshotResult{SnapshotID: "sn1", Overlaps: []client.Overlap{
			{Kind: client.NoticeOverlapSymbol, SessionID: ben, UserHandle: "ben",
				Symbol: client.SymbolRef{Kind: "func", Name: "ParseInvoice", Path: "api/invoice.go"},
				Other:  client.SymbolRef{Kind: "func", Name: "ParseInvoice", Path: "billing/parse.go", Source: client.SourceSnapshot}},
			{Kind: client.NoticeOverlapPlan, SessionID: ben, UserHandle: "ben",
				Symbol: client.SymbolRef{Kind: "type", Name: "Invoice", Path: "api/invoice.go"},
				Other:  client.SymbolRef{Kind: "type", Name: "Invoice", Source: client.SourcePlan}},
			{Kind: client.NoticeSymbolNearDuplicate, SessionID: ben, UserHandle: "ben\x1b[2J",
				Symbol: client.SymbolRef{Kind: "func", Name: "parseInvoice", Path: "api/invoice.go"},
				Other:  client.SymbolRef{Kind: "func", Name: "parseInvoices", Path: "billing/parse.go", Source: client.SourceSnapshot}, Similarity: 0.7234},
			{Kind: client.NoticeSymbolNearDuplicate, SessionID: ben, UserHandle: "ben",
				Symbol:     client.SymbolRef{Kind: "func", Name: "parseCSV", Path: "api/csv.go"},
				Other:      client.SymbolRef{Kind: "func", Name: "readCommaSeparated", Path: "billing/io.go", Source: client.SourceSnapshot},
				Similarity: 0.0816, DocSimilarity: &docSim},
		}}, nil
	}
	_, errOut := f.run(Git, PreCommit, "")
	want := []string{
		"zentri: overlap_symbol: your func ParseInvoice in api/invoice.go; @ben (session 003f4a5b) has func ParseInvoice in billing/parse.go",
		"zentri: overlap_plan: your type Invoice in api/invoice.go; @ben (session 003f4a5b) plans type Invoice",
		"zentri: symbol_near_duplicate: your func parseInvoice in api/invoice.go; @ben [2J (session 003f4a5b) has func parseInvoices in billing/parse.go (similarity 0.72)",
		"zentri: symbol_near_duplicate: your func parseCSV in api/csv.go; @ben (session 003f4a5b) has func readCommaSeparated in billing/io.go (similarity 0.08, doc 0.86)",
	}
	if got := strings.TrimSpace(errOut); got != strings.Join(want, "\n") {
		t.Fatalf("stderr =\n%s\nwant\n%s", got, strings.Join(want, "\n"))
	}
}

func TestPreCommitLetsTheCommitThroughWheneverTheSnapshotFails(t *testing.T) {
	refused := &client.Error{Status: http.StatusUnprocessableEntity, Code: "invalid_snapshot", Message: "numstat is too long"}
	cases := map[string]struct {
		setup func(f *fixture)
		says  string
	}{
		"no session file": {func(f *fixture) { _ = os.Remove(local.SessionInfoPath(f.wt)) }, "no base commit"},
		"no base commit": {func(f *fixture) {
			_ = local.WriteSessionInfo(f.wt, local.SessionInfo{SessionID: sid, BaseCommit: "HEAD; rm -rf /"})
		}, "no base commit"},
		"base commit unknown to git": {func(f *fixture) {
			_ = local.WriteSessionInfo(f.wt, local.SessionInfo{SessionID: sid, BaseCommit: strings.Repeat("ab", 20)})
		}, "git diff"},
		"coordinator refuses": {func(f *fixture) {
			f.coord.snapshot = func(context.Context, client.SnapshotInput) (client.SnapshotResult, error) {
				return client.SnapshotResult{}, refused
			}
		}, "coordinator answered 422 invalid_snapshot"},
		"coordinator down": {func(f *fixture) {
			f.coord.snapshot = func(context.Context, client.SnapshotInput) (client.SnapshotResult, error) {
				return client.SnapshotResult{}, errConn
			}
		}, "connection refused"},
		"coordinator too slow": {func(f *fixture) {
			f.tim.Commit = 500 * time.Millisecond
			f.coord.snapshot = func(ctx context.Context, _ client.SnapshotInput) (client.SnapshotResult, error) {
				<-ctx.Done()
				return client.SnapshotResult{}, fmt.Errorf("post: %w", ctx.Err())
			}
		}, "snapshot not sent: out of time"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f, _ := snapshotFixture(t)
			f.symbols = func(string, []byte, []byte) []symbols.Symbol { return nil }
			writeFile(t, filepath.Join(f.wt, "src", "edit.go"), "package src // changed\n")
			gitT(t, f.wt, "add", ".")
			c.setup(f)
			env, out, errOut := f.env("")
			start := time.Now()
			if err := Run(context.Background(), Git, PreCommit, env); err != nil {
				t.Fatalf("Run = %v; the commit must go ahead", err)
			}
			if took := time.Since(start); took > f.tim.Commit+200*time.Millisecond {
				t.Fatalf("took %s with a %s budget", took, f.tim.Commit)
			}
			lines := strings.Split(strings.TrimSpace(errOut.String()), "\n")
			if out.Len() != 0 || len(lines) != 1 || !strings.HasPrefix(lines[0], "zentri: ") || !strings.Contains(lines[0], c.says) {
				t.Fatalf("stdout %q, stderr %q: want one warning saying %q", out, errOut, c.says)
			}
			if len(f.coord.calls()) != 1 {
				t.Fatalf("claims = %+v; the snapshot comes after them", f.coord.calls())
			}
		})
	}
}

func TestPreCommitWithoutACoordinatorWarnsOnce(t *testing.T) {
	f, _ := snapshotFixture(t)
	writeFile(t, filepath.Join(f.wt, "src", "edit.go"), "changed")
	gitT(t, f.wt, "add", ".")
	env, _, errOut := f.env("")
	env.Coordinator, env.CoordinatorErr = nil, errors.New("ZENTRI_SERVER is not set")
	if err := Run(context.Background(), Git, PreCommit, env); err != nil {
		t.Fatal(err)
	}
	if got := errOut.String(); strings.Count(got, "\n") != 1 || !strings.Contains(got, "ZENTRI_SERVER is not set") {
		t.Fatalf("stderr = %q", got)
	}
}

func TestPreCommitSendsWhatItParsedWhenParsingRunsLong(t *testing.T) {
	f, _ := snapshotFixture(t)
	f.tim.Commit = time.Second // parsing stops 0.7 s in, the send 0.9 s in
	for i := range 8 {
		writeFile(t, filepath.Join(f.wt, "src", fmt.Sprintf("f%d.go", i)), "package src\n")
	}
	gitT(t, f.wt, "add", ".")
	f.symbols = func(path string, _, _ []byte) []symbols.Symbol {
		switch path {
		case "src/f0.go":
			return []symbols.Symbol{{Kind: symbols.Type, Name: "First", Lang: "go"}, {Kind: symbols.Func, Name: "", Lang: "go"}}
		case "src/f1.go":
			panic("the parser broke")
		}
		time.Sleep(time.Hour) // a parser that never returns
		return nil
	}
	start := time.Now()
	_, errOut := f.run(Git, PreCommit, "")
	if took := time.Since(start); took > f.tim.Commit {
		t.Fatalf("took %s", took)
	}
	in := onlySnapshot(t, f)
	if errOut != "" || len(in.Numstat) != 8 {
		t.Fatalf("stderr %q, numstat %+v", errOut, in.Numstat)
	}
	if len(in.Symbols) != 1 || in.Symbols[0].Name != "First" || in.Symbols[0].Path != "src/f0.go" {
		t.Fatalf("symbols = %+v; want the first file's valid record", in.Symbols)
	}
}

func TestPreCommitKeepsTheSnapshotUnderTheBodyLimit(t *testing.T) {
	// Every character here costs encoding/json more than one byte.
	heavy := strings.Repeat(`<>&"\`+"\x01 \xff", 40) + "\n"
	plain := strings.Repeat("x", 99) + "\n"
	cases := map[string]struct {
		files     int  // each about 2 MiB of added lines
		plain     bool // lines that encoding/json writes as they are
		symbols   int
		sig, doc  string
		truncated bool
	}{
		"a patch under the cap":                   {},
		"a large patch of escapes":                {files: 1, truncated: true},
		"a large plain patch":                     {files: 1, plain: true, truncated: true},
		"many large files":                        {files: 3, truncated: true},
		"more symbols than fit":                   {symbols: 1000, sig: strings.Repeat("<", symbols.MaxSignature), doc: strings.Repeat("&", symbols.MaxDoc)},
		"symbols first, then what the patch fits": {files: 1, symbols: 1000, sig: "func()", truncated: true},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f, _ := snapshotFixture(t)
			for i := range c.files {
				line := heavy
				if c.plain {
					line = plain
				}
				writeFile(t, filepath.Join(f.wt, "big", fmt.Sprintf("b%d.txt", i)), strings.Repeat(line, 2<<20/len(line)))
			}
			writeFile(t, filepath.Join(f.wt, "src", "edit.go"), "package src // changed\n")
			gitT(t, f.wt, "add", ".")
			f.symbols = func(path string, _, _ []byte) []symbols.Symbol {
				if path != "src/edit.go" {
					return nil
				}
				var out []symbols.Symbol
				for i := range c.symbols {
					out = append(out, symbols.Symbol{Kind: symbols.Func, Name: fmt.Sprintf("F%04d", i), Lang: "go",
						Signature: c.sig, Doc: c.doc})
				}
				return out
			}
			_, errOut := f.run(Git, PreCommit, "")
			in := onlySnapshot(t, f)
			body, err := json.Marshal(in)
			if err != nil {
				t.Fatal(err)
			}
			if len(body) > 1<<20 {
				t.Fatalf("body is %d bytes", len(body))
			}
			if len(in.Patch) > client.MaxSnapshotPatch {
				t.Fatalf("patch is %d bytes", len(in.Patch))
			}
			if len(in.Numstat) != c.files+1 {
				t.Fatalf("numstat = %+v", in.Numstat)
			}
			if in.PatchTruncated != c.truncated {
				t.Fatalf("patch_truncated = %v (patch %d bytes, body %d)", in.PatchTruncated, len(in.Patch), len(body))
			}
			if !c.truncated && !strings.Contains(in.Patch, "+package src // changed") {
				t.Fatalf("patch = %q", in.Patch)
			}
			if c.plain && len(in.Patch) < client.MaxSnapshotPatch-len(plain) {
				t.Fatalf("patch is %d bytes; it had room for %d", len(in.Patch), client.MaxSnapshotPatch)
			}
			if c.files > 0 && c.symbols == 0 && len(body) < 1<<20-4096 && !c.plain {
				t.Fatalf("body is %d bytes; the patch could have used the rest", len(body))
			}
			if c.symbols > 0 && c.doc == "" && len(in.Symbols) != c.symbols {
				t.Fatalf("%d of %d symbols; they come before the patch", len(in.Symbols), c.symbols)
			}
			if c.doc != "" && (len(in.Symbols) == 0 || len(in.Symbols) == c.symbols || len(body) < 1<<20-4096) {
				t.Fatalf("sent %d of %d symbols in %d bytes; want as many as fit", len(in.Symbols), c.symbols, len(body))
			}
			if in.PatchTruncated && in.Patch != "" && !strings.HasSuffix(in.Patch, "\n") {
				t.Fatalf("patch cut inside a line: ...%q", in.Patch[max(len(in.Patch)-40, 0):])
			}
			if c.symbols > 0 && len(in.Symbols) == 0 {
				t.Fatalf("no symbols; they come before the patch")
			}
			if errOut != "" {
				t.Fatalf("stderr = %q", errOut)
			}
		})
	}
}

// When Claude ends its turn, the working tree goes out, staged or not, so a
// blocked session can read work that is not committed yet. A file git does
// not track stays home: it may be a secret.
func TestStopSendsTheWorkingTreeAgainstTheBaseCommit(t *testing.T) {
	f, base := snapshotFixture(t)
	p := &parsed{calls: map[string][2]*string{}}
	f.symbols = p.fn
	writeFile(t, filepath.Join(f.wt, "src", "new.go"), "package src // new\n")
	gitT(t, f.wt, "add", "src/new.go")
	writeFile(t, filepath.Join(f.wt, "src", "edit.go"), "package src // not staged\n")
	writeFile(t, filepath.Join(f.wt, ".env"), "TOKEN=x\n")
	if err := os.Remove(filepath.Join(f.wt, "src", "keep.go")); err != nil {
		t.Fatal(err)
	}
	gitT(t, f.wt, "rm", "-q", "--cached", "src/move.go")
	if err := os.Remove(filepath.Join(f.wt, "src", "move.go")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/hosts", filepath.Join(f.wt, "src", "move.go")); err != nil {
		t.Fatal(err)
	}
	gitT(t, f.wt, "add", "src/move.go")

	out, errOut := f.run(ClaudeCode, Stop, `{"hook_event_name":"Stop","stop_hook_active":false}`)
	if out != "" || strings.Contains(errOut, "snapshot not sent") {
		t.Fatalf("stdout = %q, stderr = %q", out, errOut)
	}
	in := onlySnapshot(t, f)
	if in.BaseCommit != base {
		t.Errorf("base_commit = %q, want %q", in.BaseCommit, base)
	}
	got := map[string]bool{}
	for _, e := range in.Numstat {
		got[e.Path] = true
	}
	for _, want := range []string{"src/new.go", "src/edit.go", "src/keep.go", "src/move.go"} {
		if !got[want] {
			t.Errorf("numstat %v lacks %s", got, want)
		}
	}
	if got[".env"] || strings.Contains(in.Patch, "TOKEN") {
		t.Errorf("an untracked file was sent: %v", got)
	}
	if !strings.Contains(in.Patch, "+package src // not staged") {
		t.Errorf("patch = %q", in.Patch)
	}
	if c := p.calls["src/edit.go"]; c[1] == nil || *c[1] != "package src // not staged\n" {
		t.Errorf("parser saw edit.go as %v", c)
	}
	if _, ok := p.calls["src/move.go"]; ok {
		t.Error("the parser read through a symlink")
	}
}

func TestStopNeverBlocks(t *testing.T) {
	f, _ := snapshotFixture(t)
	f.coord.snapshot = func(context.Context, client.SnapshotInput) (client.SnapshotResult, error) {
		return client.SnapshotResult{}, errors.New("boom")
	}
	out, errOut := f.run(ClaudeCode, Stop, `{}`)
	if out != "" || !strings.Contains(errOut, "snapshot not sent") {
		t.Fatalf("stdout = %q, stderr = %q", out, errOut)
	}
	if Valid(Codex, Stop) || Valid(OpenCode, Stop) {
		t.Error("stop is wired for Claude Code only")
	}
}
