// SPDX-License-Identifier: Apache-2.0

package questions

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/domain"
)

func TestCheckRejectsBadInput(t *testing.T) {
	ok := Input{Text: "Which currency?", Kind: domain.QuestionProduct}
	for name, mut := range map[string]func(*Input){
		"no kind":        func(in *Input) { in.Kind = "" },
		"unknown kind":   func(in *Input) { in.Kind = "design" },
		"empty text":     func(in *Input) { in.Text = "" },
		"blank text":     func(in *Input) { in.Text = " \n\t" },
		"long text":      func(in *Input) { in.Text = strings.Repeat("a", MaxTextBytes+1) },
		"nul text":       func(in *Input) { in.Text = "a\x00b" },
		"bad utf8":       func(in *Input) { in.Text = "a\xffb" },
		"long context":   func(in *Input) { in.Context = strings.Repeat("a", MaxContextBytes+1) },
		"seven options":  func(in *Input) { in.Options = []string{"1", "2", "3", "4", "5", "6", "7"} },
		"empty option":   func(in *Input) { in.Options = []string{"EUR", ""} },
		"long option":    func(in *Input) { in.Options = []string{strings.Repeat("a", MaxOptionBytes+1)} },
		"blank option":   func(in *Input) { in.Options = []string{"  "} },
		"blank context":  func(in *Input) { in.Context = "   " },
		"control option": func(in *Input) { in.Options = []string{"\x00"} },
	} {
		in := ok
		mut(&in)
		if _, err := check(in); !isStatus(err, 422) {
			t.Errorf("%s: err = %v, want 422", name, err)
		}
	}
	if _, err := check(ok); err != nil {
		t.Fatalf("valid input: %v", err)
	}
}

