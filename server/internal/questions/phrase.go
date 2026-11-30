// SPDX-License-Identifier: Apache-2.0

package questions

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/secretscan"
)

// templateInput is what the template renders.
type templateInput struct {
	// text is the agent's text, or the model's rewrite of it.
	text    string
	kind    domain.QuestionKind
	context string
	options []string
	// task is the intent's summary, or empty.
	task  string
	level domain.SkillLevel
}

// render is the deterministic template (ADR-0009, section 2.2). It quotes
// what it is given and never interprets it. A plain reader gets one line
// naming the task and is told they may answer in their own words. A
// technical reader gets the kind.
func render(in templateInput) string {
	var b strings.Builder
	if in.level == domain.SkillPlain {
		if in.task != "" {
			b.WriteString("About the task: " + in.task + "\n\n")
		}
	} else {
		b.WriteString(capitalize(string(in.kind)) + " question.\n\n")
	}
	b.WriteString(in.text)
	if in.context != "" {
		b.WriteString("\n\nContext: " + in.context)
	}
	if len(in.options) > 0 {
		b.WriteString("\n")
		for i, o := range in.options {
			b.WriteString("\n" + strconv.Itoa(i+1) + ". " + o)
		}
	}
	if in.level == domain.SkillPlain {
		if len(in.options) > 0 {
			b.WriteString("\n\nPick a number, or answer in your own words.")
		} else {
			b.WriteString("\n\nAnswer in your own words.")
		}
	}
	return b.String()
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// urlLike matches what a reader could follow: a scheme or a www. host.
var urlLike = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://\S+|\bwww\.\S+`)

// phrase returns the recipient's text and who wrote it. A plain reader gets
// the model's rewrite of the agent's text when a phraser is set and its
// output holds up. Every failure falls back to the template.
func (s *Service) phrase(ctx context.Context, in templateInput) (string, domain.PhrasedBy) {
	if in.level != domain.SkillPlain || s.phraser == nil {
		return render(in), domain.PhrasedByTemplate
	}
	ctx, cancel := context.WithTimeout(ctx, s.phraseTimeout)
	defer cancel()
	rewrite, err := s.phraser.Phrase(ctx, in.text, in.task)
	if err != nil {
		s.log.WarnContext(ctx, "questions: phrase failed; using the template", "err", err)
		return render(in), domain.PhrasedByTemplate
	}
	if reason := unsafeRewrite(rewrite, in.text); reason != "" {
		s.log.WarnContext(ctx, "questions: rewrite refused; using the template", "reason", reason)
		return render(in), domain.PhrasedByTemplate
	}
	in.text = rewrite
	return render(in), domain.PhrasedByLLM
}

// unsafeRewrite names why a rewrite must not reach a person, or returns "".
// The model read untrusted text, so its output is untrusted too: it must be
// text of bounded size, hold no credential, and add no link the agent did
// not write.
func unsafeRewrite(rewrite, original string) string {
	if len(rewrite) == 0 || len(rewrite) > MaxTextBytes || !utf8.ValidString(rewrite) || strings.IndexByte(rewrite, 0) >= 0 {
		return "not text of 1 to 1024 bytes"
	}
	if _, kinds := secretscan.Redact(rewrite); len(kinds) > 0 {
		return "holds a credential"
	}
	for _, u := range urlLike.FindAllString(rewrite, -1) {
		if !strings.Contains(original, u) {
			return "adds a link"
		}
	}
	return ""
}
