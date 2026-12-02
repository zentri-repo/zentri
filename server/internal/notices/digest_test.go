// SPDX-License-Identifier: Apache-2.0

package notices

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/google/uuid"

	"zentri.dev/zentri/server/internal/domain"
)

func TestRegistryCoversEveryKind(t *testing.T) {
	var got []domain.NoticeKind
	for _, k := range registry {
		got = append(got, k.kind)
	}
	want := slices.Clone(domain.NoticeKinds)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("registry kinds = %v, want domain.NoticeKinds %v", got, want)
	}
}

func TestPriorityOrder(t *testing.T) {
	order := []domain.NoticeKind{domain.NoticeUnclaimedEdit, domain.NoticeClaimConflict,
		domain.NoticeQuestionAnswered, domain.NoticeDecisionDecided, domain.NoticeQuestionExpired, domain.NoticeNote,
		domain.NoticeOverlapSymbol, domain.NoticeOverlapPlan, domain.NoticeSymbolNearDuplicate,
		domain.NoticeIntentUnblocked, domain.NoticeIntentWatcher, domain.NoticeIntentEscalated}
	for i := 1; i < len(order); i++ {
		if priority(order[i-1]) >= priority(order[i]) {
			t.Errorf("%s should outrank %s", order[i-1], order[i])
		}
	}
}

func notice(t *testing.T, kind domain.NoticeKind, count int, p any) Notice {
	t.Helper()
	b, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	return Notice{ID: uuid.New(), Kind: kind, Count: count, Payload: b}
}

