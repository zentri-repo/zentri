// SPDX-License-Identifier: Apache-2.0

//go:build integration

package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"zentri.dev/zentri/pkg/symbols"
	"zentri.dev/zentri/server/internal/claims"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/intents"
	"zentri.dev/zentri/server/internal/notices"
	"zentri.dev/zentri/server/internal/overlap"
	"zentri.dev/zentri/server/internal/plans"
	"zentri.dev/zentri/server/internal/sessions"
	"zentri.dev/zentri/server/internal/testdb"
)

const baseCommit = "0123456789abcdef0123456789abcdef01234567"

type planReply struct {
	plans.SubmitResult
	Digest string `json:"digest"`
}

type snapshotReply struct {
	plans.SnapshotResult
	Digest string `json:"digest"`
}

func sessionPath(s sessions.Session, rest string) string {
	return "/v1/sessions/" + s.ID.String() + "/" + rest
}

func submit(t *testing.T, w *testdb.World, s sessions.Session, tok testdb.Caller, in any) planReply {
	t.Helper()
	res := w.Do(t, "POST", sessionPath(s, "plans"), tok.Token, in)
	if res.Status != http.StatusCreated {
		t.Fatalf("plan: %d %s", res.Status, res.Body)
	}
	var out planReply
	res.JSON(t, &out)
	return out
}

func snapshot(t *testing.T, w *testdb.World, s sessions.Session, tok testdb.Caller, in any) snapshotReply {
	t.Helper()
	res := w.Do(t, "POST", sessionPath(s, "snapshots"), tok.Token, in)
	if res.Status != http.StatusCreated {
		t.Fatalf("snapshot: %d %s", res.Status, res.Body)
	}
	var out snapshotReply
	res.JSON(t, &out)
	return out
}

func readDiff(t *testing.T, w *testdb.World, s sessions.Session, token, query string) plans.Diff {
	t.Helper()
	res := w.Do(t, "GET", sessionPath(s, "diff")+query, token, nil)
	if res.Status != http.StatusOK {
		t.Fatalf("diff%s: %d %s", query, res.Status, res.Body)
	}
	var d plans.Diff
	res.JSON(t, &d)
	return d
}

// noticesOf returns a session's unacked notices of one kind.
func noticesOf(t *testing.T, w *testdb.World, id uuid.UUID, kind domain.NoticeKind) []notices.Notice {
	t.Helper()
	list, err := w.Notices.List(testdb.Ctx(t), id, true)
	if err != nil {
		t.Fatal(err)
	}
	var out []notices.Notice
	for _, n := range list {
		if n.Kind == kind {
			out = append(out, n)
		}
	}
	return out
}

func payloadOf[T any](t *testing.T, n notices.Notice) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(n.Payload, &v); err != nil {
		t.Fatalf("payload %s: %v", n.Payload, err)
	}
	return v
}

type partyPayload struct {
	SessionID  uuid.UUID `json:"session_id"`
	UserHandle string    `json:"user_handle"`
}

type planNoticePayload struct {
	From       partyPayload `json:"from"`
	PlanID     uuid.UUID    `json:"plan_id"`
	Paths      []string     `json:"paths"`
	Symbols    []string     `json:"symbols"`
	Similarity *float64     `json:"similarity"`
	Summary    string       `json:"summary"`
}

type symbolNoticePayload struct {
	With   partyPayload `json:"with"`
	Symbol struct {
		Name string `json:"name"`
		Path string `json:"path"`
	} `json:"symbol"`
	Other struct {
		Name   string `json:"name"`
		Path   string `json:"path"`
		Source string `json:"source"`
	} `json:"other"`
	Similarity    float64  `json:"similarity"`
	DocSimilarity *float64 `json:"doc_similarity"`
}

// section is one file's part of a unified diff, with lines of two-byte
// characters so that a byte offset can land inside one.
func section(path string, lines int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "diff --git a/%s b/%s\n--- a/%s\n+++ b/%s\n@@ -0,0 +1,%d @@\n", path, path, path, path, lines)
	for i := range lines {
		fmt.Fprintf(&b, "+line %04d %s\n", i, strings.Repeat("é", 40))
	}
	return b.String()
}

// tableEmbedder gives each text in its table that vector, and any other text
// a unit vector of its own, so unlisted texts never look alike.
type tableEmbedder struct {
	mu    sync.Mutex
	table map[string][]float32
	seen  map[string]int
}

func newTableEmbedder(table map[string][]float32) *tableEmbedder {
	return &tableEmbedder{table: table, seen: map[string]int{}}
}

func (*tableEmbedder) Model() string { return "table-test" }

func (e *tableEmbedder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([][]float32, len(texts))
	for i, text := range texts {
		if v, ok := e.table[text]; ok {
			out[i] = v
			continue
		}
		n, ok := e.seen[text]
		if !ok {
			// Axes 0 and 1 belong to the table.
			n = len(e.seen) + 2
			e.seen[text] = n
		}
		out[i] = axis(n, 1, 0)
	}
	return out, nil
}

// axis is a vector with x on axis n and y on axis n+1.
func axis(n int, x, y float32) []float32 {
	v := make([]float32, intents.Dimensions)
	v[n], v[n+1] = x, y
	return v
}

// stuckEmbedder answers only when its context ends.
type stuckEmbedder struct{}

func (stuckEmbedder) Model() string { return "stuck-test" }

