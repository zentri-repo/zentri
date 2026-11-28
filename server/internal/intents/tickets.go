// SPDX-License-Identifier: Apache-2.0

package intents

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// A ticket decides a duplicate only when it is the task's main subject. A
// ticket named in passing ("see LED-88", "blocked by QSD-12", "LED-88
// already added retries") gives context and must not make two tasks the
// same work. A cue next to an occurrence, in the same sentence, marks it as
// passing. The lists below are the whole rule, tuned on the cases in
// extract_test.go and on the training pairs in examples/intents/pairs.jsonl.
var (
	// beforeCues are read in the last cueWordsBefore words before a ticket.
	beforeCues = []string{
		"see", "cf", "like", "unlike", "similar to", "same as", "as in",
		"related", "relates to", "follow-up", "followup", "follow up to",
		"after", "blocked by", "blocks", "depends on", "parent", "epic",
		"split from", "spun off", "from", "caused by", "introduced in",
		"regression", "regressed in", "since", "not", "instead of",
		"rather than", "vs", "versus", "mentioned in", "discussed in",
		"came up in", "raised in", "context", "background", "fyi",
		"previously", "earlier", "did in", "done in", "shipped in",
		"landed in", "fixed in", "reverted", "unrelated to", "separate from",
		"other than", "except", "besides", "also",
		// Work in flight or a release the task waits on.
		"heads up", "same release as", "once", "until", "using", "on top of",
		"builds on", "build on",
	}
	// afterCues are read in the first cueWordsAfter words after a ticket,
	// in its clause.
	afterCues = []string{
		"already", "did", "added", "shipped", "fixed", "landed", "merged",
		"introduced", "broke", "caused", "had", "is done", "was done",
		"is closed",
		// Another task in flight in the same code.
		"is rewriting", "is adding", "is changing", "is building", "is touching",
		"is working", "touches",
	}
	beforeCue = cueRE(beforeCues)
	afterCue  = cueRE(afterCues)
)

const (
	cueWordsBefore = 4
	cueWordsAfter  = 3
	// cueReach bounds the bytes read on each side of a ticket, so a long
	// prompt full of tickets stays linear.
	cueReach = 160
	// maxMentioned bounds the passing tickets kept on an Extraction.
	maxMentioned = 20
)

// cueRE matches any cue as whole words. Words inside a cue match across any
// run of spaces, because the words around a ticket are joined by one.
func cueRE(cues []string) *regexp.Regexp {
	alts := make([]string, len(cues))
	for i, c := range cues {
		alts[i] = regexp.QuoteMeta(c)
	}
	return regexp.MustCompile(`\b(?:` + strings.Join(alts, "|") + `)\b`)
}

// ticketHit is one occurrence of a ticket in a prompt.
type ticketHit struct {
	id         string // upper-cased
	start, end int    // byte offsets of the ID
	weak       bool   // a lowercase look-alike such as "led-512"
}

// hits returns every ticket occurrence in text, in text order: each match
// of each pattern and, with the default patterns, each weak lowercase ID.
func (tp TicketPatterns) hits(text string) []ticketHit {
	var out []ticketHit
	add := func(re *regexp.Regexp, weak bool) {
		for _, m := range re.FindAllStringSubmatchIndex(text, -1) {
			start, end := m[0], m[1]
			if len(m) >= 4 && m[2] >= 0 && m[3] > m[2] {
				start, end = m[2], m[3]
			}
			raw := text[start:end]
			start += len(raw) - len(strings.TrimLeftFunc(raw, unicode.IsSpace))
			end -= len(raw) - len(strings.TrimRightFunc(raw, unicode.IsSpace))
			if start >= end || end-start > maxTicketLen {
				continue
			}
			id := strings.ToUpper(text[start:end])
			if tp.defaults {
				if prefix, _, ok := strings.Cut(id, "-"); ok && notTickets[prefix] {
					continue
				}
			}
			out = append(out, ticketHit{id: id, start: start, end: end, weak: weak})
		}
	}
	for _, re := range tp.res {
		add(re, false)
	}
	if tp.defaults {
		add(weakTicket, true)
	}
	slices.SortStableFunc(out, func(a, b ticketHit) int { return a.start - b.start })
	return out
}

