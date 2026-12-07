// SPDX-License-Identifier: Apache-2.0

package adapters

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Limits on repo-local skill overrides (ADR-0023). A repository commits
// them at zentri/skills/<name>/SKILL.md.
const (
	// MaxSkillBytes is the most one override's SKILL.md may hold.
	MaxSkillBytes = 64 << 10
	// MaxSkills is the most overrides one repository may commit.
	MaxSkills = 32
	// MaxSkillDescription is the longest description Claude Code lists.
	MaxSkillDescription = 1536
)

// skillName is the name of a skill, which is also its directory.
var skillName = regexp.MustCompile(`^[a-z0-9-]{1,64}$`)

// ValidSkillName reports whether name may name a skill.
func ValidSkillName(name string) bool { return skillName.MatchString(name) }

// CheckSkill checks one skill file at <name>/SKILL.md: the name, the size,
// UTF-8, and the frontmatter every kit's agent reads. The frontmatter
// starts on the first line, holds only name and description, each a plain
// YAML scalar on one line, and name equals the directory.
func CheckSkill(file string, data []byte) error {
	dir, base := path.Split(file)
	dir = strings.TrimSuffix(dir, "/")
	if base != "SKILL.md" || !ValidSkillName(dir) {
		return fmt.Errorf("skill %s: the path must be <name>/SKILL.md with a name matching %s", file, skillName)
	}
	if len(data) > MaxSkillBytes {
		return fmt.Errorf("skill %s: %d bytes, more than %d", file, len(data), MaxSkillBytes)
	}
	if !utf8.Valid(data) {
		return fmt.Errorf("skill %s: not UTF-8", file)
	}
	rest, ok := strings.CutPrefix(string(data), "---\n")
	if !ok {
		return fmt.Errorf("skill %s: the first line must be ---", file)
	}
	head, _, ok := strings.Cut(rest, "\n---\n")
	if !ok {
		return fmt.Errorf("skill %s: the frontmatter has no closing ---", file)
	}
	var name, description string
	for _, line := range strings.Split(head, "\n") {
		key, value, _ := strings.Cut(line, ": ")
		if strings.Contains(value, ": ") || strings.Contains(value, " #") || strings.ContainsAny(value, "\r\x00") {
			return fmt.Errorf("skill %s: %s is not a plain YAML scalar", file, key)
		}
		switch {
		case key == "name" && name == "":
			name = value
		case key == "description" && description == "":
			description = value
		default:
			return fmt.Errorf("skill %s: unexpected frontmatter line %q; only name and description, once each", file, truncate(line, 80))
		}
	}
	if name != dir {
		return fmt.Errorf("skill %s: name %q must equal the directory %q", file, name, dir)
	}
	if description == "" || len(description) > MaxSkillDescription {
		return fmt.Errorf("skill %s: the description must be 1 to %d bytes", file, MaxSkillDescription)
	}
	return nil
}

// WithOverrides returns the TemplateSkills with overrides applied, sorted
// by path. An override at the path of a template skill replaces it, and
// one at a new path is added. It refuses the whole set, naming the file,
// if any override fails CheckSkill, two share a path, or there are more
// than MaxSkills.
func WithOverrides(overrides []File) ([]File, error) {
	if len(overrides) > MaxSkills {
		return nil, fmt.Errorf("%d repo-local skills, more than %d", len(overrides), MaxSkills)
	}
	skills, err := TemplateSkills()
	if err != nil {
		return nil, err
	}
	set := map[string][]byte{}
	for _, f := range skills {
		set[f.Path] = f.Data
	}
	seen := map[string]bool{}
	for _, f := range overrides {
		if err := CheckSkill(f.Path, f.Data); err != nil {
			return nil, err
		}
		if seen[f.Path] {
			return nil, fmt.Errorf("skill %s: given twice", f.Path)
		}
		seen[f.Path] = true
		set[f.Path] = f.Data
	}
	out := make([]File, 0, len(set))
	for p, b := range set {
		out = append(out, File{Path: p, Data: b})
	}
	slices.SortFunc(out, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
	return out, nil
}

// SkillsVersion names a skill set: the lowercase hex of the first 12 bytes
// of a SHA-256 over its files sorted by path, each written as the path, a
// NUL, the length in decimal, a NUL, and the bytes. The order of skills
// does not matter, and any changed byte, path or file changes it.
func SkillsVersion(skills []File) string {
	sorted := slices.Clone(skills)
	slices.SortFunc(sorted, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
	h := sha256.New()
	for _, f := range sorted {
		h.Write([]byte(f.Path))
		h.Write([]byte{0})
		h.Write([]byte(strconv.Itoa(len(f.Data))))
		h.Write([]byte{0})
		h.Write(f.Data)
	}
	return hex.EncodeToString(h.Sum(nil)[:12])
}

// TemplateSkillsVersion is the SkillsVersion of the TemplateSkills, the set
// every sandbox kit of this build carries.
func TemplateSkillsVersion() (string, error) {
	skills, err := TemplateSkills()
	if err != nil {
		return "", err
	}
	return SkillsVersion(skills), nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
