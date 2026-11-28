// SPDX-License-Identifier: Apache-2.0

//go:build integration

package api_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"zentri.dev/zentri/server/internal/claims"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/sessions"
	"zentri.dev/zentri/server/internal/testdb"
)

type noteResult struct {
	DeliveredTo []uuid.UUID `json:"delivered_to"`
	Digest      *string     `json:"digest"`
}

func postNote(t *testing.T, w *testdb.World, from sessions.Session, token string, body any) testdb.Response {
	t.Helper()
	return w.Do(t, "POST", "/v1/sessions/"+from.ID.String()+"/notes", token, body)
}

func notesOf(t *testing.T, w *testdb.World, id uuid.UUID) []string {
	t.Helper()
	list, err := w.Notices.List(testdb.Ctx(t), id, true)
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, n := range list {
		if n.Kind != domain.NoticeNote {
			continue
		}
		var p struct {
			Text string `json:"text"`
			From struct {
				SessionID  uuid.UUID `json:"session_id"`
				UserHandle string    `json:"user_handle"`
			} `json:"from"`
		}
		if err := json.Unmarshal(n.Payload, &p); err != nil {
			t.Fatal(err)
		}
		texts = append(texts, p.From.UserHandle+": "+p.Text)
	}
	return texts
}

func TestNotesOverHTTP(t *testing.T) {
	w := testdb.NewWorld(t)
	ctx := testdb.Ctx(t)
	project := w.Project(t, "core").ID
	alice := w.User(t, "alice", domain.RoleEngineer)
	bob := w.User(t, "bob", domain.RoleEngineer)
	carol := w.User(t, "carol", domain.RoleEngineer)

	a, aTok := w.Session(t, alice, project)
	b, bTok := w.Session(t, bob, project)
	c, cTok := w.Session(t, carol, project)
	gone, goneTok := w.Session(t, carol, project)
	far, _ := w.Session(t, bob, w.Project(t, "elsewhere").ID)

	claim := func(s sessions.Session, owner testdb.Caller, paths ...string) {
		t.Helper()
		if _, err := w.Claims.Request(ctx, owner.P.Actor(), s.ID, paths, claims.Options{}); err != nil {
			t.Fatal(err)
		}
	}
	claim(a, aTok, "mine.go")
	claim(b, bTok, "a.go")
	claim(c, cTok, "c.go")
	claim(gone, goneTok, "g.go")
	if _, err := w.Sessions.Transition(ctx, goneTok.P.Actor(), gone.ID, domain.SessionFailed); err != nil {
		t.Fatal(err)
	}

	t.Run("by paths reaches the live holders and never the sender", func(t *testing.T) {
		res := postNote(t, w, a, aTok.Token, map[string]any{
			"text": "rebasing a.go onto main", "paths": []string{"./a.go", "c.go", "g.go", "mine.go", "nobody.go"}})
		if res.Status != http.StatusOK {
			t.Fatalf("post: %d %s", res.Status, res.Body)
		}
		var out noteResult
		res.JSON(t, &out)
		want := []uuid.UUID{b.ID, c.ID}
		slices.SortFunc(want, func(x, y uuid.UUID) int { return strings.Compare(x.String(), y.String()) })
		if !slices.Equal(out.DeliveredTo, want) {
			t.Fatalf("delivered_to = %v, want bob's and carol's sessions %v", out.DeliveredTo, want)
		}
		if out.Digest != nil {
			t.Fatalf("digest = %q, want none for a sender with no notices", *out.Digest)
		}
		for _, s := range []uuid.UUID{b.ID, c.ID} {
			if got := notesOf(t, w, s); !slices.Equal(got, []string{"alice: rebasing a.go onto main"}) {
				t.Errorf("session %s notes = %v", s, got)
			}
		}
		for _, s := range []uuid.UUID{a.ID, gone.ID} {
			if got := notesOf(t, w, s); len(got) != 0 {
				t.Errorf("session %s got %v, want nothing", s, got)
			}
		}
	})

	t.Run("no holder is not an error", func(t *testing.T) {
		res := postNote(t, w, a, aTok.Token, map[string]any{"text": "anyone?", "paths": []string{"nobody.go"}})
		if res.Status != http.StatusOK || !strings.Contains(string(res.Body), `"delivered_to":[]`) {
			t.Fatalf("post: %d %s, want an empty delivered_to", res.Status, res.Body)
		}
	})

	t.Run("by session and the digest comes back", func(t *testing.T) {
		res := postNote(t, w, b, bTok.Token, map[string]any{"text": "done with a.go", "session_id": a.ID})
		var out noteResult
		res.JSON(t, &out)
		if res.Status != http.StatusOK || !slices.Equal(out.DeliveredTo, []uuid.UUID{a.ID}) {
			t.Fatalf("post: %d %s", res.Status, res.Body)
		}
		// Alice's next note carries her digest, which shows bob's note.
		res = postNote(t, w, a, aTok.Token, map[string]any{"text": "thanks", "session_id": b.ID})
		res.JSON(t, &out)
		if res.Status != http.StatusOK || out.Digest == nil || !strings.Contains(*out.Digest, "Note from @bob: done with a.go") {
			t.Fatalf("post: %d %s, want bob's note in the digest", res.Status, res.Body)
		}
	})

	t.Run("bad targets", func(t *testing.T) {
		for name, tc := range map[string]struct {
			body   any
			status int
			code   string
		}{
			"both targets":      {map[string]any{"text": "x", "paths": []string{"a.go"}, "session_id": b.ID}, 400, "invalid_request"},
			"no target":         {map[string]any{"text": "x"}, 400, "invalid_request"},
			"empty paths":       {map[string]any{"text": "x", "paths": []string{}}, 400, "invalid_request"},
			"own session":       {map[string]any{"text": "x", "session_id": a.ID}, 400, "invalid_request"},
			"blank text":        {map[string]any{"text": " \n", "session_id": b.ID}, 400, "invalid_request"},
			"text too long":     {map[string]any{"text": strings.Repeat("é", 513), "session_id": b.ID}, 400, "invalid_request"},
			"bad path":          {map[string]any{"text": "x", "paths": []string{"../up.go"}}, 400, "invalid_request"},
			"unknown field":     {map[string]any{"text": "x", "session_id": b.ID, "to": "all"}, 400, "invalid_request"},
			"another project":   {map[string]any{"text": "x", "session_id": far.ID}, 404, "not_found"},
			"no such session":   {map[string]any{"text": "x", "session_id": uuid.New()}, 404, "not_found"},
			"an ended session":  {map[string]any{"text": "x", "session_id": gone.ID}, 409, "session_ended"},
			"from ended sender": {map[string]any{"text": "x", "session_id": b.ID}, 401, ""},
		} {
			t.Run(name, func(t *testing.T) {
				from, tok := a, aTok.Token
				if name == "from ended sender" {
					from, tok = gone, goneTok.Token
				}
				res := postNote(t, w, from, tok, tc.body)
				if res.Status != tc.status || (tc.code != "" && res.ErrorCode() != tc.code) {
					t.Fatalf("%d %s, want %d %s", res.Status, res.Body, tc.status, tc.code)
				}
			})
		}
		// 1024 bytes is the limit, not 1024 characters.
		res := postNote(t, w, a, aTok.Token, map[string]any{"text": strings.Repeat("é", 512), "session_id": b.ID})
		if res.Status != http.StatusOK {
			t.Fatalf("1024 bytes: %d %s", res.Status, res.Body)
		}
	})

	t.Run("only the session's own token", func(t *testing.T) {
		for name, tok := range map[string]string{"its user": carol.Token, "a peer session": bTok.Token} {
			if res := postNote(t, w, c, tok, map[string]any{"text": "ping", "session_id": a.ID}); res.Status != http.StatusForbidden {
				t.Errorf("%s posting as carol's session: %d %s, want 403", name, res.Status, res.Body)
			}
		}
	})

	t.Run("ten a minute", func(t *testing.T) {
		d, dTok := w.Session(t, bob, project)
		send := func() testdb.Response {
			return postNote(t, w, d, dTok.Token, map[string]any{"text": "ping", "session_id": a.ID})
		}
		for i := range 10 {
			if res := send(); res.Status != http.StatusOK {
				t.Fatalf("note %d: %d %s", i+1, res.Status, res.Body)
			}
		}
		if res := send(); res.Status != http.StatusTooManyRequests || res.ErrorCode() != "note_rate_limited" {
			t.Fatalf("note 11: %d %s, want 429", res.Status, res.Body)
		}
		// Ten identical notes fold into one notice for alice.
		pings := 0
		for _, n := range notesOf(t, w, a.ID) {
			if n == "bob: ping" {
				pings++
			}
		}
		if pings != 1 {
			t.Fatalf("alice has %d ping notices, want one folded notice", pings)
		}
		w.Clock.Advance(6 * time.Second)
		if res := send(); res.Status != http.StatusOK {
			t.Fatalf("after 6s: %d %s, want one more note allowed", res.Status, res.Body)
		}
	})
}

