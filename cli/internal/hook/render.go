// SPDX-License-Identifier: Apache-2.0

package hook

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"unicode"

	"zentri.dev/zentri/cli/internal/client"
)

// maxText caps a reason or a context. Claude Code drops additionalContext
// past 10,000 characters.
const maxText = 10000

// The event names Claude Code and Codex use.
var hookEventName = map[Event]string{
	PreEdit:      "PreToolUse",
	PostShell:    "PostToolUse",
	SessionStart: "SessionStart",
	Prompt:       "UserPromptSubmit",
}

// render prints an outcome the way the agent reads it.
//
// Claude Code and Codex read hookSpecificOutput. Zentri never prints an
// allow decision for them: no decision lets the agent's own permission rules
// apply, and Codex rejects a bare allow. No output at all means nothing to
// say.
//
// OpenCode's plugin reads {"decision", "reason", "context"} on every call.
func render(w io.Writer, a Agent, e Event, o Outcome) error {
	o.Deny = capText(o.Deny)
	o.Context = capText(o.Context)
	if a == OpenCode {
		out := struct {
			Decision string `json:"decision"`
			Reason   string `json:"reason,omitempty"`
			Context  string `json:"context,omitempty"`
		}{Decision: "allow", Reason: o.Deny, Context: o.Context}
		if o.Deny != "" {
			out.Decision = "deny"
		}
		return writeLine(w, out)
	}
	type specific struct {
		HookEventName            string `json:"hookEventName"`
		PermissionDecision       string `json:"permissionDecision,omitempty"`
		PermissionDecisionReason string `json:"permissionDecisionReason,omitempty"`
		AdditionalContext        string `json:"additionalContext,omitempty"`
	}
	s := specific{HookEventName: hookEventName[e]}
	switch {
	case o.Deny != "" && e == PreEdit:
		s.PermissionDecision = "deny"
		s.PermissionDecisionReason = o.Deny
	case o.Context != "":
		s.AdditionalContext = o.Context
	default:
		return nil
	}
	return writeLine(w, struct {
		HookSpecificOutput specific `json:"hookSpecificOutput"`
	}{s})
}

func writeLine(w io.Writer, v any) error {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return err
	}
	_, err := w.Write(b.Bytes())
	return err
}

func capText(s string) string {
	r := []rune(s)
	if len(r) <= maxText {
		return s
	}
	return string(r[:maxText-1]) + "…"
}

// maxHeldLines caps how many held files one message lists.
const maxHeldLines = 5

// heldLines lists held files with their holders, one per line. Every field
// comes from the server and is cleaned before the agent reads it.
func heldLines(denied []client.Denial) string {
	var b strings.Builder
	for i, d := range denied {
		if i == maxHeldLines {
			fmt.Fprintf(&b, "- and %d more\n", len(denied)-maxHeldLines)
			break
		}
		h := d.Holder
		fmt.Fprintf(&b, "- %s is held by @%s (session %s", oneLine(d.Path, 300), oneLine(h.UserHandle, 64), shortID(h.SessionID))
		if s := oneLine(h.IntentSummary, 120); s != "" {
			fmt.Fprintf(&b, ", working on %q", s)
		}
		b.WriteString(")\n")
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// shortID is the display form of a session ID, as zt prints it: the last 8
// characters, which are the random part of a UUIDv7.
func shortID(id string) string {
	id = oneLine(id, 64)
	if len(id) < 8 {
		return id
	}
	return strings.ToLower(id[len(id)-8:])
}

// oneLine makes server or agent text safe to show on one line, at most n
// runes.
func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(client.Clean(s)), " ")
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

// digestText is the server's notice digest made safe to show: control
// characters become spaces, except the newlines and tabs that lay it out.
func digestText(d string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && unicode.IsControl(r) {
			return ' '
		}
		return r
	}, d))
}

// join joins the non-empty parts with a blank line.
func join(parts ...string) string {
	var keep []string
	for _, p := range parts {
		if p != "" {
			keep = append(keep, p)
		}
	}
	return strings.Join(keep, "\n\n")
}

// statusPaths reads `git status --porcelain=v1 -z`. A rename or copy entry
// is followed by its source path, and both are returned.
func statusPaths(out []byte) []string {
	var paths []string
	toks := strings.Split(string(out), "\x00")
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		if len(t) < 4 {
			continue
		}
		paths = append(paths, t[3:])
		if x, y := t[0], t[1]; x == 'R' || x == 'C' || y == 'R' || y == 'C' {
			if i+1 < len(toks) && toks[i+1] != "" {
				paths = append(paths, toks[i+1])
			}
			i++
		}
	}
	return paths
}

// nameStatusPaths reads `git diff --name-status -z`: a status, then one
// path, or two for a rename or copy.
func nameStatusPaths(out []byte) []string {
	var paths []string
	toks := strings.Split(string(out), "\x00")
	for i := 0; i < len(toks); i++ {
		st := toks[i]
		if st == "" {
			continue
		}
		n := 1
		if st[0] == 'R' || st[0] == 'C' {
			n = 2
		}
		for j := 0; j < n && i+1 < len(toks); j++ {
			i++
			if toks[i] != "" {
				paths = append(paths, toks[i])
			}
		}
	}
	return paths
}

func trimNewline(b []byte) string { return strings.TrimRight(string(b), "\r\n") }
