// SPDX-License-Identifier: Apache-2.0

package hook

import "strings"

// The file headers of the patch format that Codex's apply_patch and
// OpenCode's patch tool share.
var patchHeaders = []string{
	"*** Add File: ",
	"*** Update File: ",
	"*** Delete File: ",
	"*** Move to: ", // the new name of the file the previous Update names
}

const beginPatch = "*** Begin Patch"

// patchPaths returns every path a patch touches, in order, without
// duplicates. A rename yields both names. Hunk lines start with a space,
// "+", "-" or "@@", so a header-like line inside file content never matches.
func patchPaths(patch string) []string {
	var out []string
	seen := map[string]bool{}
	for _, line := range strings.Split(patch, "\n") {
		line = strings.TrimRight(line, " \t\r")
		for _, h := range patchHeaders {
			p, ok := strings.CutPrefix(line, h)
			if !ok {
				continue
			}
			if p = strings.TrimSpace(p); p != "" && !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
			break
		}
	}
	return out
}
