// SPDX-License-Identifier: Apache-2.0

package kit

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path"
	"strconv"
	"strings"

	"zentri.dev/zentri/adapters"
)

// SkillsDir is where a repository commits its own skills (ADR-0023).
const SkillsDir = "zentri/skills"

// Skills returns the skill set a session in dir runs: the template skills
// with the repository's overrides applied. An override is
// zentri/skills/<name>/SKILL.md in the commit HEAD names; one with the
// name of a template skill replaces it, and a new name is added.
//
// Skills reads git objects, not the working tree, so a symlink, an
// uncommitted edit, or a file swapped in after the check never reaches the
// kit. It refuses the whole set, naming the file, when anything under
// zentri/skills is not a regular file at <name>/SKILL.md, or a file fails
// adapters.WithOverrides.
func Skills(ctx context.Context, dir string) ([]adapters.File, error) {
	return SkillsAt(ctx, dir, "HEAD")
}

// SkillsAt is Skills at commit rev. The runner checks a retro's branch
// with it before pushing (ADR-0023, E2).
func SkillsAt(ctx context.Context, dir, rev string) ([]adapters.File, error) {
	overrides, err := readOverrides(ctx, dir, rev)
	if err != nil {
		return nil, err
	}
	skills, err := adapters.WithOverrides(overrides)
	if err != nil {
		return nil, fmt.Errorf("kit: %s: %w", SkillsDir, err)
	}
	return skills, nil
}

// readOverrides lists the blobs under rev:zentri/skills and reads each.
func readOverrides(ctx context.Context, dir, rev string) ([]adapters.File, error) {
	spec := rev + ":" + SkillsDir
	// rev-parse --verify --quiet exits 1 with no output when the path is
	// not in HEAD.
	if _, err := gitBytes(ctx, dir, "rev-parse", "--verify", "--quiet", spec); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 {
			return nil, nil
		}
		return nil, err
	}
	kind, err := gitOutput(ctx, dir, "cat-file", "-t", spec)
	if err != nil {
		return nil, err
	}
	if kind != "tree" {
		return nil, fmt.Errorf("kit: %s is a %s, not a directory", SkillsDir, kind)
	}
	out, err := gitBytes(ctx, dir, "ls-tree", "-r", "-l", "-z", spec)
	if err != nil {
		return nil, err
	}
	var files []adapters.File
	for _, entry := range bytes.Split(out, []byte{0}) {
		if len(entry) == 0 {
			continue
		}
		// <mode> SP <type> SP <object> SP+ <size> TAB <path>
		meta, rel, ok := strings.Cut(string(entry), "\t")
		fields := strings.Fields(meta)
		if !ok || len(fields) != 4 {
			return nil, fmt.Errorf("kit: cannot read git ls-tree entry %q", entry)
		}
		mode, typ, oid, size := fields[0], fields[1], fields[2], fields[3]
		name := path.Join(SkillsDir, rel)
		if typ != "blob" || (mode != "100644" && mode != "100755") {
			return nil, fmt.Errorf("kit: %s: not a regular file (mode %s); a repo-local skill must be a committed file", name, mode)
		}
		if path.Base(rel) != "SKILL.md" || strings.Count(rel, "/") != 1 {
			return nil, fmt.Errorf("kit: %s: only <name>/SKILL.md may sit under %s", name, SkillsDir)
		}
		n, err := strconv.Atoi(size)
		if err != nil {
			return nil, fmt.Errorf("kit: %s: cannot read its size %q", name, size)
		}
		if n > adapters.MaxSkillBytes {
			return nil, fmt.Errorf("kit: %s: %d bytes, more than %d", name, n, adapters.MaxSkillBytes)
		}
		if len(files) >= adapters.MaxSkills {
			return nil, fmt.Errorf("kit: %s: more than %d repo-local skills", SkillsDir, adapters.MaxSkills)
		}
		data, err := gitBytes(ctx, dir, "cat-file", "blob", oid)
		if err != nil {
			return nil, err
		}
		files = append(files, adapters.File{Path: rel, Data: data})
	}
	return files, nil
}
