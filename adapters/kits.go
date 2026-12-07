// SPDX-License-Identifier: Apache-2.0

// Package adapters holds the agent kits that zentri writes into a session's
// worktree (ADR-0007 section 8). They are embedded, so a kit always matches
// the CLI that writes it. Only per-machine values are filled in: the path of
// the zentri binary, and for OpenCode the session's non-secret variables.
// No kit carries a secret.
//
// A kit file names the zentri binary with one of two placeholders:
// "@ZENTRI@", quotes included, becomes the path as a JSON string, which
// TOML and TypeScript read the same way; @ZENTRI_SH@, inside a string,
// becomes the path quoted for sh, escaped for that string.
package adapters

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"
)

//go:embed all:claude-code/plugin codex/zentri.config.toml codex/managed opencode/plugin skills
var kits embed.FS

// File is one kit file, at a slash-separated path inside its kit.
type File struct {
	Path string
	Data []byte
}

// ClaudeCode is the Claude Code plugin that zentri loads with --plugin-dir:
// the hooks, the MCP server, the zentri skill, the given skills under
// skills/, and settings.json, which allows the plugin's MCP tools. skills
// is the TemplateSkills, or the set WithOverrides returns.
func ClaudeCode(exe string, skills []File) ([]File, error) {
	files, err := tree("claude-code/plugin", exe)
	if err != nil {
		return nil, err
	}
	return appendSkills(files, "skills", skills), nil
}

// TemplateSkills are the template and workflow skills (ADR-0009 section
// 13, ADR-0023), each at <name>/SKILL.md. This is their one copy: every
// kit that carries them copies these bytes, and they name no zentri path.
func TemplateSkills() ([]File, error) { return walk("skills", nil) }

// withSkills appends the TemplateSkills to files, under dir.
func withSkills(files []File, dir string) ([]File, error) {
	skills, err := TemplateSkills()
	if err != nil {
		return nil, err
	}
	return appendSkills(files, dir, skills), nil
}

// appendSkills appends skills to files, under dir.
func appendSkills(files []File, dir string, skills []File) []File {
	for _, f := range skills {
		files = append(files, File{Path: path.Join(dir, f.Path), Data: f.Data})
	}
	return files
}

// OpenCodePlugin is the OpenCode plugin directory, holding index.ts.
func OpenCodePlugin(exe string) ([]File, error) { return tree("opencode/plugin", exe) }

// ClaudeCodeMinVersion is the first Claude Code with a hook's onFailure,
// which the kit's edit hook needs so that a failed hook blocks the edit.
const ClaudeCodeMinVersion = "2.1.295"

// CheckClaudeCodeVersion reads the output of `claude --version`, such as
// "2.1.332 (Claude Code)", and refuses a version before
// ClaudeCodeMinVersion.
func CheckClaudeCodeVersion(out string) error {
	fields := strings.Fields(out)
	if len(fields) == 0 {
		return errors.New("claude --version printed nothing")
	}
	have, ok := semver(fields[0])
	if !ok {
		return fmt.Errorf("cannot read a Claude Code version from %q", strings.TrimSpace(out))
	}
	want, _ := semver(ClaudeCodeMinVersion)
	for i := range want {
		if have[i] != want[i] {
			if have[i] < want[i] {
				return fmt.Errorf("claude %s is too old for Zentri; update Claude Code to %s or later", fields[0], ClaudeCodeMinVersion)
			}
			break
		}
	}
	return nil
}

