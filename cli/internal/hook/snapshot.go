// SPDX-License-Identifier: Apache-2.0

package hook

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"zentri.dev/zentri/cli/internal/client"
	"zentri.dev/zentri/cli/internal/local"
	"zentri.dev/zentri/pkg/paths"
	"zentri.dev/zentri/pkg/symbols"
	"zentri.dev/zentri/pkg/symbols/parse"
)

// SymbolsFunc returns the public symbols that head adds or changes relative
// to base, which is nil for a new file. path is canonical. parse.Changed is
// the real one.
type SymbolsFunc func(path string, base, head []byte) []symbols.Symbol

const (
	maxSnapshotBody = 1 << 20 // the coordinator's request body limit
	maxParsedBlob   = 1 << 20 // a larger file is not parsed
	maxOverlapLines = 20
)

var commitPattern = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

// snapshotDiff is the git diff every part of a snapshot comes from: one
// plain path per file, no program the repository configures, and the
// default a/ b/ prefixes whatever the config says. It compares the base
// commit with the working tree; with --cached, with the index.
var snapshotDiff = []string{"diff", "--no-renames", "--no-ext-diff", "--no-textconv", "--no-color"}

// snapshotSource is what a snapshot compares with the base commit.
type snapshotSource int

const (
	// staged is the index, which a commit is about to record.
	staged snapshotSource = iota
	// working is every tracked file as it is on disk, staged or not. A file
	// git does not track is left out until it is added, so an untracked
	// secret such as a .env file never leaves the machine.
	working
)

func (src snapshotSource) diff(extra ...string) []string {
	args := append([]string{}, snapshotDiff...)
	if src == staged {
		args = append(args, "--cached")
	}
	return append(args, extra...)
}

// changedFile is one numstat entry with the path as git spells it, which
// finds its blobs.
type changedFile struct {
	gitPath string
	entry   client.NumstatEntry
}

// sendSnapshot posts the session's snapshot and prints the overlaps the
// coordinator found. Parsing stops at parseUntil. Every failure is one
// warning, and nothing here stops the commit.
func (env Env) sendSnapshot(ctx context.Context, root string, src snapshotSource, parseUntil time.Time) {
	in, err := env.buildSnapshot(ctx, root, src, parseUntil)
	if err == nil {
		var res client.SnapshotResult
		if res, err = env.Coordinator.CreateSnapshot(ctx, env.SessionID, in); err == nil {
			fmt.Fprint(env.Stderr, overlapLines(res.Overlaps))
			return
		}
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		err = errors.New("out of time")
	}
	env.warn("snapshot not sent: %s", oneLine(err.Error(), 300))
}

// buildSnapshot reads the change from the session's base commit to src and
// fits it into one request body.
func (env Env) buildSnapshot(ctx context.Context, root string, src snapshotSource, parseUntil time.Time) (client.SnapshotInput, error) {
	info, err := local.ReadSessionInfo(root)
	if err != nil {
		return client.SnapshotInput{}, fmt.Errorf("no base commit: %w", err)
	}
	base := info.BaseCommit
	if !commitPattern.MatchString(base) {
		return client.SnapshotInput{}, fmt.Errorf("no base commit in %s", local.SessionInfoPath(root))
	}
	out, err := env.Git(ctx, root, src.diff("--numstat", "-z", base, "--")...)
	if err != nil {
		return client.SnapshotInput{}, fmt.Errorf("git diff --numstat: %w", err)
	}
	files := parseNumstat(out)
	patch, err := env.Git(ctx, root, src.diff("--src-prefix=a/", "--dst-prefix=b/", base, "--")...)
	if err != nil {
		return client.SnapshotInput{}, fmt.Errorf("git diff: %w", err)
	}
	syms := env.changedSymbols(ctx, root, base, src, files, parseUntil)
	entries := make([]client.NumstatEntry, len(files))
	for i, f := range files {
		entries[i] = f.entry
	}
	return fitSnapshot(base, entries, syms, string(patch)), nil
}

// parseNumstat reads `git diff --numstat -z` without renames: "added TAB
// deleted TAB path NUL", with "-" counts for a binary file. A path that is
// not canonical under paths.Normalize is left out, and so is every entry
// past the coordinator's limit.
func parseNumstat(out []byte) []changedFile {
	var files []changedFile
	for rec := range strings.SplitSeq(string(out), "\x00") {
		added, rest, ok1 := strings.Cut(rec, "\t")
		deleted, p, ok2 := strings.Cut(rest, "\t")
		if !ok1 || !ok2 {
			continue
		}
		path, err := paths.Normalize(p, paths.Options{})
		if err != nil {
			continue
		}
		e := client.NumstatEntry{Path: path}
		if added == "-" && deleted == "-" {
			e.Binary = true
		} else {
			a, aerr := strconv.Atoi(added)
			d, derr := strconv.Atoi(deleted)
			if aerr != nil || derr != nil || a < 0 || d < 0 {
				continue
			}
			e.Added, e.Deleted = a, d
		}
		files = append(files, changedFile{gitPath: p, entry: e})
		if len(files) == client.MaxSnapshotNumstat {
			break
		}
	}
	return files
}

