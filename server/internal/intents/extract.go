// SPDX-License-Identifier: Apache-2.0

package intents

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"zentri.dev/zentri/pkg/paths"
	"zentri.dev/zentri/server/internal/secretscan"
)

// Input limits (ADR-0006).
const (
	MaxPromptBytes     = 16 << 10
	MaxTouchedAreas    = 50
	maxNormalizedBytes = 4000
	maxSummaryBytes    = 2000
	maxWeakTickets     = 5
	// MaxTicketPatterns and maxPatternLen bound a project's ticket patterns.
	MaxTicketPatterns = 10
	maxPatternLen     = 200
	maxTicketLen      = 64
)

// Extractor names stored with each intent.
const (
	ExtractorHeuristic = "heuristic"
	ExtractorLLM       = "heuristic+llm"
)

// Extraction is what the pipeline learned from a prompt.
type Extraction struct {
	// NormalizedText is the heuristic's lowercase content words. It is what
	// gets embedded, so the same prompt always embeds the same way whether or
	// not an LLM is up.
	NormalizedText string `json:"normalized_text"`
	// Summary is the LLM's one-line description, when an LLM answered.
	Summary *string `json:"summary"`
	// TouchedAreas are normalized repository paths the prompt names.
	TouchedAreas []string `json:"touched_areas"`
	// TicketRef is the ticket the task is about, upper-cased: the first that
	// matched the project's patterns and is not named only in passing (see
	// ticketRoles).
	TicketRef *string `json:"ticket_ref"`
	Extractor string  `json:"extractor"`
	// weakTickets are lowercase IDs such as "led-512", read only when there
	// is no TicketRef. They count only when an existing intent has that
	// exact ticket, because lowercase prose has too many look-alikes
	// ("utf-8", "gpt-4").
	weakTickets []string
	// mentioned are the tickets the prompt names only in passing, such as
	// "see LED-88". They never decide a match.
	mentioned []string
}

// DefaultTicketPatterns are used when a project sets none. A pattern's first
// capture group is the ticket, or the whole match when it has none.
var DefaultTicketPatterns = []string{
	`\b([A-Z][A-Z0-9]{1,9}-[0-9]{1,7})\b`,
	`(?:^|[^\w&#/])(#[1-9][0-9]{0,6})\b`,
}

// weakTicket finds lowercase Jira-style IDs.
var weakTicket = regexp.MustCompile(`\b([a-z][a-z0-9]{1,9}-[0-9]{1,7})\b`)

// notTickets are prefixes that look like ticket keys but name standards or
// versions. They apply only to the default patterns.
var notTickets = map[string]bool{
	"AES": true, "ARM": true, "AVX": true, "COVID": true, "CP": true, "CRC": true, "CSS": true,
	"DES": true, "ECDSA": true, "ECMA": true, "ED": true, "ES": true, "GMT": true, "GPT": true,
	"HTML": true, "HTTP": true, "HTTPS": true, "IE": true, "IPV": true, "ISO": true, "MD": true,
	"MP": true, "PEP": true, "PG": true, "RFC": true, "RSA": true, "SHA": true, "SSL": true,
	"TLS": true, "UTC": true, "UTF": true, "WIN": true,
}

// TicketPatterns is a compiled, validated set of ticket patterns.
type TicketPatterns struct {
	res      []*regexp.Regexp
	defaults bool
}

// CompileTicketPatterns validates and compiles project patterns. An empty
// list means the defaults.
func CompileTicketPatterns(src []string) (TicketPatterns, error) {
	if len(src) == 0 {
		return TicketPatterns{res: mustCompile(DefaultTicketPatterns), defaults: true}, nil
	}
	if len(src) > MaxTicketPatterns {
		return TicketPatterns{}, fmt.Errorf("at most %d ticket patterns", MaxTicketPatterns)
	}
	out := TicketPatterns{}
	for _, s := range src {
		if s == "" || len(s) > maxPatternLen {
			return TicketPatterns{}, fmt.Errorf("a ticket pattern must be 1 to %d bytes", maxPatternLen)
		}
		re, err := regexp.Compile(s)
		if err != nil {
			return TicketPatterns{}, fmt.Errorf("ticket pattern %q: %w", s, err)
		}
		out.res = append(out.res, re)
	}
	return out, nil
}

func mustCompile(src []string) []*regexp.Regexp {
	out := make([]*regexp.Regexp, len(src))
	for i, s := range src {
		out[i] = regexp.MustCompile(s)
	}
	return out
}

// stopWords are dropped from normalized text. The list is plain English
// function words plus the filler that task requests carry.
var stopWords = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(`
		a about above after again against all also am an and any are as at be because been
		before being below between both but by can cannot could did do does doing done down
		during each either etc few for from further get gets getting got had has have having he
		her here hers herself him himself his how however i if in into is it its itself just
		let lets me might more most must my myself need needs no nor not now of off on once only
		or other ought our ours ourselves out over own per please same shall she should so some
		such than that the their theirs them themselves then there these they this those through
		to too under until up upon us very via was we were what when where which while who whom
		why will with within without would you your yours yourself yourselves
		don doesn didn isn aren wasn weren won wouldn couldn shouldn hasn haven ve re ll
		hey hi thanks thank ok okay want wants wanted like make makes making sure
		someone something anything everything thing things way bit really still even
		https http www com org net
	`) {
		m[w] = true
	}
	return m
}()

