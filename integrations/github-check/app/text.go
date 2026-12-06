// SPDX-License-Identifier: Apache-2.0

package app

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// maxOutputBytes is GitHub's cap on a check run's summary and on its text,
// counted in characters. Bytes never undercount characters.
const maxOutputBytes = 65535

const truncatedMarker = "\n[truncated]"

// cleanLine drops every control character, newlines included, and caps the
// result at maxBytes. Use it on any value bound for a log line or a title.
func cleanLine(s string, maxBytes int) string {
	s = strings.ToValidUTF8(s, "�")
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == ' ' || r == ' ' {
			return -1
		}
		return r
	}, s)
	return truncateBytes(s, maxBytes)
}

// cleanTitle is s on one line: each run of space becomes one space, the
// ends are trimmed, and the rest is cleanLine.
func cleanTitle(s string, maxBytes int) string {
	return cleanLine(strings.Join(strings.Fields(strings.ToValidUTF8(s, "\uFFFD")), " "), maxBytes)
}

// cleanText is cleanLine for multiline text. It keeps newlines and tabs and
// does not cap the length.
func cleanText(s string) string {
	s = strings.ToValidUTF8(s, "�")
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if unicode.IsControl(r) || r == ' ' || r == ' ' {
			return -1
		}
		return r
	}, s)
}

// escapeMarkdown makes s render as literal text in GitHub Markdown.
func escapeMarkdown(s string) string {
	var b strings.Builder
	for _, r := range s {
		if strings.ContainsRune("\\`*_{}[]()<>#+-.!|~", r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// codeFence returns a backtick fence longer than any backtick run in s, so
// s cannot close it.
func codeFence(s string) string {
	longest, run := 0, 0
	for i := 0; i < len(s); i++ {
		if s[i] == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	return strings.Repeat("`", max(3, longest+1))
}

// truncateBytes cuts s to at most maxBytes on a rune boundary.
func truncateBytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// truncateOutput cuts s to at most maxOutputBytes and marks the cut.
func truncateOutput(s string) string {
	if len(s) <= maxOutputBytes {
		return s
	}
	return truncateBytes(s, maxOutputBytes-len(truncatedMarker)) + truncatedMarker
}
