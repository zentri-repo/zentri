// SPDX-License-Identifier: Apache-2.0

package hook

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// edit is what one tool call is about to write, as the agent named it.
type edit struct {
	Paths []string // relative to Cwd, or absolute
	Cwd   string   // the tool's working directory; "" means the hook's own
	// Skip means the call writes nothing Zentri claims up front: a shell
	// command, which post-shell checks after it runs.
	Skip bool
}

var errNoPath = errors.New("the tool call names no file")

// extract reads a PreToolUse payload. Each agent has its own shape.
func extract(a Agent, raw []byte) (edit, error) {
	switch a {
	case ClaudeCode:
		return extractClaude(raw)
	case Codex:
		return extractCodex(raw)
	case OpenCode:
		return extractOpenCode(raw)
	}
	return edit{}, fmt.Errorf("agent %q has no pre-edit hook", a)
}

// Claude Code: Edit and Write carry tool_input.file_path. NotebookEdit has
// carried notebook_path, and newer releases send file_path.
func extractClaude(raw []byte) (edit, error) {
	var p struct {
		Cwd       string `json:"cwd"`
		ToolName  string `json:"tool_name"`
		ToolInput struct {
			FilePath     string `json:"file_path"`
			NotebookPath string `json:"notebook_path"`
		} `json:"tool_input"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return edit{}, err
	}
	path := p.ToolInput.FilePath
	if p.ToolName == "NotebookEdit" && p.ToolInput.NotebookPath != "" {
		path = p.ToolInput.NotebookPath
	}
	if path == "" {
		return edit{}, errNoPath
	}
	return edit{Paths: []string{path}, Cwd: p.Cwd}, nil
}

// Codex: apply_patch puts the raw patch in tool_input.command. A Bash
// command is parsed only when it carries a patch; any other command is left
// to post-shell.
func extractCodex(raw []byte) (edit, error) {
	var p struct {
		Cwd       string `json:"cwd"`
		ToolName  string `json:"tool_name"`
		ToolInput struct {
			Command json.RawMessage `json:"command"`
		} `json:"tool_input"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return edit{}, err
	}
	cmd, err := commandText(p.ToolInput.Command)
	if err != nil {
		return edit{}, err
	}
	paths := patchPaths(cmd)
	if p.ToolName == "apply_patch" {
		if len(paths) == 0 {
			return edit{}, errors.New("the patch names no file")
		}
		return edit{Paths: paths, Cwd: p.Cwd}, nil
	}
	if !strings.Contains(cmd, beginPatch) || len(paths) == 0 {
		return edit{Skip: true}, nil
	}
	return edit{Paths: paths, Cwd: p.Cwd}, nil
}

// commandText accepts a command as one string or as an argv array.
func commandText(raw json.RawMessage) (string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s, nil
	}
	var argv []string
	if err := json.Unmarshal(raw, &argv); err != nil {
		return "", errors.New("tool_input.command is neither a string nor a list of strings")
	}
	return strings.Join(argv, " "), nil
}

// OpenCode: the Zentri plugin sends {"tool", "input", "cwd"}. edit and
// write carry input.path; patch carries input.patchText.
func extractOpenCode(raw []byte) (edit, error) {
	var p struct {
		Tool  string `json:"tool"`
		Cwd   string `json:"cwd"`
		Input struct {
			Path      string `json:"path"`
			PatchText string `json:"patchText"`
		} `json:"input"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return edit{}, err
	}
	switch p.Tool {
	case "edit", "write":
		if p.Input.Path == "" {
			return edit{}, errNoPath
		}
		return edit{Paths: []string{p.Input.Path}, Cwd: p.Cwd}, nil
	case "patch":
		paths := patchPaths(p.Input.PatchText)
		if len(paths) == 0 {
			return edit{}, errors.New("the patch names no file")
		}
		return edit{Paths: paths, Cwd: p.Cwd}, nil
	}
	return edit{Skip: true}, nil
}
