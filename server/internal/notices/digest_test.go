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
	order := []domain.NoticeKind{domain.NoticeUnclaimedEdit, domain.NoticeClaimConflict, domain.NoticeNote}
	for i := 1; i < len(order); i++ {
		if priority(order[i-1]) >= priority(order[i]) {
			t.Errorf("%s should outrank %s", order[i-1], order[i])
		}
	}
	for _, user := range []domain.NoticeKind{domain.NoticeIntentWatcher, domain.NoticeIntentEscalated} {
		if priority(user) <= priority(domain.NoticeNote) {
			t.Errorf("%s should rank below note", user)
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

	t.Run("survives a payload it cannot read", func(t *testing.T) {
		got := line(Notice{Kind: domain.NoticeNote, Count: 1, Payload: json.RawMessage(`"not an object"`)})
		if got != "- A note notice." {
			t.Errorf("line = %q", got)
		}
	})
}