// changedSymbols parses each changed text file at the base commit and in
// src, until parseUntil or the snapshot's symbol limit. Records that
// fail Validate are dropped. Whatever goes wrong, it returns what it has.
func (env Env) changedSymbols(ctx context.Context, root, base string, src snapshotSource, files []changedFile, parseUntil time.Time) []symbols.Symbol {
	changed := env.Symbols
	if changed == nil {
		changed = parse.Changed
	}
	var text []changedFile
	for _, f := range files {
		if !f.entry.Binary && !strings.ContainsAny(f.gitPath, "\n\r") {
			text = append(text, f)
		}
	}
	ctx, cancel := context.WithDeadline(ctx, parseUntil)
	defer cancel()
	if len(text) == 0 || ctx.Err() != nil {
		return nil
	}
	blobs, err := openBlobs(ctx, root)
	if err != nil {
		return nil
	}
	defer blobs.close()
	var out []symbols.Symbol
	for _, f := range text {
		if ctx.Err() != nil || len(out) >= symbols.MaxPerSnapshot {
			break
		}
		var (
			head []byte
			ok   bool
			err  error
		)
		if src == working {
			head, ok = readWorking(root, f.gitPath)
		} else {
			head, ok, err = blobs.get(":0:" + f.gitPath)
		}
		if err != nil {
			break
		}
		if !ok {
			continue // deleted, or too large to parse
		}
		old, ok, err := blobs.get(base + ":" + f.gitPath)
		if err != nil {
			break
		}
		if !ok {
			old = nil // a new file
		}
		for _, s := range callSymbols(ctx, changed, f.entry.Path, old, head) {
			if s.Path == "" {
				s.Path = f.entry.Path
			}
			if s.Normalized == "" {
				s.Normalized = symbols.Normalize(s.Kind, s.Name)
			}
			if s.Validate() != nil {
				continue
			}
			out = append(out, s)
			if len(out) == symbols.MaxPerSnapshot {
				break
			}
		}
	}
	return out
}

// callSymbols runs a parser until ctx ends. A parser that panics or runs
// past ctx gives no symbols, so one file the parser cannot handle costs
// only that file's symbols and never the snapshot.
func callSymbols(ctx context.Context, changed SymbolsFunc, path string, base, head []byte) []symbols.Symbol {
	ch := make(chan []symbols.Symbol, 1)
	go func() {
		defer func() {
			if recover() != nil {
				ch <- nil
			}
		}()
		ch <- changed(path, base, head)
	}()
	select {
	case syms := <-ch:
		return syms
	case <-ctx.Done():
		return nil
	}
}

// blobReader is one `git cat-file --batch` process that reads every blob
// the snapshot parses. It runs with the hook's environment, so :0:path reads
// the index git commits from (GIT_INDEX_FILE).
type blobReader struct {
	cmd *exec.Cmd
	in  io.WriteCloser
	out *bufio.Reader
}

func openBlobs(ctx context.Context, dir string) (*blobReader, error) {
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "cat-file", "--batch") //nolint:gosec // G204: a fixed git subcommand; the repository is the session's worktree.
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &blobReader{cmd: cmd, in: in, out: bufio.NewReader(out)}, nil
}

// get reads one object. ok is false when it does not exist, is not a blob,
// or is larger than maxParsedBlob.
func (b *blobReader) get(name string) (data []byte, ok bool, err error) {
	if _, err := io.WriteString(b.in, name+"\n"); err != nil {
		return nil, false, err
	}
	line, err := b.out.ReadString('\n')
	if err != nil {
		return nil, false, err
	}
	line = strings.TrimSuffix(line, "\n")
	f := strings.Fields(line)
	if len(f) == 3 && commitPattern.MatchString(f[0]) {
		size, err := strconv.ParseInt(f[2], 10, 64)
		if err != nil || size < 0 {
			return nil, false, fmt.Errorf("git cat-file: bad header %q", line)
		}
		if f[1] != "blob" || size > maxParsedBlob {
			_, err := io.CopyN(io.Discard, b.out, size+1)
			return nil, false, err
		}
		data = make([]byte, size+1)
		if _, err := io.ReadFull(b.out, data); err != nil {
			return nil, false, err
		}
		return data[:size], true, nil
	}
	if strings.HasSuffix(line, " missing") || strings.HasSuffix(line, " ambiguous") {
		return nil, false, nil
	}
	return nil, false, fmt.Errorf("git cat-file: bad header %q", line)
}

func (b *blobReader) close() {
	_ = b.in.Close()
	_ = b.cmd.Wait()
}

