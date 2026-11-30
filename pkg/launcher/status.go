// SPDX-License-Identifier: Apache-2.0

package launcher

import (
	"bytes"
	"context"
	"fmt"
	"strings"
)

// Change is one path that git status reports in a session's checkout: a
// file that is modified, staged or untracked, which no commit holds.
type Change struct {
	// Code is git's two-letter XY status, such as " M", "A " or "??".
	Code string
	Path string
	// From is the old path of a rename or a copy.
	From string
}

// StatusArgs are the git arguments, after -C DIR, that list a checkout's
// changes in the form that Uncommitted reads. Each untracked file counts;
// a file that .gitignore ignores does not. `zentri sandbox run` writes
// their output to SandboxHomeStatus when the agent exits.
var StatusArgs = []string{"status", "--porcelain=v1", "-z", "--untracked-files=all", "--no-branch"}

// maxStatus is the most git status output that Uncommitted reads, about
// 40,000 paths.
const maxStatus = 4 << 20

// statusCodes are the letters that git status --porcelain=v1 uses.
const statusCodes = " MTADRCU?!"

// parseStatus reads the output of git StatusArgs. Every entry is "XY PATH"
// and a NUL; a rename or a copy has its old path in the next NUL-ended
// field. The output may come from a sandbox, so parseStatus refuses
// anything else.
func parseStatus(out []byte) ([]Change, error) {
	if len(out) > maxStatus {
		return nil, fmt.Errorf("git status printed more than %d bytes", maxStatus)
	}
	var changes []Change
	for len(out) > 0 {
		entry, rest, ok := bytes.Cut(out, []byte{0})
		if !ok {
			return nil, fmt.Errorf("git status entry %d does not end in NUL", len(changes)+1)
		}
		if len(entry) < 4 || entry[2] != ' ' ||
			!strings.ContainsRune(statusCodes, rune(entry[0])) || !strings.ContainsRune(statusCodes, rune(entry[1])) {
			return nil, fmt.Errorf("git status entry %d is not XY PATH", len(changes)+1)
		}
		c := Change{Code: string(entry[:2]), Path: string(entry[3:])}
		out = rest
		if strings.ContainsAny(c.Code, "RC") {
			from, rest, ok := bytes.Cut(out, []byte{0})
			if !ok || len(from) == 0 {
				return nil, fmt.Errorf("git status entry %d is a rename without its old path", len(changes)+1)
			}
			c.From, out = string(from), rest
		}
		changes = append(changes, c)
	}
	return changes, nil
}

// gitStatus runs git StatusArgs in dir on the host.
func gitStatus(ctx context.Context, gitBin, dir string) ([]Change, error) {
	// gitIn trims a final newline, and this output ends in NUL.
	out, err := gitIn(ctx, gitBin, dir, StatusArgs...)
	if err != nil {
		return nil, fmt.Errorf("launcher: %w", err)
	}
	changes, err := parseStatus([]byte(out))
	if err != nil {
		return nil, fmt.Errorf("launcher: %w", err)
	}
	return changes, nil
}
