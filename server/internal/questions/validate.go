// SPDX-License-Identifier: Apache-2.0

package questions

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/secretscan"
)

// Input is a question as a session asks it.
type Input struct {
	Text     string              `json:"text"`
	Kind     domain.QuestionKind `json:"kind"`
	Context  string              `json:"context,omitempty"`
	Options  []string            `json:"options,omitempty"`
	Blocking bool                `json:"blocking,omitempty"`
	// Fresh skips answer reuse.
	Fresh bool `json:"fresh,omitempty"`
}

// AnswerInput is a person's answer: an option number or free text.
type AnswerInput struct {
	Option *int   `json:"option,omitempty"`
	Text   string `json:"text,omitempty"`
}

// checked is an Input after validation and the secret scan.
type checked struct {
	text, context string
	options       []string
	kind          domain.QuestionKind
	blocking      bool
	fresh         bool
	redacted      []string
}

func unprocessable(format string, a ...any) error {
	return apperr.Unprocessable(fmt.Sprintf(format, a...))
}

// text reports whether s is valid UTF-8 with no NUL, and not blank.
func text(s string) bool {
	return utf8.ValidString(s) && strings.IndexByte(s, 0) < 0 && strings.TrimSpace(s) != ""
}

func check(in Input) (checked, error) {
	switch {
	case !in.Kind.Valid():
		return checked{}, unprocessable("kind must be product or technical")
	case len(in.Text) == 0 || len(in.Text) > MaxTextBytes || !text(in.Text):
		return checked{}, unprocessable("text must be 1 to %d bytes of text that is not blank", MaxTextBytes)
	case len(in.Context) > MaxContextBytes || (in.Context != "" && !text(in.Context)):
		return checked{}, unprocessable("context must be at most %d bytes of text", MaxContextBytes)
	case len(in.Options) > MaxOptions:
		return checked{}, unprocessable("at most %d options", MaxOptions)
	}
	for i, o := range in.Options {
		if len(o) == 0 || len(o) > MaxOptionBytes || !text(o) {
			return checked{}, unprocessable("options[%d] must be 1 to %d bytes of text that is not blank", i, MaxOptionBytes)
		}
	}
	c := checked{kind: in.Kind, blocking: in.Blocking, fresh: in.Fresh, options: make([]string, len(in.Options))}
	var kinds, k []string
	c.text, kinds = secretscan.Redact(in.Text)
	c.context, k = secretscan.Redact(in.Context)
	kinds = append(kinds, k...)
	for i, o := range in.Options {
		c.options[i], k = secretscan.Redact(o)
		kinds = append(kinds, k...)
	}
	c.redacted = sortedUnique(kinds)
	return c, nil
}

// checkAnswer validates a person's answer against the question's options and
// returns the stored text, the option, and the kinds of credential redacted.
func checkAnswer(in AnswerInput, options []string) (string, *int, []string, error) {
	switch {
	case in.Option != nil && in.Text != "":
		return "", nil, nil, unprocessable("give option or text, not both")
	case in.Option != nil:
		if *in.Option < 1 || *in.Option > len(options) {
			if len(options) == 0 {
				return "", nil, nil, unprocessable("this question has no options; answer with text")
			}
			return "", nil, nil, unprocessable("option must be 1 to %d", len(options))
		}
		return options[*in.Option-1], in.Option, nil, nil
	case in.Text == "":
		return "", nil, nil, unprocessable("give option or text")
	case len(in.Text) > MaxAnswerBytes || !text(in.Text):
		return "", nil, nil, unprocessable("text must be 1 to %d bytes of text that is not blank", MaxAnswerBytes)
	}
	t, kinds := secretscan.Redact(in.Text)
	return t, nil, sortedUnique(kinds), nil
}

func sortedUnique(s []string) []string {
	if len(s) == 0 {
		return nil
	}
	s = slices.Clone(s)
	slices.Sort(s)
	return slices.Compact(s)
}