// fitSnapshot builds the snapshot body within the coordinator's limits:
// the numstat first, then the symbols, then as much of the patch as is left
// room for, up to client.MaxSnapshotPatch bytes, cut at a line end and
// marked truncated when cut. Its JSON never exceeds maxSnapshotBody.
func fitSnapshot(base string, numstat []client.NumstatEntry, syms []symbols.Symbol, patch string) client.SnapshotInput {
	in := client.SnapshotInput{BaseCommit: base, Numstat: []client.NumstatEntry{}, Symbols: []symbols.Symbol{}}
	room := maxSnapshotBody - jsonLen(in)
	in.Numstat, room = fitPrefix(in.Numstat, numstat, room)
	in.Symbols, room = fitPrefix(in.Symbols, syms, room)
	full := strings.ToValidUTF8(patch, "�")
	in.Patch = cutPatch(full, max(room, 0), client.MaxSnapshotPatch)
	in.PatchTruncated = len(in.Patch) < len(full)
	// cutPatch counts escapes as encoding/json writes them; this only
	// guards against a JSON encoder that escapes more.
	for in.Patch != "" && jsonLen(in) > maxSnapshotBody {
		in.Patch = cutPatch(in.Patch, len(in.Patch), len(in.Patch)/2)
		in.PatchTruncated = true
	}
	return in
}

// fitPrefix appends to dst the longest prefix of items whose JSON array
// elements fit in room bytes and returns the room left.
func fitPrefix[T any](dst, items []T, room int) ([]T, int) {
	for i, it := range items {
		n := jsonLen(it)
		if i > 0 {
			n++ // the comma
		}
		if n > room {
			break
		}
		dst = append(dst, it)
		room -= n
	}
	return dst, room
}

// cutPatch returns the longest prefix of patch, which is valid UTF-8, that
// takes at most room bytes as a JSON string body and at most maxRaw bytes
// itself. A cut prefix ends after its last newline when it has one.
func cutPatch(patch string, room, maxRaw int) string {
	n, end := 0, len(patch)
	for i, r := range patch {
		size := utf8.RuneLen(r)
		w := jsonRuneLen(r)
		if i+size > maxRaw || n+w > room {
			end = i
			break
		}
		n += w
	}
	if end == len(patch) {
		return patch
	}
	if j := strings.LastIndexByte(patch[:end], '\n'); j >= 0 {
		end = j + 1
	}
	return patch[:end]
}

// jsonRuneLen is how many bytes encoding/json writes for r inside a string,
// counting a control character as the six-byte \u form.
func jsonRuneLen(r rune) int {
	switch {
	case r == '"', r == '\\', r == '\n', r == '\r', r == '\t':
		return 2
	case r < 0x20, r == '<', r == '>', r == '&', r == ' ', r == ' ':
		return 6
	}
	return utf8.RuneLen(r)
}

func jsonLen(v any) int {
	b, err := json.Marshal(v)
	if err != nil {
		return maxSnapshotBody + 1
	}
	return len(b)
}

// overlapLines says each overlap on its own line, at most maxOverlapLines
// of them.
func overlapLines(overlaps []client.Overlap) string {
	var b strings.Builder
	for i, o := range overlaps {
		if i == maxOverlapLines {
			fmt.Fprintf(&b, "zentri: and %d more overlaps\n", len(overlaps)-maxOverlapLines)
			break
		}
		fmt.Fprintf(&b, "zentri: %s: your %s; @%s (session %s) ", oneLine(o.Kind, 32),
			symbolText(o.Symbol), oneLine(o.UserHandle, 64), shortID(o.SessionID))
		if o.Other.Source == client.SourcePlan {
			fmt.Fprintf(&b, "plans %s", symbolText(o.Other))
		} else {
			fmt.Fprintf(&b, "has %s", symbolText(o.Other))
		}
		if o.Kind == client.NoticeSymbolNearDuplicate {
			if o.DocSimilarity != nil {
				fmt.Fprintf(&b, " (similarity %.2f, doc %.2f)", o.Similarity, *o.DocSimilarity)
			} else {
				fmt.Fprintf(&b, " (similarity %.2f)", o.Similarity)
			}
		}
		b.WriteString("\n")
	}
	return b.String()
}

func symbolText(s client.SymbolRef) string {
	t := oneLine(s.Kind, 16) + " " + oneLine(s.Name, 120)
	if p := oneLine(s.Path, 200); p != "" {
		t += " in " + p
	}
	return t
}

// readWorking reads a tracked file from the working tree for parsing. ok is
// false when it is gone, is not a regular file (a symlink could point out
// of the worktree), or is larger than maxParsedBlob.
func readWorking(root, gitPath string) ([]byte, bool) {
	p := filepath.Join(root, filepath.FromSlash(gitPath))
	fi, err := os.Lstat(p)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > maxParsedBlob {
		return nil, false
	}
	b, err := os.ReadFile(p) //nolint:gosec // G304: a path git reported inside the session's worktree.
	if err != nil || len(b) > maxParsedBlob {
		return nil, false
	}
	return b, true
}