// TestSecretScannerRedactsNotes checks threat T18: a credential an agent
// puts in a note is redacted before any session can read it, and the
// redaction is audited without the credential.
func TestSecretScannerRedactsNotes(t *testing.T) {
	w := testdb.NewWorld(t)
	ctx := testdb.Ctx(t)
	project := w.Project(t, "core").ID
	a, aTok := w.Session(t, w.User(t, "alice", domain.RoleEngineer), project)
	b, _ := w.Session(t, w.User(t, "bob", domain.RoleEngineer), project)

	// Built at run time, so no literal here looks like a real key.
	key := "sk-" + strings.Repeat("Zq9", 12)
	res := postNote(t, w, a, aTok.Token, map[string]any{"text": "the staging key is " + key + ", use it", "session_id": b.ID})
	if res.Status != http.StatusOK {
		t.Fatalf("post: %d %s", res.Status, res.Body)
	}
	got := notesOf(t, w, b.ID)
	if !slices.Equal(got, []string{"alice: the staging key is [REDACTED:api_key], use it"}) {
		t.Fatalf("bob's notes = %v, want the key redacted", got)
	}

	var rows int
	if err := w.Owner.QueryRow(ctx, `SELECT count(*) FROM notices WHERE payload::text LIKE '%' || $1 || '%'`, key).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Fatalf("%d notices still hold the key", rows)
	}
	var kinds, actor string
	if err := w.Owner.QueryRow(ctx, `SELECT detail->>'kinds', actor_id::text FROM audit_log
		WHERE action = 'note.redacted' AND target_id = $1`, a.ID.String()).Scan(&kinds, &actor); err != nil {
		t.Fatal(err)
	}
	if kinds != `["api_key"]` || actor != a.ID.String() {
		t.Fatalf("audit kinds = %s, actor = %s; want [\"api_key\"] by alice's session", kinds, actor)
	}
	if err := w.Owner.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE detail::text LIKE '%' || $1 || '%'`, key).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Fatal("the audit log holds the key")
	}

	// A note with nothing to redact writes no audit row.
	postNote(t, w, a, aTok.Token, map[string]any{"text": "rebasing now", "session_id": b.ID})
	if err := w.Owner.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action = 'note.redacted'`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Fatalf("note.redacted rows = %d, want 1", rows)
	}
}