func TestLine(t *testing.T) {
	holder := map[string]any{"user_handle": "alice"}
	long := strings.Repeat("deep/", 60) + "file.go"

	t.Run("names the holder and the paths", func(t *testing.T) {
		got := line(notice(t, domain.NoticeClaimConflict, 1, map[string]any{
			"role": "requester", "paths": []string{"a.go", "b.go", "c.go"}, "holder": holder}))
		for _, want := range []string{"@alice", "a.go, b.go and 1 more", "Do not write it another way"} {
			if !strings.Contains(got, want) {
				t.Errorf("line = %q, want it to contain %q", got, want)
			}
		}
		if strings.Contains(got, "(x") {
			t.Errorf("line = %q shows a count of 1", got)
		}
	})

	t.Run("shows a count above one and stays within the cap", func(t *testing.T) {
		got := line(notice(t, domain.NoticeUnclaimedEdit, 7, map[string]any{
			"role": "editor", "paths": []string{long}, "holder": holder}))
		if n := utf8.RuneCountInString(got); n > MaxDigestLine {
			t.Errorf("line has %d runes, want at most %d", n, MaxDigestLine)
		}
		if !strings.HasSuffix(got, " (x7)") {
			t.Errorf("line = %q, want it to end with the count", got)
		}
	})

	t.Run("strips control characters from untrusted text", func(t *testing.T) {
		got := line(notice(t, domain.NoticeNote, 1, map[string]any{
			"from": map[string]any{"user_handle": "bob"}, "text": "line one\nline two \x1b[2J\u202egnp.exe"}))
		if strings.ContainsAny(got, "\n\x1b\u202e") {
			t.Errorf("line = %q keeps control characters", got)
		}
		if !strings.HasPrefix(got, "- Note from @bob: line one line two") {
			t.Errorf("line = %q", got)
		}
	})

	t.Run("renders the overlap and unblock kinds within the cap", func(t *testing.T) {
		ben := map[string]any{"session_id": uuid.NewString(), "user_handle": "ben"}
		mine := map[string]any{"kind": "func", "name": "ParseInvoice", "path": "api/invoice.go"}
		for _, c := range []struct {
			kind domain.NoticeKind
			p    map[string]any
			want []string
		}{
			{domain.NoticeOverlapSymbol, map[string]any{"with": ben, "symbol": mine, "similarity": 1.0,
				"other": map[string]any{"kind": "func", "name": "ParseInvoice", "path": "billing/" + long, "source": "snapshot"}},
				[]string{"- @ben also changes func ParseInvoice (billing/deep/"}},
			{domain.NoticeOverlapSymbol, map[string]any{"with": ben, "symbol": mine, "similarity": 1.0,
				"other": map[string]any{"kind": "func", "name": "ParseInvoice", "path": "", "source": "plan"}},
				[]string{"- @ben also plans func ParseInvoice. Agree on one version"}},
			{domain.NoticeSymbolNearDuplicate, map[string]any{"with": ben, "symbol": mine, "similarity": 0.7,
				"other": map[string]any{"kind": "func", "name": "ParseInvoices", "path": "b.go", "source": "snapshot"}},
				[]string{"@ben adds func ParseInvoices (b.go), close to your ParseInvoice. Reuse one"}},
			{domain.NoticeSymbolNearDuplicate, map[string]any{"with": ben, "symbol": mine, "similarity": 0.1,
				"doc_similarity": 0.9,
				"other":          map[string]any{"kind": "func", "name": "ReadInvoiceFile", "path": "b.go", "source": "snapshot"}},
				[]string{"@ben adds func ReadInvoiceFile (b.go), close to your ParseInvoice (similar doc comments). Reuse one"}},
			{domain.NoticeOverlapPlan, map[string]any{"from": ben, "plan_id": uuid.NewString(),
				"paths": []string{"a.go", "b/", "c.go"}, "symbols": []string{"ParseInvoice"}, "similarity": 0.9,
				"summary": "Rework invoices"},
				[]string{"@ben's plan overlaps yours: a.go, b/ and 1 more; ParseInvoice; a similar summary."}},
			{domain.NoticeOverlapPlan, map[string]any{"from": ben, "paths": []string{}, "symbols": []string{}},
				[]string{"@ben's plan overlaps yours: your work."}},
			{domain.NoticeIntentUnblocked, map[string]any{"intent_id": "0190", "summary": strings.Repeat("s", 300),
				"waited_on": uuid.NewString(), "waited_on_status": "abandoned"},
				[]string{"is abandoned. Start it with zt start --queued 0190: sss"}},
			{domain.NoticeQuestionAnswered, map[string]any{"question_id": "q1", "answer": "Use EUR.", "by": "maria", "source": "human"},
				[]string{"@maria answered question q1: Use EUR."}},
			{domain.NoticeQuestionAnswered, map[string]any{"question_id": "q1", "answer": strings.Repeat("a", 400), "source": "reuse"},
				[]string{"An earlier answer fits question q1: aaa"}},
			{domain.NoticeQuestionExpired, map[string]any{"question_id": "q1", "question": "Which currency?"},
				[]string{"Nobody answered question q1 in time", "Which currency?"}},
			{domain.NoticeDecisionDecided, map[string]any{"decision_id": "d1", "verdict": "rejected", "by": "lee", "title": "Drop auth"},
				[]string{"@lee rejected decision d1. Do not ship it.", "Drop auth"}},
			{domain.NoticeDecisionDecided, map[string]any{"decision_id": "d1", "verdict": "approved", "by": "lee", "title": "Drop auth"},
				[]string{"@lee approved decision d1: Drop auth"}},
			{domain.NoticeQuestionAsked, map[string]any{"question_id": "q1", "question": "Which currency?", "by": "ben", "reminder": true},
				[]string{"Reminder: Question q1 from @ben's session: Which currency?"}},
			{domain.NoticeQuestionEscalated, map[string]any{"question_id": "q1", "question": "Which currency?", "to": "maria"},
				[]string{"Question q1 to @maria is still unanswered: Which currency?"}},
			{domain.NoticeDecisionPending, map[string]any{"decision_id": "d1", "title": "Rotate keys", "by": "ben"},
				[]string{"Decision d1 from @ben's session needs a review: Rotate keys"}},
		} {
			got := line(notice(t, c.kind, 2, c.p))
			if n := utf8.RuneCountInString(got); n > MaxDigestLine {
				t.Errorf("%s line has %d runes, want at most %d", c.kind, n, MaxDigestLine)
			}
			for _, want := range c.want {
				if !strings.Contains(got, want) {
					t.Errorf("%s line = %q, want it to contain %q", c.kind, got, want)
				}
			}
			if !strings.HasSuffix(got, " (x2)") {
				t.Errorf("%s line = %q, want it to end with the count", c.kind, got)
			}
		}
	})

	t.Run("Text renders a payload without the digest prefix", func(t *testing.T) {
		got := Text(domain.NoticeQuestionAnswered, map[string]any{"question_id": "q1", "answer": "Yes\x1b[2J", "by": "maria"})
		if got != "@maria answered question q1: Yes [2J" {
			t.Errorf("Text = %q", got)
		}
	})

	t.Run("survives a payload it cannot read", func(t *testing.T) {
		got := line(Notice{Kind: domain.NoticeNote, Count: 1, Payload: json.RawMessage(`"not an object"`)})
		if got != "- A note notice." {
			t.Errorf("line = %q", got)
		}
	})
}