// ValidatePrompt applies the input bounds.
func ValidatePrompt(prompt string) error {
	switch {
	case strings.TrimSpace(prompt) == "":
		return fmt.Errorf("prompt is empty")
	case len(prompt) > MaxPromptBytes:
		return fmt.Errorf("prompt is longer than %d bytes", MaxPromptBytes)
	case !utf8.ValidString(prompt):
		return fmt.Errorf("prompt is not valid UTF-8")
	case strings.IndexByte(prompt, 0) >= 0:
		return fmt.Errorf("prompt contains a NUL byte")
	}
	return nil
}

// Heuristic extracts without any network call. It never fails on a valid
// prompt, though NormalizedText may be empty when the prompt has only stop
// words.
func Heuristic(prompt string, tickets TicketPatterns, pathOpt paths.Options) Extraction {
	ex := Extraction{Extractor: ExtractorHeuristic, TouchedAreas: []string{}}
	ex.TicketRef, ex.weakTickets, ex.mentioned = tickets.ticketRoles(prompt)
	for _, tok := range strings.Fields(prompt) {
		p, ok := paths.Token(tok)
		if !ok {
			continue
		}
		n, err := paths.Normalize(p, pathOpt)
		if err != nil || slices.Contains(ex.TouchedAreas, n) {
			continue
		}
		ex.TouchedAreas = append(ex.TouchedAreas, n)
		if len(ex.TouchedAreas) == MaxTouchedAreas {
			break
		}
	}
	slices.Sort(ex.TouchedAreas)
	ex.NormalizedText = normalizeText(prompt)
	return ex
}

// words splits text into lowercase letter-and-digit runs.
func words(text string) []string {
	return strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	})
}

func normalizeText(prompt string) string {
	var b strings.Builder
	for _, w := range words(prompt) {
		if stopWords[w] || (len(w) == 1 && !unicode.IsNumber(rune(w[0]))) {
			continue
		}
		if b.Len()+len(w)+1 > maxNormalizedBytes {
			break
		}
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(w)
	}
	return b.String()
}

// LLMOutput is what an LLM extractor returned, already schema-checked by the
// model client.
type LLMOutput struct {
	NormalizedText string
	TouchedAreas   []string
	// TicketRef is the ticket the task is about, or "".
	TicketRef string
	// MentionedTickets are the tickets the task names only in passing.
	MentionedTickets []string
}

// mergeLLM folds a model's output into the heuristic result. The model adds
// a summary and extra touched areas. On tickets it may only demote: the
// heuristic's ticket stays when the model names the same one as the task's
// subject and not as a passing mention, and the model never adds a ticket
// the heuristic did not read as the subject. The embedded text stays with
// the heuristic. So text in a prompt that steers the model can hide a ticket
// match, which leaves the check to the thresholds and the judge, but can
// never create one, and cannot hide a near-identical prompt. Any output that
// fails a check is discarded whole.
func mergeLLM(prompt string, h Extraction, out LLMOutput, tickets TicketPatterns, pathOpt paths.Options) (Extraction, error) {
	summary := strings.TrimSpace(out.NormalizedText)
	if summary == "" || len(summary) > maxSummaryBytes || !utf8.ValidString(summary) {
		return h, fmt.Errorf("summary is empty or too long")
	}
	if len(out.MentionedTickets) > maxMentioned {
		return h, fmt.Errorf("more than %d mentioned tickets", maxMentioned)
	}
	lower := strings.ToLower(prompt)
	ticket := strings.TrimSpace(out.TicketRef)
	for _, t := range append([]string{ticket}, out.MentionedTickets...) {
		if !strings.Contains(lower, strings.ToLower(strings.TrimSpace(t))) {
			return h, fmt.Errorf("a ticket does not appear in the prompt")
		}
	}
	// names reports whether the model's text s names id: as written, or as
	// the project's patterns read it, so a pattern such as `job-([0-9]+)`
	// that stores "4411" still matches the model's "job-4411".
	names := func(s, id string) bool {
		s = strings.TrimSpace(s)
		return strings.EqualFold(s, id) || slices.ContainsFunc(tickets.hits(s), func(t ticketHit) bool { return t.id == id })
	}
	// subject reports whether the model reads id as the task's subject.
	subject := func(id string) bool {
		return ticket != "" && names(ticket, id) && !slices.ContainsFunc(out.MentionedTickets, func(m string) bool {
			return names(m, id)
		})
	}
	if len(out.TouchedAreas) > MaxTouchedAreas {
		return h, fmt.Errorf("more than %d touched areas", MaxTouchedAreas)
	}
	areas := slices.Clone(h.TouchedAreas)
	for _, a := range out.TouchedAreas {
		n, err := paths.Normalize(a, pathOpt)
		if err != nil {
			return h, fmt.Errorf("touched area: %w", err)
		}
		if !slices.Contains(areas, n) && len(areas) < MaxTouchedAreas {
			areas = append(areas, n)
		}
	}
	slices.Sort(areas)
	mentioned := slices.Clone(h.mentioned)
	demote := func(id string) {
		if len(mentioned) < maxMentioned && !slices.Contains(mentioned, id) {
			mentioned = append(mentioned, id)
		}
	}
	if h.TicketRef != nil && !subject(*h.TicketRef) {
		demote(*h.TicketRef)
		h.TicketRef = nil
	}
	var weak []string
	for _, w := range h.weakTickets {
		if subject(w) {
			weak = append(weak, w)
		} else {
			demote(w)
		}
	}
	h.weakTickets, h.mentioned = weak, mentioned
	h.TouchedAreas = areas
	// The summary is shown in Slack and becomes a public pull request title
	// (ADR-0019), so a credential the prompt carried never reaches either.
	summary, _ = secretscan.Redact(summary)
	h.Summary = &summary
	h.Extractor = ExtractorLLM
	return h, nil
}