// semver reads major.minor.patch, ignoring a pre-release or build suffix.
func semver(v string) ([3]int, bool) {
	var out [3]int
	v, _, _ = strings.Cut(v, "-")
	v, _, _ = strings.Cut(v, "+")
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

// CodexProfile is the Codex profile, $CODEX_HOME/zentri.config.toml.
func CodexProfile(exe string) ([]byte, error) {
	b, err := kits.ReadFile("codex/zentri.config.toml")
	if err != nil {
		return nil, err
	}
	return fill(b, exe)
}

// OpenCodeEnv are the session variables the OpenCode kit hands its MCP
// server. OpenCode starts a local server with exactly these.
type OpenCodeEnv struct {
	Server, SessionID, TokenFile, Worktree string
}

// OpenCodeConfig is the value of OPENCODE_CONFIG_CONTENT: the zentri MCP
// server, the plugin directory, the directory that holds the
// TemplateSkills, and a rule that allows the server's tools. OpenCode names
// an MCP tool <server>_<tool>, so zentri_* covers them.
func OpenCodeConfig(exe, pluginDir, skillsDir string, env OpenCodeEnv) (string, error) {
	b, err := openCodeConfig(exe, pluginDir, skillsDir, map[string]string{
		"ZENTRI_SERVER":             env.Server,
		"ZENTRI_SESSION_ID":         env.SessionID,
		"ZENTRI_SESSION_TOKEN_FILE": env.TokenFile,
		"ZENTRI_WORKTREE":           env.Worktree,
	})
	return string(b), err
}

// openCodeConfig is OpenCode config JSON with the zentri MCP server, which
// starts with environment, the plugin directory, the skills directory, and
// the rule that allows the server's tools.
//
// OpenCode v2.4.2 scans an absolute path in a config document's skills key
// for <name>/SKILL.md (packages/core/src/config/plugin/skill.ts, resolve),
// and both OPENCODE_CONFIG_CONTENT and /etc/opencode/opencode.json are such
// documents (packages/core/src/config.ts).
func openCodeConfig(exe, pluginDir, skillsDir string, environment map[string]string) ([]byte, error) {
	if err := checkExe(exe); err != nil {
		return nil, err
	}
	if !filepath.IsAbs(pluginDir) {
		return nil, errors.New("adapters: the OpenCode plugin directory must be absolute")
	}
	if !filepath.IsAbs(skillsDir) {
		return nil, errors.New("adapters: the OpenCode skills directory must be absolute")
	}
	type server struct {
		Type        string            `json:"type"`
		Command     []string          `json:"command"`
		Environment map[string]string `json:"environment"`
		Codemode    bool              `json:"codemode"`
	}
	type permission struct {
		Action   string `json:"action"`
		Resource string `json:"resource"`
		Effect   string `json:"effect"`
	}
	var cfg struct {
		MCP struct {
			Servers map[string]server `json:"servers"`
		} `json:"mcp"`
		Plugins     []string     `json:"plugins"`
		Skills      []string     `json:"skills"`
		Permissions []permission `json:"permissions"`
	}
	cfg.MCP.Servers = map[string]server{"zentri": {
		Type:        "local",
		Command:     []string{exe, "mcp"},
		Environment: environment,
		// Codemode would hide the tools behind generated code; the
		// instructions name them directly.
		Codemode: false,
	}}
	cfg.Plugins = []string{pluginDir}
	cfg.Skills = []string{skillsDir}
	cfg.Permissions = []permission{{Action: "zentri_*", Resource: "*", Effect: "allow"}}
	return marshal(cfg)
}

// tree reads one kit directory and fills in exe.
func tree(dir, exe string) ([]File, error) {
	return walk(dir, func(b []byte) ([]byte, error) { return fill(b, exe) })
}

// walk reads one embedded directory, passing each file through edit when
// edit is not nil.
func walk(dir string, edit func([]byte) ([]byte, error)) ([]File, error) {
	var files []File
	err := fs.WalkDir(kits, dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := kits.ReadFile(p)
		if err != nil {
			return err
		}
		if edit != nil {
			if b, err = edit(b); err != nil {
				return err
			}
		}
		files = append(files, File{Path: strings.TrimPrefix(p, dir+"/"), Data: b})
		return nil
	})
	return files, err
}

// fill replaces the placeholders in a kit file with exe.
func fill(b []byte, exe string) ([]byte, error) {
	if err := checkExe(exe); err != nil {
		return nil, err
	}
	str, err := marshal(exe)
	if err != nil {
		return nil, err
	}
	sh, err := marshal(ShellQuote(exe))
	if err != nil {
		return nil, err
	}
	b = bytes.ReplaceAll(b, []byte(`"@ZENTRI@"`), str)
	return bytes.ReplaceAll(b, []byte("@ZENTRI_SH@"), sh[1:len(sh)-1]), nil
}

// checkExe accepts an absolute path that every kit format can carry.
func checkExe(exe string) error {
	if !filepath.IsAbs(exe) || path.Clean(filepath.ToSlash(exe)) != filepath.ToSlash(exe) {
		return errors.New("adapters: the zentri path must be absolute and clean")
	}
	if !utf8.ValidString(exe) || strings.ContainsAny(exe, "\x00\r\n") {
		return errors.New("adapters: the zentri path must be UTF-8 on one line")
	}
	return nil
}

// marshal is compact JSON that leaves <, > and & alone.
func marshal(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// ShellQuote quotes s as one sh word.
func ShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
