// SPDX-License-Identifier: Apache-2.0

//go:build integration

package notices_test

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/notices"
	"zentri.dev/zentri/server/internal/store"
	"zentri.dev/zentri/server/internal/testdb"
)

func insert(t *testing.T, w *testdb.World, session uuid.UUID, kind domain.NoticeKind, key string, payload any) {
	t.Helper()
	if err := store.InTx(testdb.Ctx(t), w.App, func(tx pgx.Tx) error {
		return notices.Insert(testdb.Ctx(t), tx, w.Clock.Now(), session, kind, key, payload)
	}); err != nil {
		t.Fatal(err)
	}
}

func digest(t *testing.T, w *testdb.World, session uuid.UUID) string {
	t.Helper()
	d, err := w.Notices.Digest(testdb.Ctx(t), session)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func note(text string) map[string]any {
	return map[string]any{"from": map[string]any{"user_handle": "bob"}, "text": text}
}

func TestDedupFoldsRepeats(t *testing.T) {
	w := testdb.NewWorld(t)
	ctx := testdb.Ctx(t)
	eng := w.User(t, "eng", domain.RoleEngineer)
	s, _ := w.Session(t, eng, w.Project(t, "core").ID)

	insert(t, w, s.ID, domain.NoticeNote, "same", note("first"))
	if d := digest(t, w, s.ID); !strings.Contains(d, "first") {
		t.Fatalf("digest = %q, want the first note", d)
	}
	w.Clock.Advance(time.Second)
	insert(t, w, s.ID, domain.NoticeNote, "same", note("second"))
	insert(t, w, s.ID, domain.NoticeNote, "same", note("third"))
	insert(t, w, s.ID, domain.NoticeNote, "", note("no key"))
	insert(t, w, s.ID, domain.NoticeNote, "", note("no key"))

	list, err := w.Notices.List(ctx, s.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 3 {
		t.Fatalf("listed %d notices, want 3 (one folded, two without a key)", len(list))
	}
	folded := list[0]
	if folded.Count != 3 || !strings.Contains(string(folded.Payload), "third") {
		t.Fatalf("folded notice = count %d, payload %s, want count 3 and the last payload", folded.Count, folded.Payload)
	}
	// The folded notice stays delivered, so the next digest shows only the
	// two keyless notes.
	if d := digest(t, w, s.ID); strings.Contains(d, "third") || strings.Count(d, "no key") != 2 {
		t.Fatalf("digest after repeats = %q, want only the two keyless notes", d)
	}

	// Once acked, the same key starts a fresh notice.
	if _, err := w.Notices.Ack(ctx, s.ID, []uuid.UUID{folded.ID}); err != nil {
		t.Fatal(err)
	}
	insert(t, w, s.ID, domain.NoticeNote, "same", note("fourth"))
	if d := digest(t, w, s.ID); !strings.Contains(d, "fourth") || strings.Contains(d, "(x") {
		t.Fatalf("digest after ack = %q, want a fresh notice with no count", d)
	}

	// Keys are per kind and per session.
	other, _ := w.Session(t, eng, s.ProjectID)
	insert(t, w, other.ID, domain.NoticeNote, "same", note("elsewhere"))
	insert(t, w, s.ID, domain.NoticeClaimConflict, "same", map[string]any{"role": "holder"})
	if d := digest(t, w, other.ID); !strings.Contains(d, "elsewhere") {
		t.Fatalf("other session digest = %q", d)
	}
	if d := digest(t, w, s.ID); !strings.Contains(d, "asked for") {
		t.Fatalf("conflict with a note's key = %q, want its own notice", d)
	}
}

func TestDigest(t *testing.T) {
	w := testdb.NewWorld(t)
	eng := w.User(t, "eng", domain.RoleEngineer)
	s, _ := w.Session(t, eng, w.Project(t, "core").ID)

	if d := digest(t, w, s.ID); d != "" {
		t.Fatalf("digest with no notices = %q, want empty", d)
	}

	// Older notes, then a conflict, then the newest note, then an edit.
	insert(t, w, s.ID, domain.NoticeNote, "", note("oldest note"))
	w.Clock.Advance(time.Second)
	insert(t, w, s.ID, domain.NoticeNote, "", note("older note"))
	w.Clock.Advance(time.Second)
	insert(t, w, s.ID, domain.NoticeClaimConflict, "", map[string]any{
		"role": "requester", "paths": []string{"a.go"}, "holder": map[string]any{"user_handle": "alice"}})
	w.Clock.Advance(time.Second)
	insert(t, w, s.ID, domain.NoticeNote, "", note("newest note"))
	w.Clock.Advance(time.Second)
	insert(t, w, s.ID, domain.NoticeUnclaimedEdit, "", map[string]any{
		"role": "editor", "paths": []string{strings.Repeat("long/", 50) + "b.go"}, "holder": map[string]any{"user_handle": "alice"}})

	d := digest(t, w, s.ID)
	lines := strings.Split(d, "\n")
	if len(lines) != 5 {
		t.Fatalf("digest = %q, want a header, three notices, and a more line", d)
	}
	if lines[0] != "Zentri notices:" {
		t.Errorf("header = %q", lines[0])
	}
	for i, want := range []string{"You edited", "a.go is held by @alice's session", "newest note"} {
		if !strings.Contains(lines[i+1], want) {
			t.Errorf("line %d = %q, want it to contain %q", i+1, lines[i+1], want)
		}
		if n := len([]rune(lines[i+1])); n > notices.MaxDigestLine {
			t.Errorf("line %d has %d runes", i+1, n)
		}
	}
	if lines[4] != "2 more. Call zentri_check_inbox." {
		t.Errorf("more line = %q", lines[4])
	}

	// The next digest shows the rest, newest first, with no more line.
	d = digest(t, w, s.ID)
	if want := "Zentri notices:\n- Note from @bob: older note\n- Note from @bob: oldest note"; d != want {
		t.Fatalf("second digest = %q, want %q", d, want)
	}
	if d := digest(t, w, s.ID); d != "" {
		t.Fatalf("digest after everything was delivered = %q, want empty", d)
	}

	// Delivered notices stay unacked for zentri_check_inbox.
	list, err := w.Notices.List(testdb.Ctx(t), s.ID, true)
	if err != nil || len(list) != 5 {
		t.Fatalf("unacked after digests = %d, %v, want 5", len(list), err)
	}
}