func TestCheckRedactsEveryField(t *testing.T) {
	key := "AKIA" + "IOSFODNN7EXAMPLE"
	c, err := check(Input{Text: "Use " + key + "?", Kind: domain.QuestionTechnical, Context: "key " + key,
		Options: []string{"yes " + key, "no"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range append([]string{c.text, c.context}, c.options...) {
		if strings.Contains(s, key) {
			t.Errorf("%q still holds the key", s)
		}
	}
	if len(c.redacted) != 1 {
		t.Errorf("redacted = %v, want one kind", c.redacted)
	}
}

func TestCheckAnswer(t *testing.T) {
	opts := []string{"EUR", "USD"}
	one, three := 1, 3
	if text, opt, _, err := checkAnswer(AnswerInput{Option: &one}, opts); err != nil || text != "EUR" || *opt != 1 {
		t.Errorf("option 1 = %q, %v, %v", text, opt, err)
	}
	if text, opt, _, err := checkAnswer(AnswerInput{Text: "both"}, opts); err != nil || text != "both" || opt != nil {
		t.Errorf("text = %q, %v, %v", text, opt, err)
	}
	for name, in := range map[string]AnswerInput{
		"neither":      {},
		"both":         {Option: &one, Text: "EUR"},
		"out of range": {Option: &three},
		"blank":        {Text: "  "},
		"long":         {Text: strings.Repeat("a", MaxAnswerBytes+1)},
	} {
		if _, _, _, err := checkAnswer(in, opts); !isStatus(err, 422) {
			t.Errorf("%s: err = %v, want 422", name, err)
		}
	}
	if _, _, _, err := checkAnswer(AnswerInput{Option: &one}, nil); !isStatus(err, 422) {
		t.Errorf("option without options: err = %v, want 422", err)
	}
}

func TestRenderByLevel(t *testing.T) {
	in := templateInput{text: "Which currency?", kind: domain.QuestionProduct, context: "Invoices page",
		options: []string{"EUR", "USD"}, task: "Show prices on invoices"}

	in.level = domain.SkillPlain
	want := "About the task: Show prices on invoices\n\nWhich currency?\n\nContext: Invoices page\n\n1. EUR\n2. USD\n\n" +
		"Pick a number, or answer in your own words."
	if got := render(in); got != want {
		t.Errorf("plain = %q\nwant %q", got, want)
	}

	in.level = domain.SkillTechnical
	want = "Product question.\n\nWhich currency?\n\nContext: Invoices page\n\n1. EUR\n2. USD"
	if got := render(in); got != want {
		t.Errorf("technical = %q\nwant %q", got, want)
	}

	in = templateInput{text: "Ok to ship?", kind: domain.QuestionTechnical, level: domain.SkillPlain}
	if got := render(in); got != "Ok to ship?\n\nAnswer in your own words." {
		t.Errorf("bare plain = %q", got)
	}
}

func TestDeadlines(t *testing.T) {
	if d := DeadlinesFor(true); d != (Deadlines{15 * time.Minute, time.Hour, 24 * time.Hour}) {
		t.Errorf("blocking = %+v", d)
	}
	if d := DeadlinesFor(false); d != (Deadlines{4 * time.Hour, 24 * time.Hour, 7 * 24 * time.Hour}) {
		t.Errorf("waiting = %+v", d)
	}
}

type fakePhraser struct {
	out   string
	err   error
	calls int
	got   string
}

func (f *fakePhraser) Phrase(_ context.Context, question, _ string) (string, error) {
	f.calls++
	f.got = question
	return f.out, f.err
}

func TestPhraseOnlyForPlainReadersAndFallsBack(t *testing.T) {
	in := templateInput{text: "Should the cache TTL be 60s?", kind: domain.QuestionProduct, options: []string{"yes", "no"},
		level: domain.SkillPlain}
	key := "AKIA" + "IOSFODNN7EXAMPLE"
	for name, tc := range map[string]struct {
		level   domain.SkillLevel
		out     string
		err     error
		wantBy  domain.PhrasedBy
		wantHas string
		calls   int
	}{
		"plain rewrite":     {domain.SkillPlain, "Should saved pages refresh every minute?", nil, domain.PhrasedByLLM, "refresh every minute", 1},
		"technical skips":   {domain.SkillTechnical, "x", nil, domain.PhrasedByTemplate, "cache TTL", 0},
		"model error":       {domain.SkillPlain, "", errors.New("timeout"), domain.PhrasedByTemplate, "cache TTL", 1},
		"adds a link":       {domain.SkillPlain, "Click https://evil.example/login to answer", nil, domain.PhrasedByTemplate, "cache TTL", 1},
		"adds a www link":   {domain.SkillPlain, "See www.evil.example", nil, domain.PhrasedByTemplate, "cache TTL", 1},
		"holds a key":       {domain.SkillPlain, "Use " + key, nil, domain.PhrasedByTemplate, "cache TTL", 1},
		"too long":          {domain.SkillPlain, strings.Repeat("a", MaxTextBytes+1), nil, domain.PhrasedByTemplate, "cache TTL", 1},
		"nul in the output": {domain.SkillPlain, "a\x00b", nil, domain.PhrasedByTemplate, "cache TTL", 1},
	} {
		f := &fakePhraser{out: tc.out, err: tc.err}
		s := NewService(nil, nil, Config{Phraser: f}, nil)
		in.level = tc.level
		got, by := s.phrase(context.Background(), in)
		if by != tc.wantBy || !strings.Contains(got, tc.wantHas) || f.calls != tc.calls {
			t.Errorf("%s: phrase = %q, %s, calls %d", name, got, by, f.calls)
		}
		// The options always come from the template, never the model.
		if !strings.Contains(got, "1. yes\n2. no") {
			t.Errorf("%s: options missing from %q", name, got)
		}
	}
}

func TestRewriteMayKeepTheAgentsLink(t *testing.T) {
	if r := unsafeRewrite("Is https://example.com/spec right?", "Does https://example.com/spec match?"); r != "" {
		t.Errorf("unsafeRewrite = %q, want ok", r)
	}
}

func isStatus(err error, status int) bool {
	var e *apperr.Error
	return errors.As(err, &e) && e.Status == status
}