// ticketRoles reads which ticket a prompt is about. A ticket ID is mentioned
// when any of its occurrences is passing, so repeating it bare later never
// makes it the subject. The primary ticket is the first ticket in text order
// that is not mentioned, or nil. Weak tickets count only when there is no
// primary, and a mentioned one is dropped.
func (tp TicketPatterns) ticketRoles(text string) (primary *string, weak, mentioned []string) {
	hs := tp.hits(text)
	isMentioned := map[string]bool{}
	for _, h := range hs {
		if !isMentioned[h.id] && passing(text, h.start, h.end) {
			isMentioned[h.id] = true
			if len(mentioned) < maxMentioned {
				mentioned = append(mentioned, h.id)
			}
		}
	}
	for _, h := range hs {
		if !h.weak && !isMentioned[h.id] {
			id := h.id
			return &id, nil, mentioned
		}
	}
	for _, h := range hs {
		if h.weak && !isMentioned[h.id] && !slices.Contains(weak, h.id) {
			if weak = append(weak, h.id); len(weak) == maxWeakTickets {
				break
			}
		}
	}
	return nil, weak, mentioned
}

// passing reports whether the ticket at text[start:end] is named in passing:
// a cue sits among the words just before it in its sentence, or just after
// it in its clause.
func passing(text string, start, end int) bool {
	return beforeCue.MatchString(wordsBefore(text, start)) || afterCue.MatchString(wordsAfter(text, end))
}

// wordsBefore returns the last cueWordsBefore words before text[start:] in
// the same sentence, lowercased and joined by single spaces. The ticket's own
// token, such as a URL prefix or a bracket, is not one of them.
func wordsBefore(text string, start int) string {
	lo := max(0, start-cueReach)
	partial := lo > 0 // the first word may be cut
	for i := start - 1; i >= lo; i-- {
		if sentenceEnd(text, i) {
			lo, partial = i+1, false
			break
		}
	}
	w := text[lo:start]
	f := strings.Fields(w)
	if len(f) > 0 && !endsInSpace(w) {
		f = f[:len(f)-1]
	}
	if partial && len(f) > 0 {
		f = f[1:]
	}
	f = f[max(0, len(f)-cueWordsBefore):]
	return strings.ToLower(strings.Join(f, " "))
}

// wordsAfter returns the first cueWordsAfter words after text[:end] in the
// same clause, lowercased and joined by single spaces. A suffix stuck to the
// ticket, such as "'s", is not one of them.
func wordsAfter(text string, end int) string {
	hi := min(len(text), end+cueReach)
	partial := hi < len(text) // the last word may be cut
	for i := end; i < hi; i++ {
		if sentenceEnd(text, i) || text[i] == ',' || text[i] == ':' {
			hi, partial = i, false
			break
		}
	}
	w := text[end:hi]
	f := strings.Fields(w)
	if partial && len(f) > 0 && !endsInSpace(w) {
		f = f[:len(f)-1]
	}
	if len(f) > 0 && !startsWithSpace(w) {
		f = f[1:]
	}
	f = f[:min(len(f), cueWordsAfter)]
	return strings.ToLower(strings.Join(f, " "))
}

// sentenceEnd reports whether text[i] ends a sentence: a newline or
// semicolon, or . ! ? before a space or the end of text. A dot inside a URL
// or after "cf" or "vs" does not.
func sentenceEnd(text string, i int) bool {
	switch text[i] {
	case '\n', ';':
		return true
	case '.', '!', '?':
		if i+1 < len(text) && !isSpace(text[i+1]) {
			return false
		}
		return text[i] != '.' || !abbreviation(text, i)
	}
	return false
}

// abbreviation reports whether the dot at text[i] ends the word "cf" or "vs".
func abbreviation(text string, i int) bool {
	if i < 2 || i > 2 && isLetter(text[i-3]) {
		return false
	}
	w := strings.ToLower(text[i-2 : i])
	return w == "cf" || w == "vs"
}

func isLetter(b byte) bool { return 'a' <= b|0x20 && b|0x20 <= 'z' }

func isSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\f' || b == '\v'
}

func endsInSpace(s string) bool { return s != "" && isSpace(s[len(s)-1]) }

func startsWithSpace(s string) bool { return s != "" && isSpace(s[0]) }