func (stuckEmbedder) Embed(ctx context.Context, _ []string) ([][]float32, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestPlansSnapshotsAndDiffsOverHTTP(t *testing.T) {
	w := testdb.NewWorld(t)
	ctx := testdb.Ctx(t)
	project := w.Project(t, "core").ID
	alice := w.User(t, "alice", domain.RoleEngineer)
	bob := w.User(t, "bob", domain.RoleEngineer)
	viewer := w.User(t, "vic", domain.RoleViewer)
	a, aTok := w.Session(t, alice, project)
	b, bTok := w.Session(t, bob, project)

	if d := readDiff(t, w, b, aTok.Token, ""); d.SnapshotID != nil || d.BaseCommit != nil || d.Patch != "" ||
		len(d.Numstat) != 0 || len(d.Symbols) != 0 || d.NextOffset != nil {
		t.Fatalf("diff before any snapshot = %+v", d)
	}

	p := submit(t, w, a, aTok, map[string]any{
		"summary": "Add CSV export to the reports page", "steps": []string{"add the route", "write the encoder"},
		"files": []string{"reports/", "main.go"}, "symbols": []map[string]string{{"kind": "func", "name": "ExportReports"}}})
	if p.PlanID == uuid.Nil || p.SummaryCheck != plans.SummaryCheckDone || p.Redacted || len(p.Overlaps) != 0 || p.Digest != "" {
		t.Fatalf("plan = %+v", p)
	}
	cur, err := w.Plans.Current(ctx, a.ID)
	if err != nil || cur == nil || cur.ID != p.PlanID || len(cur.Steps) != 2 || !slices.Equal(cur.Files, []string{"main.go", "reports/"}) {
		t.Fatalf("current plan = %+v, %v", cur, err)
	}

	patch := section("a.go", 100) + section("b.go", 200) + section("c.go", 50)
	snap := snapshot(t, w, b, bTok, plans.SnapshotInput{
		BaseCommit: baseCommit,
		Numstat: []plans.NumstatEntry{{Path: "a.go", Added: 100}, {Path: "b.go", Added: 200}, {Path: "c.go", Added: 50},
			{Path: "logo.png", Binary: true}},
		Symbols: []symbols.Symbol{{Kind: symbols.Func, Name: "Render", Normalized: "stale", Path: "b.go", Lang: "go",
			Signature: "func Render() string"}},
		Patch: patch,
	})
	if snap.SnapshotID == uuid.Nil || snap.Redacted || len(snap.Overlaps) != 0 {
		t.Fatalf("snapshot = %+v", snap)
	}

	t.Run("a peer session reads the diff whole, a slice at a time", func(t *testing.T) {
		first := readDiff(t, w, b, aTok.Token, "")
		if first.SnapshotID == nil || *first.SnapshotID != snap.SnapshotID || *first.BaseCommit != baseCommit ||
			len(first.Numstat) != 4 || len(first.Symbols) != 1 || first.Symbols[0].Normalized != "render" ||
			first.PatchBytes != len(patch) || first.NextOffset == nil || len(first.Patch) > plans.MaxDiffSlice {
			t.Fatalf("first slice = %+v", first)
		}
		var got strings.Builder
		for off := 0; ; {
			d := readDiff(t, w, b, viewer.Token, fmt.Sprintf("?offset=%d", off))
			if d.Offset != off {
				t.Fatalf("slice at %d starts at %d", off, d.Offset)
			}
			got.WriteString(d.Patch)
			if d.NextOffset == nil {
				break
			}
			off = *d.NextOffset
		}
		if got.String() != patch {
			t.Errorf("paging rebuilt %d bytes, want the %d-byte patch", got.Len(), len(patch))
		}
	})

	t.Run("the path filter cuts the patch and keeps the lists", func(t *testing.T) {
		one := readDiff(t, w, b, aTok.Token, "?path=b.go")
		if one.Patch != section("b.go", 200) || one.PatchBytes != len(one.Patch) || one.NextOffset != nil ||
			len(one.Numstat) != 4 || len(one.Symbols) != 1 {
			t.Errorf("b.go = %d bytes of %d, next %v, %d files", len(one.Patch), one.PatchBytes, one.NextOffset, len(one.Numstat))
		}
		if none := readDiff(t, w, b, aTok.Token, "?path=d.go"); none.Patch != "" || none.PatchBytes != 0 || none.NextOffset != nil {
			t.Errorf("d.go = %+v, want an empty patch", none)
		}
		for _, q := range []string{"?path=./b.go", "?path=a/../b.go", "?offset=-1", "?offset=abc", "?offset=999999"} {
			if res := w.Do(t, "GET", sessionPath(b, "diff")+q, aTok.Token, nil); res.Status != http.StatusUnprocessableEntity ||
				res.ErrorCode() != "invalid_request" {
				t.Errorf("diff%s: %d %s, want 422", q, res.Status, res.Body)
			}
		}
	})

	t.Run("bad plans and snapshots are refused", func(t *testing.T) {
		snapshotWith := func(edit func(*plans.SnapshotInput)) plans.SnapshotInput {
			in := plans.SnapshotInput{BaseCommit: baseCommit, Numstat: []plans.NumstatEntry{{Path: "a.go", Added: 1}}, Patch: "+x\n"}
			edit(&in)
			return in
		}
		for name, tc := range map[string]struct {
			route string
			body  any
		}{
			"plan symbol kind": {"plans", map[string]any{"summary": "x", "symbols": []map[string]string{{"kind": "class", "name": "X"}}}},
			"plan symbol name": {"plans", map[string]any{"summary": "x", "symbols": []map[string]string{{"kind": "func", "name": "--"}}}},
			"plan path":        {"plans", map[string]any{"summary": "x", "files": []string{"../secrets.go"}}},
			"blank summary":    {"plans", map[string]any{"summary": "   "}},
			"snapshot path": {"snapshots", snapshotWith(func(in *plans.SnapshotInput) {
				in.Numstat[0].Path = "./a.go"
			})},
			"snapshot symbol": {"snapshots", snapshotWith(func(in *plans.SnapshotInput) {
				in.Symbols = []symbols.Symbol{{Kind: symbols.Func, Name: "F", Path: "a.go", Lang: "cobol"}}
			})},
			"snapshot commit": {"snapshots", snapshotWith(func(in *plans.SnapshotInput) { in.BaseCommit = "HEAD" })},
			"patch over cap": {"snapshots", snapshotWith(func(in *plans.SnapshotInput) {
				in.Patch = strings.Repeat("x", plans.MaxPatchBytes+1)
			})},
		} {
			res := w.Do(t, "POST", sessionPath(a, tc.route), aTok.Token, tc.body)
			if res.Status != http.StatusUnprocessableEntity || res.ErrorCode() != "invalid_request" {
				t.Errorf("%s: %d %s, want 422", name, res.Status, res.Body)
			}
		}
	})

	t.Run("no one else sends a session's plan or snapshot", func(t *testing.T) {
		good := map[string]any{
			"plans":     map[string]any{"summary": "not yours"},
			"snapshots": snapshotWith0(),
		}
		for route, body := range good {
			for who, tok := range map[string]string{"peer session": bTok.Token, "its owner": alice.Token, "an admin": w.Admin.Token} {
				if res := w.Do(t, "POST", sessionPath(a, route), tok, body); res.Status != http.StatusForbidden {
					t.Errorf("%s as %s: %d %s, want 403", route, who, res.Status, res.Body)
				}
			}
		}
		if cur, err := w.Plans.Current(ctx, a.ID); err != nil || cur.ID != p.PlanID {
			t.Errorf("a refused plan replaced the current one: %+v, %v", cur, err)
		}
	})

	t.Run("thirty plans and thirty snapshots a minute", func(t *testing.T) {
		// A session of its own for each route, so the token's REST bucket
		// (60) is not what runs out.
		for route, tc := range map[string]struct {
			body any
			code string
		}{
			"plans":     {map[string]any{"summary": "again"}, "plan_rate_limited"},
			"snapshots": {snapshotWith0(), "snapshot_rate_limited"},
		} {
			d, dTok := w.Session(t, bob, project)
			for i := range 30 {
				if res := w.Do(t, "POST", sessionPath(d, route), dTok.Token, tc.body); res.Status != http.StatusCreated {
					t.Fatalf("%s %d: %d %s", route, i+1, res.Status, res.Body)
				}
			}
			if res := w.Do(t, "POST", sessionPath(d, route), dTok.Token, tc.body); res.Status != http.StatusTooManyRequests ||
				res.ErrorCode() != tc.code {
				t.Errorf("%s 31: %d %s, want 429 %s", route, res.Status, res.Body, tc.code)
			}
		}
	})

	t.Run("an ended session sends nothing", func(t *testing.T) {
		for _, to := range []domain.SessionStatus{domain.SessionRunning, domain.SessionDone} {
			if _, err := w.Sessions.Transition(ctx, bTok.P.Actor(), b.ID, to); err != nil {
				t.Fatal(err)
			}
		}
		if res := w.Do(t, "POST", sessionPath(b, "plans"), bTok.Token, map[string]any{"summary": "late"}); res.Status < 400 {
			t.Errorf("plan from an ended session: %d %s", res.Status, res.Body)
		}
	})
}

func snapshotWith0() plans.SnapshotInput {
	return plans.SnapshotInput{BaseCommit: baseCommit, Numstat: []plans.NumstatEntry{{Path: "a.go", Added: 1}}, Patch: "+x\n"}
}

// overlapLine names one plan overlap for comparison.
func overlapLine(o planOverlap) string {
	detail := o.Path
	if o.Other != nil {
		detail = o.Other.Name
	}
	return strings.TrimSpace(fmt.Sprintf("%s %s %s %s", o.Reason, o.UserHandle, o.Source, detail))
}

type planOverlap = struct {
	Reason     string    `json:"reason"`
	SessionID  uuid.UUID `json:"session_id"`
	UserHandle string    `json:"user_handle"`
	Source     string    `json:"source"`
	Path       string    `json:"path"`
	Other      *struct {
		Name string `json:"name"`
	} `json:"other"`
	Similarity *float64 `json:"similarity"`
}

func TestPlanOverlaps(t *testing.T) {
	w := testdb.NewWorld(t)
	w.UseModels(t, intents.Config{Embedder: newTableEmbedder(map[string][]float32{
		"Rework the billing export":      axis(0, 1, 0),
		"Rewrite the billing export job": axis(0, 0.98, float32(math.Sqrt(1-0.98*0.98))),
	})})
	ctx := testdb.Ctx(t)
	project := w.Project(t, "core").ID
	var users []testdb.Caller
	for _, h := range []string{"alice", "bob", "carol", "dave", "erin"} {
		users = append(users, w.User(t, h, domain.RoleEngineer))
	}
	a, aTok := w.Session(t, users[0], project)
	b, bTok := w.Session(t, users[1], project)
	c, cTok := w.Session(t, users[2], project)
	d, dTok := w.Session(t, users[3], project)
	e, eTok := w.Session(t, users[4], project)
	far, farTok := w.Session(t, users[4], w.Project(t, "elsewhere").ID)

	for _, cl := range []struct {
		s     sessions.Session
		tok   testdb.Caller
		paths []string
	}{{b, bTok, []string{"api/handlers.go", "main.go"}}, {far, farTok, []string{"main.go"}}} {
		if _, err := w.Claims.Request(ctx, cl.tok.P.Actor(), cl.s.ID, cl.paths, claims.Options{}); err != nil {
			t.Fatal(err)
		}
	}
	submit(t, w, e, eTok, map[string]any{"summary": "Translate the docs", "files": []string{"web/"}})
	submit(t, w, d, dTok, map[string]any{"summary": "Rewrite the billing export job", "files": []string{"docs/"}})
	snapshot(t, w, c, cTok, plans.SnapshotInput{
		BaseCommit: baseCommit,
		Numstat:    []plans.NumstatEntry{{Path: "billing/parse.go", Added: 10}, {Path: "billing/types.go", Added: 5}},
		Symbols: []symbols.Symbol{
			{Kind: symbols.Func, Name: "ParseInvoice", Path: "billing/parse.go", Lang: "go"},
			{Kind: symbols.Type, Name: "InvoiceTotals", Path: "billing/types.go", Lang: "go"},
		},
	})

	plan := map[string]any{
		"summary": "Rework the billing export", "files": []string{"api/", "main.go"},
		"symbols": []map[string]string{{"kind": "func", "name": "parse_invoice"}, {"kind": "type", "name": "InvoiceTotal"}},
	}
	res := w.Do(t, "POST", sessionPath(a, "plans"), aTok.Token, plan)
	if res.Status != http.StatusCreated {
		t.Fatalf("plan: %d %s", res.Status, res.Body)
	}
	var got struct {
		PlanID       uuid.UUID     `json:"plan_id"`
		SummaryCheck string        `json:"summary_check"`
		Overlaps     []planOverlap `json:"overlaps"`
	}
	res.JSON(t, &got)
	if got.SummaryCheck != plans.SummaryCheckDone {
		t.Errorf("summary_check = %q", got.SummaryCheck)
	}
	var lines []string
	for _, o := range got.Overlaps {
		lines = append(lines, overlapLine(o))
		switch o.Reason {
		case "similar_symbol":
			if o.Similarity == nil || *o.Similarity < overlap.NearDuplicateSimilarity || *o.Similarity >= 1 {
				t.Errorf("similar symbol similarity = %v", o.Similarity)
			}
		case "summary":
			if o.Similarity == nil || math.Abs(*o.Similarity-0.98) > 0.005 {
				t.Errorf("summary similarity = %v, want 0.98", o.Similarity)
			}
		}
	}
	slices.Sort(lines)
	want := []string{
		"file bob claim api/handlers.go",
		"file bob claim main.go",
		"similar_symbol carol snapshot InvoiceTotals",
		"summary dave plan",
		"symbol carol snapshot ParseInvoice",
	}
	if !slices.Equal(lines, want) {
		t.Errorf("overlaps =\n%s\nwant\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}

	// Each session the plan overlaps gets one notice that says how.
	byID := map[uuid.UUID]planNoticePayload{}
	for _, s := range []uuid.UUID{b.ID, c.ID, d.ID} {
		ns := noticesOf(t, w, s, domain.NoticeOverlapPlan)
		if len(ns) != 1 {
			t.Fatalf("session %s has %d overlap_plan notices, want 1", s, len(ns))
		}
		byID[s] = payloadOf[planNoticePayload](t, ns[0])
		if p := byID[s]; p.From.SessionID != a.ID || p.From.UserHandle != "alice" || p.PlanID != got.PlanID ||
			p.Summary != "Rework the billing export" {
			t.Errorf("notice to %s = %+v", s, p)
		}
	}
	if p := byID[b.ID]; !slices.Equal(p.Paths, []string{"api/handlers.go", "main.go"}) || len(p.Symbols) != 0 || p.Similarity != nil {
		t.Errorf("bob hears %+v, want his two claimed files", p)
	}
	if p := byID[c.ID]; len(p.Paths) != 0 || !slices.Equal(p.Symbols, []string{"ParseInvoice", "InvoiceTotals"}) {
		t.Errorf("carol hears %+v, want her two symbols", p)
	}
	if p := byID[d.ID]; len(p.Paths) != 0 || len(p.Symbols) != 0 || p.Similarity == nil {
		t.Errorf("dave hears %+v, want a similar summary", p)
	}
	for _, s := range []uuid.UUID{a.ID, e.ID, far.ID} {
		if ns := noticesOf(t, w, s, domain.NoticeOverlapPlan); len(ns) != 0 {
			t.Errorf("session %s got %d overlap_plan notices, want none", s, len(ns))
		}
	}

	// The same plan again folds into the unacked notice and names the new plan.
	again := submit(t, w, a, aTok, plan)
	ns := noticesOf(t, w, b.ID, domain.NoticeOverlapPlan)
	if len(ns) != 1 || ns[0].Count != 2 || payloadOf[planNoticePayload](t, ns[0]).PlanID != again.PlanID {
		t.Errorf("bob's notices after a repeat = %+v", ns)
	}
}

func TestSummaryCheckSkippedWhenTheEmbedderTimesOut(t *testing.T) {
	w := testdb.NewWorld(t)
	w.UseModels(t, intents.Config{Embedder: stuckEmbedder{}, Timeout: 50 * time.Millisecond})
	ctx := testdb.Ctx(t)
	project := w.Project(t, "core").ID
	alice := w.User(t, "alice", domain.RoleEngineer)
	bob := w.User(t, "bob", domain.RoleEngineer)
	a, aTok := w.Session(t, alice, project)
	b, bTok := w.Session(t, bob, project)

	submit(t, w, b, bTok, map[string]any{"summary": "Cache the session list", "files": []string{"cache/"}})
	p := submit(t, w, a, aTok, map[string]any{"summary": "Cache the session list", "files": []string{"cache/store.go"}})
	if p.SummaryCheck != plans.SummaryCheckSkipped || len(p.Overlaps) != 1 || p.Overlaps[0].Reason != "file" {
		t.Fatalf("plan = %+v, want the summary skipped and the file overlap found", p)
	}
	var noVector, noModel bool
	if err := w.Owner.QueryRow(ctx, `SELECT embedding IS NULL, embedding_model IS NULL FROM plans WHERE id = $1`,
		p.PlanID).Scan(&noVector, &noModel); err != nil || !noVector || !noModel {
		t.Errorf("stored embedding: null vector %v, null model %v, %v", noVector, noModel, err)
	}
	if !strings.Contains(w.Logs.String(), "summary embedding failed") {
		t.Errorf("no warning logged:\n%s", w.Logs.String())
	}
}

func TestSnapshotSymbolOverlaps(t *testing.T) {
	w := testdb.NewWorld(t)
	ctx := testdb.Ctx(t)
	project := w.Project(t, "core").ID
	alice := w.User(t, "alice", domain.RoleEngineer)
	bob := w.User(t, "bob", domain.RoleEngineer)
	carol := w.User(t, "carol", domain.RoleEngineer)
	a, aTok := w.Session(t, alice, project)
	b, bTok := w.Session(t, bob, project)
	c, cTok := w.Session(t, carol, project)

	snapshot(t, w, a, aTok, plans.SnapshotInput{
		BaseCommit: baseCommit,
		Numstat:    []plans.NumstatEntry{{Path: "a/parse.go", Added: 3}, {Path: "a/types.go", Added: 2}},
		Symbols: []symbols.Symbol{
			{Kind: symbols.Func, Name: "ParseInvoice", Path: "a/parse.go", Lang: "go"},
			{Kind: symbols.Type, Name: "InvoiceTotals", Path: "a/types.go", Lang: "go"},
		},
	})
	submit(t, w, c, cTok, map[string]any{"summary": "Parse uploaded invoices",
		"symbols": []map[string]string{{"kind": "func", "name": "ParseInvoice"}}})
	bSnap := plans.SnapshotInput{
		BaseCommit: baseCommit,
		Numstat:    []plans.NumstatEntry{{Path: "b/parse.go", Added: 4}},
		Symbols: []symbols.Symbol{
			{Kind: symbols.Func, Name: "parseInvoice", Path: "b/parse.go", Lang: "go"},
			{Kind: symbols.Type, Name: "InvoiceTotal", Path: "b/parse.go", Lang: "go"},
			{Kind: symbols.Func, Name: "Unrelated", Path: "b/parse.go", Lang: "go"},
		},
	}
	got := snapshot(t, w, b, bTok, bSnap)
	var lines []string
	for _, o := range got.Overlaps {
		lines = append(lines, fmt.Sprintf("%s %s %s %s", o.Kind, o.UserHandle, o.Other.Source, o.Other.Name))
	}
	slices.Sort(lines)
	want := []string{
		"overlap_symbol alice snapshot ParseInvoice",
		"overlap_symbol carol plan ParseInvoice",
		"symbol_near_duplicate alice snapshot InvoiceTotals",
	}
	if !slices.Equal(lines, want) {
		t.Fatalf("overlaps = %v, want %v", lines, want)
	}
	for _, s := range []string{"@alice also changes", "@carol also plans", "@alice adds type InvoiceTotals"} {
		if !strings.Contains(got.Digest, s) {
			t.Errorf("bob's digest does not say %q:\n%s", s, got.Digest)
		}
	}

	// Both sides hear about it.
	aDigest, err := w.Notices.Digest(ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"@bob also changes func parseInvoice", "@bob adds type InvoiceTotal"} {
		if !strings.Contains(aDigest, s) {
			t.Errorf("alice's digest does not say %q:\n%s", s, aDigest)
		}
	}
	if ns := noticesOf(t, w, c.ID, domain.NoticeOverlapSymbol); len(ns) != 1 {
		t.Errorf("carol has %d overlap_symbol notices, want 1", len(ns))
	} else if p := payloadOf[symbolNoticePayload](t, ns[0]); p.With.UserHandle != "bob" || p.Symbol.Name != "ParseInvoice" ||
		p.Symbol.Path != "" || p.Other.Name != "parseInvoice" || p.Other.Source != "snapshot" {
		t.Errorf("carol hears %+v, want bob's snapshot against her planned symbol", p)
	}
	near := noticesOf(t, w, a.ID, domain.NoticeSymbolNearDuplicate)
	if len(near) != 1 {
		t.Fatalf("alice has %d near-duplicate notices", len(near))
	}
	if p := payloadOf[symbolNoticePayload](t, near[0]); p.Symbol.Name != "InvoiceTotals" || p.Other.Name != "InvoiceTotal" ||
		p.Other.Source != "snapshot" || p.Other.Path != "b/parse.go" || p.Similarity < overlap.NearDuplicateSimilarity {
		t.Errorf("alice's near-duplicate = %+v", p)
	}

	// The same snapshot again folds into the notices already there.
	snapshot(t, w, b, bTok, bSnap)
	for _, tc := range []struct {
		s    uuid.UUID
		kind domain.NoticeKind
		n    int
	}{
		{a.ID, domain.NoticeOverlapSymbol, 1}, {a.ID, domain.NoticeSymbolNearDuplicate, 1},
		{b.ID, domain.NoticeOverlapSymbol, 2}, {b.ID, domain.NoticeSymbolNearDuplicate, 1},
		{c.ID, domain.NoticeOverlapSymbol, 1},
	} {
		ns := noticesOf(t, w, tc.s, tc.kind)
		if len(ns) != tc.n {
			t.Errorf("session %s has %d %s notices, want %d", tc.s, len(ns), tc.kind, tc.n)
		}
		for _, n := range ns {
			if n.Count != 2 {
				t.Errorf("session %s %s count = %d, want 2", tc.s, tc.kind, n.Count)
			}
		}
	}
}

// Doc comments of the doc-text tests (ADR-0017).
const (
	parseCSVDoc  = "parseCSV splits comma-separated text into rows of fields."
	readCommaDoc = "readCommaSeparated reads comma-separated values and splits them into rows of fields."
)

func docSymbol(kind symbols.Kind, name, path, doc string) symbols.Symbol {
	return symbols.Symbol{Kind: kind, Name: name, Path: path, Lang: "go", Doc: doc}
}

func docSnapshot(path string, syms ...symbols.Symbol) plans.SnapshotInput {
	return plans.SnapshotInput{BaseCommit: baseCommit, Numstat: []plans.NumstatEntry{{Path: path, Added: 9}}, Symbols: syms}
}

// docRows counts a project's doc vectors by model, and its snapshotted
// symbols that name one.
func docRows(t *testing.T, w *testdb.World, project uuid.UUID) (map[string]int, int) {
	t.Helper()
	ctx := testdb.Ctx(t)
	byModel := map[string]int{}
	rows, err := w.Owner.Query(ctx, `SELECT model, count(*) FROM symbol_doc_embeddings WHERE project_id = $1 GROUP BY model`, project)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var model string
		var n int
		if err := rows.Scan(&model, &n); err != nil {
			t.Fatal(err)
		}
		byModel[model] = n
	}
	rows.Close()
	var keyed int
	if err := w.Owner.QueryRow(ctx, `SELECT count(*) FROM session_symbols WHERE project_id = $1 AND doc_key IS NOT NULL`, project).Scan(&keyed); err != nil {
		t.Fatal(err)
	}
	return byModel, keyed
}

func nearLines(os []overlap.SymbolOverlap) []string {
	var out []string
	for _, o := range os {
		doc := "-"
		if o.DocSimilarity != nil {
			doc = "doc"
		}
		out = append(out, fmt.Sprintf("%s %s %s~%s %s", o.Kind, o.UserHandle, o.Symbol.Name, o.Other.Name, doc))
	}
	slices.Sort(out)
	return out
}

// With the default offline embedder, docs are compared lexically in the
// process: parseCSV and readCommaSeparated meet on their docs although
// their names share little.
func TestSnapshotDocNearDuplicates(t *testing.T) {
	w := testdb.NewWorld(t)
	project := w.Project(t, "core").ID
	alice := w.User(t, "alice", domain.RoleEngineer)
	bob := w.User(t, "bob", domain.RoleEngineer)
	a, aTok := w.Session(t, alice, project)
	b, bTok := w.Session(t, bob, project)

	snapshot(t, w, a, aTok, docSnapshot("a/csv.go",
		docSymbol(symbols.Func, "parseCSV", "a/csv.go", parseCSVDoc),
		docSymbol(symbols.Func, "formatDate", "a/csv.go", "formatDate formats a date as an ISO 8601 string."),
		// Too few words to take part, though bob has the same doc.
		docSymbol(symbols.Func, "Get", "a/csv.go", "Get returns the value."),
	))
	bSnap := docSnapshot("b/io.go",
		docSymbol(symbols.Func, "readCommaSeparated", "b/io.go", readCommaDoc),
		// parseCSV's doc on a type: kinds differ, so no match, and the
		// same text shares parseCSV's vector.
		docSymbol(symbols.Type, "CSVRows", "b/io.go", "CSVRows splits comma-separated text into rows of fields."),
		docSymbol(symbols.Func, "printReport", "b/io.go", "printReport writes the monthly sales report to standard output."),
		docSymbol(symbols.Func, "Set", "b/io.go", "Set returns the value."),
	)
	got := snapshot(t, w, b, bTok, bSnap)
	if lines, want := nearLines(got.Overlaps), []string{"symbol_near_duplicate alice readCommaSeparated~parseCSV doc"}; !slices.Equal(lines, want) {
		t.Fatalf("overlaps = %v, want %v", lines, want)
	}
	o := got.Overlaps[0]
	if *o.DocSimilarity < overlap.DocCosineLexical || *o.DocSimilarity > 1 || o.Similarity >= overlap.NearDuplicateSimilarity {
		t.Errorf("overlap = %+v, doc %v", o, *o.DocSimilarity)
	}
	if !strings.Contains(got.Digest, "@alice adds func parseCSV (a/csv.go), close to your readCommaSeparated (similar doc comments)") {
		t.Errorf("bob's digest:\n%s", got.Digest)
	}

	near := noticesOf(t, w, a.ID, domain.NoticeSymbolNearDuplicate)
	if len(near) != 1 {
		t.Fatalf("alice has %d near-duplicate notices", len(near))
	}
	if p := payloadOf[symbolNoticePayload](t, near[0]); p.Symbol.Name != "parseCSV" || p.Other.Name != "readCommaSeparated" ||
		p.DocSimilarity == nil || *p.DocSimilarity != *o.DocSimilarity {
		t.Errorf("alice's near-duplicate = %+v", p)
	}
	// A notice carries the score, never the doc text.
	if strings.Contains(string(near[0].Payload), "comma") {
		t.Errorf("notice payload holds doc text: %s", near[0].Payload)
	}

	// One vector per distinct text in the project, so CSVRows reuses
	// parseCSV's. Get and Set have no key.
	byModel, keyed := docRows(t, w, project)
	if len(byModel) != 1 || byModel[overlap.LexicalModel] != 4 || keyed != 5 {
		t.Fatalf("doc vectors = %v, keyed symbols = %d, want 4 %s vectors and 5 keyed symbols", byModel, keyed, overlap.LexicalModel)
	}

	// The same snapshot again adds no vector and folds into the notice.
	snapshot(t, w, b, bTok, bSnap)
	if byModel, keyed := docRows(t, w, project); byModel[overlap.LexicalModel] != 4 || keyed != 8 {
		t.Errorf("after a repeat: doc vectors = %v, keyed symbols = %d", byModel, keyed)
	}
	if ns := noticesOf(t, w, a.ID, domain.NoticeSymbolNearDuplicate); len(ns) != 1 || ns[0].Count != 2 {
		t.Errorf("alice's near-duplicate notices after a repeat = %+v", ns)
	}
}

// docEmbedder stands in for a measured semantic model. Every text that
// mentions "comma" gets axis 0, and any other text an axis of its own. With
// fail set, every call fails with an error that quotes the texts, as a
// careless model server might. With hang set, a call answers only when its
// context ends.
type docEmbedder struct {
	mu   sync.Mutex
	fail bool
	hang bool
	sent []string
	seen map[string]int
}

func (*docEmbedder) Model() string { return "ollama/embeddinggemma:300m" }

func (e *docEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	e.mu.Lock()
	e.sent = append(e.sent, texts...)
	hang := e.hang
	e.mu.Unlock()
	if hang {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.fail {
		return nil, fmt.Errorf("model refused %q", texts)
	}
	out := make([][]float32, len(texts))
	for i, text := range texts {
		if strings.Contains(text, "comma") {
			out[i] = axis(0, 1, 0)
			continue
		}
		n, ok := e.seen[text]
		if !ok {
			n = 2 * (len(e.seen) + 1)
			e.seen[text] = n
		}
		out[i] = axis(n, 1, 0)
	}
	return out, nil
}

func (e *docEmbedder) take() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := e.sent
	e.sent = nil
	return out
}

// A measured semantic embedder reads the docs, each text once per project.
// When it fails, the snapshot still lands and matches on the vectors already
// stored, and the warning holds no doc text. Vectors of one model never meet
// another's.
func TestSnapshotDocsWithASemanticEmbedder(t *testing.T) {
	w := testdb.NewWorld(t)
	project := w.Project(t, "core").ID
	emb := &docEmbedder{seen: map[string]int{}}
	w.UseModels(t, intents.Config{Embedder: emb})
	var sess []sessions.Session
	var toks []testdb.Caller
	for _, h := range []string{"alice", "bob", "carol", "dave"} {
		s, tok := w.Session(t, w.User(t, h, domain.RoleEngineer), project)
		sess, toks = append(sess, s), append(toks, tok)
	}

	snapshot(t, w, sess[0], toks[0], docSnapshot("a/csv.go",
		docSymbol(symbols.Func, "parseCSV", "a/csv.go", parseCSVDoc),
		docSymbol(symbols.Func, "formatDate", "a/csv.go", "formatDate formats a date as an ISO 8601 string."),
	))
	// The model reads the doc as written, without the leading name.
	if sent := emb.take(); !slices.Equal(sent, []string{"splits comma-separated text into rows of fields.", "formats a date as an ISO 8601 string."}) {
		t.Errorf("sent %q", sent)
	}
	bSnap := docSnapshot("b/io.go",
		docSymbol(symbols.Func, "readCommaSeparated", "b/io.go", readCommaDoc),
		docSymbol(symbols.Func, "printReport", "b/io.go", "printReport writes the monthly sales report to standard output."),
	)
	got := snapshot(t, w, sess[1], toks[1], bSnap)
	if lines, want := nearLines(got.Overlaps), []string{"symbol_near_duplicate alice readCommaSeparated~parseCSV doc"}; !slices.Equal(lines, want) {
		t.Fatalf("bob's overlaps = %v, want %v", lines, want)
	}
	if d := *got.Overlaps[0].DocSimilarity; d != 1 {
		t.Errorf("doc similarity = %v, want 1", d)
	}
	if sent := emb.take(); len(sent) != 2 {
		t.Errorf("bob's snapshot sent %d texts, want 2", len(sent))
	}
	snapshot(t, w, sess[1], toks[1], bSnap)
	if sent := emb.take(); len(sent) != 0 {
		t.Errorf("a repeat snapshot sent %q, want nothing", sent)
	}

	// The model fails. csvRecords has parseCSV's doc, so its vector is
	// stored and it still matches; splitCommaLine's doc is new and takes no
	// part this time.
	emb.mu.Lock()
	emb.fail = true
	emb.mu.Unlock()
	got = snapshot(t, w, sess[2], toks[2], docSnapshot("c/rec.go",
		docSymbol(symbols.Func, "csvRecords", "c/rec.go", "csvRecords splits comma-separated text into rows of fields."),
		docSymbol(symbols.Func, "splitCommaLine", "c/rec.go", "splitCommaLine splits one comma-separated line into its fields."),
	))
	want := []string{
		"symbol_near_duplicate alice csvRecords~parseCSV doc",
		"symbol_near_duplicate bob csvRecords~readCommaSeparated doc",
	}
	if lines := nearLines(got.Overlaps); !slices.Equal(lines, want) {
		t.Errorf("carol's overlaps = %v, want %v", lines, want)
	}
	if sent := emb.take(); len(sent) != 1 {
		t.Errorf("carol's snapshot sent %d texts, want 1", len(sent))
	}
	logs := w.Logs.String()
	if !strings.Contains(logs, "doc embedding failed") || !strings.Contains(logs, `"docs":1,"reason":"error"`) {
		t.Errorf("no warning logged:\n%s", logs)
	}
	if strings.Contains(logs, "comma") {
		t.Errorf("the logs hold doc text:\n%s", logs)
	}

	// Back on the offline default: dave's doc is parseCSV's, but every
	// stored vector is the semantic model's, so nothing is compared.
	w.UseModels(t, intents.Config{})
	got = snapshot(t, w, sess[3], toks[3], docSnapshot("d/csv.go",
		docSymbol(symbols.Func, "readCSVText", "d/csv.go", "readCSVText splits comma-separated text into rows of fields."),
	))
	if len(got.Overlaps) != 0 {
		t.Errorf("dave's overlaps = %v, want none", nearLines(got.Overlaps))
	}
	if byModel, _ := docRows(t, w, project); byModel[emb.Model()] != 4 || byModel[overlap.LexicalModel] != 1 || len(byModel) != 2 {
		t.Errorf("doc vectors = %v", byModel)
	}
}

// stepSymbols are n funcs with distinct docs of enough words.
func stepSymbols(path string, n int) []symbols.Symbol {
	out := make([]symbols.Symbol, n)
	for i := range out {
		name := fmt.Sprintf("step%d", i)
		out[i] = docSymbol(symbols.Func, name, path, fmt.Sprintf("%s runs stage %d of the nightly import job.", name, i))
	}
	return out
}

// The docs of at most 200 symbols of a snapshot take part. At most 32 new
// texts go to a semantic model, and the rest go with a later snapshot. A
// model that does not answer within 2 seconds costs the snapshot its new
// doc vectors, not the snapshot.
func TestSnapshotDocLimits(t *testing.T) {
	w := testdb.NewWorld(t)
	alice := w.User(t, "alice", domain.RoleEngineer)

	core := w.Project(t, "core").ID
	a, aTok := w.Session(t, alice, core)
	snapshot(t, w, a, aTok, docSnapshot("a/steps.go", stepSymbols("a/steps.go", 210)...))
	if byModel, keyed := docRows(t, w, core); byModel[overlap.LexicalModel] != 200 || keyed != 200 {
		t.Errorf("offline: doc vectors = %v, keyed symbols = %d, want 200 and 200", byModel, keyed)
	}

	edge := w.Project(t, "edge").ID
	emb := &docEmbedder{seen: map[string]int{}}
	w.UseModels(t, intents.Config{Embedder: emb})
	b, bTok := w.Session(t, alice, edge)
	snap := docSnapshot("b/steps.go", stepSymbols("b/steps.go", 40)...)
	snapshot(t, w, b, bTok, snap)
	if sent := emb.take(); len(sent) != 32 {
		t.Errorf("the first snapshot sent %d texts, want 32", len(sent))
	}
	snapshot(t, w, b, bTok, snap)
	if sent := emb.take(); len(sent) != 8 {
		t.Errorf("the second snapshot sent %d texts, want the other 8", len(sent))
	}
	if byModel, _ := docRows(t, w, edge); byModel[emb.Model()] != 40 {
		t.Errorf("semantic: doc vectors = %v, want 40", byModel)
	}

	emb.mu.Lock()
	emb.hang = true
	emb.mu.Unlock()
	start := time.Now()
	snapshot(t, w, b, bTok, docSnapshot("b/ledger.go",
		docSymbol(symbols.Func, "loadLedger", "b/ledger.go", "loadLedger reads the accounts journal into memory."),
	))
	if took := time.Since(start); took < 2*time.Second || took > 4*time.Second {
		t.Errorf("a hanging model held the snapshot %v, want about 2s", took)
	}
	if sent := emb.take(); len(sent) != 1 {
		t.Errorf("the hanging snapshot sent %d texts, want 1", len(sent))
	}
	if logs := w.Logs.String(); !strings.Contains(logs, `"docs":1,"reason":"timeout"`) || strings.Contains(logs, "journal") {
		t.Errorf("want a timeout warning without doc text:\n%s", logs)
	}
	// The symbol keeps its doc key, so a later snapshot can embed it.
	if byModel, keyed := docRows(t, w, edge); byModel[emb.Model()] != 40 || keyed != 81 {
		t.Errorf("after a timeout: doc vectors = %v, keyed symbols = %d, want 40 and 81", byModel, keyed)
	}
}

func TestPlansAndSnapshotsAreRedacted(t *testing.T) {
	w := testdb.NewWorld(t)
	ctx := testdb.Ctx(t)
	project := w.Project(t, "core").ID
	alice := w.User(t, "alice", domain.RoleEngineer)
	a, aTok := w.Session(t, alice, project)
	// Fake credentials the secret scan knows, built here so none sits in the
	// source.
	github := "ghp_" + strings.Repeat("Q7", 18)
	aws := "AKIA" + strings.Repeat("Z", 16)

	p := submit(t, w, a, aTok, map[string]any{"summary": "Call the API with " + github, "steps": []string{"export TOKEN=" + github}})
	if !p.Redacted {
		t.Fatalf("plan = %+v, want it redacted", p)
	}
	var summary, steps string
	if err := w.Owner.QueryRow(ctx, `SELECT summary, steps::text FROM plans WHERE id = $1`, p.PlanID).Scan(&summary, &steps); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(summary+steps, github) || !strings.Contains(summary, "[REDACTED:github_token]") {
		t.Errorf("stored plan = %q %q", summary, steps)
	}

	s := snapshot(t, w, a, aTok, plans.SnapshotInput{
		BaseCommit: baseCommit, Numstat: []plans.NumstatEntry{{Path: "cfg.go", Added: 1}},
		Symbols: []symbols.Symbol{{Kind: symbols.Func, Name: "Key", Path: "cfg.go", Lang: "go", Signature: "func Key() string // " + aws}},
		Patch:   "diff --git a/cfg.go b/cfg.go\n+const Key = \"" + aws + "\" // " + github + "\n",
	})
	if !s.Redacted {
		t.Fatalf("snapshot = %+v, want it redacted", s)
	}
	d := readDiff(t, w, a, aTok.Token, "")
	if strings.Contains(d.Patch, github) || strings.Contains(d.Patch, aws) || strings.Contains(d.Symbols[0].Signature, aws) {
		t.Errorf("diff keeps a credential: %q %q", d.Patch, d.Symbols[0].Signature)
	}

	// Each redaction leaves one audit row naming the kinds, never the text.
	for action, want := range map[string]string{
		"plan.redacted":     `["github_token"]`,
		"snapshot.redacted": `["aws_access_key", "github_token"]`,
	} {
		var details []string
		rows, err := w.Owner.Query(ctx, `SELECT detail::text FROM audit_log WHERE action = $1`, action)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var detail string
			if err := rows.Scan(&detail); err != nil {
				t.Fatal(err)
			}
			details = append(details, detail)
		}
		rows.Close()
		if len(details) != 1 || !strings.Contains(details[0], `"kinds": `+want) ||
			strings.Contains(details[0], github) || strings.Contains(details[0], aws) {
			t.Errorf("%s rows = %v", action, details)
		}
	}

	// A clean plan is not audited.
	submit(t, w, a, aTok, map[string]any{"summary": "Nothing secret here"})
	var n int
	if err := w.Owner.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action = 'plan.redacted'`).Scan(&n); err != nil || n != 1 {
		t.Errorf("plan.redacted rows = %d, %v, want 1", n, err)
	}
}

func TestStartQueuedIntent(t *testing.T) {
	w := testdb.NewWorld(t)
	ctx := testdb.Ctx(t)
	proj := w.Project(t, "core")
	alice := w.User(t, "alice", domain.RoleEngineer)
	bob := w.User(t, "bob", domain.RoleEngineer)
	lead := w.User(t, "lee", domain.RoleLead)

	register := func(c testdb.Caller, prompt string, res domain.Resolution) intents.RegisterResult {
		t.Helper()
		w.Clock.Advance(6 * time.Second)
		r, err := w.Intents.Register(ctx, c.P, proj, intents.RegisterInput{Input: intents.Input{Prompt: prompt}, Resolution: res})
		if err != nil || !r.Registered {
			t.Fatalf("register %q as %s: %+v, %v", prompt, c.P.UserID, r, err)
		}
		return r
	}
	unblocked := func(c testdb.Caller) []map[string]any {
		t.Helper()
		list, err := w.Notices.ListUser(ctx, c.P.UserID, true)
		if err != nil {
			t.Fatal(err)
		}
		var out []map[string]any
		for _, n := range list {
			if n.Kind == domain.NoticeIntentUnblocked {
				var p map[string]any
				if err := json.Unmarshal(n.Payload, &p); err != nil {
					t.Fatal(err)
				}
				out = append(out, p)
			}
		}
		return out
	}
	end := func(r intents.RegisterResult, owner testdb.Caller, to domain.SessionStatus) {
		t.Helper()
		if _, err := w.Sessions.Transition(ctx, owner.P.Actor(), r.Session.ID, to); err != nil {
			t.Fatalf("session to %s: %v", to, err)
		}
	}
	start := func(c testdb.Caller, id uuid.UUID) testdb.Response {
		t.Helper()
		return w.Do(t, "POST", "/v1/intents/"+id.String()+"/start", c.Token, nil)
	}

	// Only the owner of an active duplicate may queue behind it.
	const export = "add a CSV export to the reports page"
	first := register(alice, export, "")
	queued := register(alice, export, domain.ResolutionQueue)
	if queued.Intent.Status != domain.IntentQueued || queued.Intent.MatchedIntentID == nil ||
		*queued.Intent.MatchedIntentID != first.Intent.ID {
		t.Fatalf("queued = %+v", queued.Intent)
	}

	if res := start(bob, queued.Intent.ID); res.Status != http.StatusForbidden {
		t.Errorf("another engineer starts it: %d %s, want 403", res.Status, res.Body)
	}

	// Finishing the intent it waits on tells its owner once.
	end(first, alice, domain.SessionRunning)
	end(first, alice, domain.SessionDone)
	if got := unblocked(alice); len(got) != 1 || got[0]["intent_id"] != queued.Intent.ID.String() ||
		got[0]["waited_on"] != first.Intent.ID.String() || got[0]["waited_on_status"] != "done" {
		t.Fatalf("alice's unblocked notices = %v", got)
	}

	res := start(alice, queued.Intent.ID)
	if res.Status != http.StatusCreated {
		t.Fatalf("start: %d %s", res.Status, res.Body)
	}
	var started intents.StartResult
	res.JSON(t, &started)
	if !started.Registered || started.Intent.Status != domain.IntentActive || started.Session == nil ||
		started.Session.UserID != alice.P.UserID || started.Token == "" || started.WaitedOn == nil ||
		started.WaitedOn.IntentID != first.Intent.ID || started.WaitedOn.Status != domain.IntentDone {
		t.Fatalf("started = %s", res.Body)
	}
	if res := start(alice, queued.Intent.ID); res.Status != http.StatusConflict || res.ErrorCode() != "intent_not_queued" {
		t.Errorf("second start: %d %s, want 409", res.Status, res.Body)
	}

	// Abandoning the intent it waits on tells its owner once too, and a lead
	// may start another's queued intent.
	const theme = "add a dark theme toggle to the settings page"
	second := register(alice, theme, "")
	queued2 := register(alice, theme, domain.ResolutionQueue)
	end(second, alice, domain.SessionAbandoned)
	if got := unblocked(alice); len(got) != 2 || got[1]["waited_on"] != second.Intent.ID.String() ||
		got[1]["waited_on_status"] != "abandoned" {
		t.Fatalf("alice's unblocked notices = %v", got)
	}
	if res := start(lead, queued2.Intent.ID); res.Status != http.StatusCreated {
		t.Errorf("lead starts it: %d %s", res.Status, res.Body)
	}
	if got := unblocked(bob); len(got) != 0 {
		t.Errorf("bob got %v, want nothing", got)
	}
}

func TestNotesReachPlansAndSnapshots(t *testing.T) {
	w := testdb.NewWorld(t)
	project := w.Project(t, "core").ID
	var sess []sessions.Session
	var toks []testdb.Caller
	for _, h := range []string{"alice", "bob", "carol", "dave"} {
		s, tok := w.Session(t, w.User(t, h, domain.RoleEngineer), project)
		sess, toks = append(sess, s), append(toks, tok)
	}
	submit(t, w, sess[1], toks[1], map[string]any{"summary": "Restructure the API package", "files": []string{"api/"}})
	snapshot(t, w, sess[2], toks[2], plans.SnapshotInput{BaseCommit: baseCommit,
		Numstat: []plans.NumstatEntry{{Path: "api/x.go", Added: 1}}, Patch: "+x\n"})
	submit(t, w, sess[3], toks[3], map[string]any{"summary": "Restyle the web app", "files": []string{"web/"}})

	res := postNote(t, w, sess[0], toks[0].Token, map[string]any{"text": "renaming api/x.go", "paths": []string{"api/x.go"}})
	if res.Status != http.StatusOK {
		t.Fatalf("post: %d %s", res.Status, res.Body)
	}
	var out noteResult
	res.JSON(t, &out)
	want := []uuid.UUID{sess[1].ID, sess[2].ID}
	slices.SortFunc(want, func(x, y uuid.UUID) int { return strings.Compare(x.String(), y.String()) })
	if !slices.Equal(out.DeliveredTo, want) {
		t.Errorf("delivered_to = %v, want bob's plan and carol's snapshot %v", out.DeliveredTo, want)
	}
}

func TestPlanTablesAreInsertOnly(t *testing.T) {
	w := testdb.NewWorld(t)
	ctx := testdb.Ctx(t)
	var trgm int
	if err := w.App.QueryRow(ctx, `SELECT count(*) FROM pg_extension WHERE extname = 'pg_trgm'`).Scan(&trgm); err != nil || trgm != 1 {
		t.Errorf("pg_trgm installed %d times, %v", trgm, err)
	}
	for _, sql := range []string{
		`UPDATE plans SET redacted = true`, `DELETE FROM plans`,
		`UPDATE session_snapshots SET redacted = true`, `DELETE FROM session_snapshots`,
		`UPDATE session_symbols SET doc = ''`, `DELETE FROM session_symbols`,
		`UPDATE symbol_doc_embeddings SET model = ''`, `DELETE FROM symbol_doc_embeddings`,
	} {
		_, err := w.App.Exec(ctx, sql)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
			t.Errorf("%s as zentri_app: err = %v, want permission denied (42501)", sql, err)
		}
	}
}

func TestMCPPlansAndDiffs(t *testing.T) {
	w := testdb.NewWorld(t)
	srv := w.Server(t)
	project := w.Project(t, "core").ID
	alice := w.User(t, "alice", domain.RoleEngineer)
	bob := w.User(t, "bob", domain.RoleEngineer)
	_, aTok := w.Session(t, alice, project)
	b, bTok := w.Session(t, bob, project)
	agentA, agentB := connectAgent(t, srv.URL, aTok.Token), connectAgent(t, srv.URL, bTok.Token)

	text, _ := agentA.call("zentri_submit_plan", map[string]any{
		"summary": "Split the router into files", "steps": []string{"move the handlers"},
		"files": []string{"router/"}, "symbols": []map[string]any{{"kind": "func", "name": "NewRouter"}}})
	if sub := decode[plans.SubmitResult](t, text); sub.PlanID == uuid.Nil || len(sub.Overlaps) != 0 {
		t.Fatalf("A's plan = %s", text)
	}
	text, _ = agentA.call("zentri_context", nil)
	for _, want := range []string{"Plan: Split the router into files (1 steps).", "Plan files: 1: router/."} {
		if !strings.Contains(text, want) {
			t.Errorf("context does not say %q:\n%s", want, text)
		}
	}

	text, _ = agentB.call("zentri_submit_plan", map[string]any{"summary": "Log every request", "files": []string{"router/log.go"}})
	sub := decode[plans.SubmitResult](t, text)
	if len(sub.Overlaps) == 0 || sub.Overlaps[0].Reason != "file" || sub.Overlaps[0].UserHandle != "alice" {
		t.Fatalf("B's plan = %s, want it to overlap A's directory", text)
	}
	patch := "diff --git a/router/log.go b/router/log.go\n+func LogRequests(h http.Handler) http.Handler {\n"
	snapshot(t, w, b, bTok, plans.SnapshotInput{
		BaseCommit: baseCommit, Numstat: []plans.NumstatEntry{{Path: "router/log.go", Added: 3, Deleted: 1}},
		Symbols: []symbols.Symbol{{Kind: symbols.Func, Name: "LogRequests", Path: "router/log.go", Lang: "go",
			Signature: "func LogRequests(h http.Handler) http.Handler"}},
		Patch: patch,
	})

	text, digest := agentA.call("zentri_get_session_diff", map[string]any{"session_id": b.ID})
	for _, want := range []string{"Diff of session " + b.ID.String() + " against " + baseCommit,
		"Files 1 of 1 (more: false):\n+3 -1 router/log.go",
		"Symbols 1 of 1 (more: false):\nfunc LogRequests router/log.go: func LogRequests(h http.Handler) http.Handler",
		fmt.Sprintf("Patch bytes 0 to %d of %d. This is the last slice.\n%s", len(patch), len(patch), patch)} {
		if !strings.Contains(text, want) {
			t.Errorf("diff does not say %q:\n%s", want, text)
		}
	}
	if !strings.Contains(digest, "@bob") {
		t.Errorf("A's digest = %q, want bob's plan overlap", digest)
	}
	text, _ = agentA.call("zentri_get_session_diff", map[string]any{"session_id": b.ID, "path": "router/none.go"})
	if !strings.Contains(text, "Patch bytes 0 to 0 of 0. This is the last slice.") || !strings.Contains(text, "Files 1 of 1") {
		t.Errorf("filtered diff = %s", text)
	}
}
