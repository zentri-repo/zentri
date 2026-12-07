// SPDX-License-Identifier: Apache-2.0

//go:build integration

package kb_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"zentri.dev/zentri/server/internal/decisions"
	"zentri.dev/zentri/server/internal/kb"
	"zentri.dev/zentri/server/internal/projects"
	"zentri.dev/zentri/server/internal/testdb"
)

// reader starts a session in the fixture's project and sets the project's
// budget.
func (f *fixture) reader(t *testing.T, budget int) kb.Reader {
	t.Helper()
	if _, err := f.w.Projects.Update(testdb.Ctx(t), f.lead.P.Actor(), f.project.ID, projects.Update{ContextBudgetBytes: &budget}); err != nil {
		t.Fatalf("set budget: %v", err)
	}
	s, _ := f.w.Session(t, f.eng, f.project.ID)
	return kb.Reader{SessionID: s.ID, OrgID: f.project.OrgID, ProjectID: f.project.ID}
}

// size is what one result costs: its encoding, as the session receives it.
func size(t *testing.T, list []kb.Result) int64 {
	t.Helper()
	var n int64
	for _, r := range list {
		raw, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		n += int64(len(raw))
	}
	return n
}

// A session receives results until its budget is spent. The last search
// that fits partly says what it held back, and the next one refuses
// without searching. zt status's usage names every item with the bytes
// the session received.
func TestBudgetRunsOutWithANote(t *testing.T) {
	f := setup(t)
	ctx := testdb.Ctx(t)
	for i := range 4 {
		f.add(t, f.eng, f.project, fmt.Sprintf("Cache runbook %d", i), "Flush the edge cache. "+strings.Repeat("Steps follow. ", 15))
	}
	r := f.reader(t, 1200)
	sq := kb.SearchQuery{Q: "flush the edge cache", Kinds: []kb.Kind{kb.KindDocument}}

	var spent int64
	var got []kb.SessionResults
	for range 3 {
		out, err := f.svc.SearchFor(ctx, r, sq, 0)
		if err != nil {
			t.Fatal(err)
		}
		spent += size(t, out.Results)
		got = append(got, out)
	}
	first, last := got[0], got[2]
	if len(first.Results) == 0 || len(first.Results) == 4 || !first.More || !strings.Contains(first.Note, "results were held back") {
		t.Fatalf("first search = %d results, more %v, note %q; want part of 4 with a note", len(first.Results), first.More, first.Note)
	}
	if first.Budget.LimitBytes != 1200 || first.Budget.UsedBytes != size(t, first.Results) || first.Budget.UsedBytes > 1200 {
		t.Fatalf("first budget = %+v, served %d bytes", first.Budget, size(t, first.Results))
	}
	if len(last.Results) != 0 || !strings.Contains(last.Note, "budget is spent") || !strings.Contains(last.Note, "zt context budget set") {
		t.Fatalf("last search = %+v", last)
	}
	// Once nothing is left, a search refuses before it embeds the query. A
	// lead lowering the budget below what was used leaves nothing.
	if _, err := f.w.Projects.Update(ctx, f.lead.P.Actor(), f.project.ID, projects.Update{ContextBudgetBytes: new(100)}); err != nil {
		t.Fatal(err)
	}
	sent := len(f.emb.texts())
	out, err := f.svc.SearchFor(ctx, r, sq, 0)
	if err != nil || len(out.Results) != 0 || !strings.Contains(out.Note, "nothing was searched") {
		t.Fatalf("search over a lowered budget = %+v, %v", out, err)
	}
	if len(f.emb.texts()) != sent {
		t.Fatal("a search with no budget left reached the embedder")
	}

	u, err := f.svc.Usage(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	if u.UsedBytes != spent || u.LimitBytes != 100 || u.UnlistedServes != 0 {
		t.Fatalf("usage = %+v, want %d bytes used", u, spent)
	}
	var items int64
	for _, it := range u.Items {
		items += it.Bytes
		if it.Kind != kb.KindDocument || !strings.HasPrefix(it.Title, "Cache runbook") || it.Times < 1 {
			t.Fatalf("item = %+v", it)
		}
	}
	if items != spent || len(u.Items) == 0 {
		t.Fatalf("items sum to %d bytes over %d items, want %d", items, len(u.Items), spent)
	}

	// A lead's raise applies at the session's next search.
	if _, err := f.w.Projects.Update(ctx, f.lead.P.Actor(), f.project.ID, projects.Update{ContextBudgetBytes: new(1 << 20)}); err != nil {
		t.Fatal(err)
	}
	out, err = f.svc.SearchFor(ctx, r, sq, 0)
	if err != nil || len(out.Results) != 4 || out.Note != "" || out.More {
		t.Fatalf("after the raise: %+v, %v", out, err)
	}
}

// A budget of 0 keeps a session out of the knowledge base.
func TestZeroBudgetServesNothing(t *testing.T) {
	f := setup(t)
	f.add(t, f.eng, f.project, "Cache runbook", "Flush the edge cache.")
	r := f.reader(t, 0)
	out, err := f.svc.SearchFor(testdb.Ctx(t), r, kb.SearchQuery{Q: "edge cache"}, 0)
	if err != nil || len(out.Results) != 0 || out.Note == "" {
		t.Fatalf("search = %+v, %v", out, err)
	}
	if n := f.count(t, `SELECT count(*) FROM session_context_items WHERE session_id = $1`, r.SessionID); n != 0 {
		t.Fatalf("%d items recorded for a zero budget", n)
	}
}

// Searches at once share one budget: together they never receive more than
// it, and what they received is what is recorded.
func TestConcurrentSearchesDoNotOverspend(t *testing.T) {
	f := setup(t)
	ctx := testdb.Ctx(t)
	for i := range 6 {
		f.add(t, f.eng, f.project, fmt.Sprintf("Deploy note %d", i), "Deploy the edge workers. "+strings.Repeat("More detail. ", 10))
	}
	const budget = 2000
	r := f.reader(t, budget)
	sq := kb.SearchQuery{Q: "deploy the edge workers", Kinds: []kb.Kind{kb.KindDocument}}
	// Each search alone would take everything that fits.
	one, err := f.svc.Search(ctx, f.project.ID, sq)
	if err != nil || size(t, one) <= budget {
		t.Fatalf("one search is %d bytes (%v); the test needs more than the budget", size(t, one), err)
	}

	// Many searches at once, over several sessions, so their charges
	// overlap.
	const rounds, n = 5, 16
	for range rounds {
		s, _ := f.w.Session(t, f.eng, f.project.ID)
		r := kb.Reader{SessionID: s.ID, OrgID: r.OrgID, ProjectID: r.ProjectID}
		// The usage row exists, as after a session's first search, so
		// creating it does not line the searches up.
		if _, err := f.w.Owner.Exec(ctx, `
			INSERT INTO session_context_usage (session_id, org_id, project_id, used_bytes, unlisted_serves, updated_at)
			VALUES ($1, $2, $3, 0, 0, now())`, r.SessionID, r.OrgID, r.ProjectID); err != nil {
			t.Fatal(err)
		}
		var (
			wg    sync.WaitGroup
			mu    sync.Mutex
			total int64
			errs  []error
		)
		for range n {
			wg.Go(func() {
				out, err := f.svc.SearchFor(ctx, r, sq, 0)
				mu.Lock()
				defer mu.Unlock()
				if err != nil {
					errs = append(errs, err)
					return
				}
				total += size(t, out.Results)
			})
		}
		wg.Wait()
		if len(errs) > 0 {
			t.Fatal(errs)
		}
		u, err := f.svc.Usage(ctx, r)
		if err != nil {
			t.Fatal(err)
		}
		if total > budget || u.UsedBytes != total {
			t.Fatalf("%d searches received %d bytes, recorded %d; budget %d", n, total, u.UsedBytes, budget)
		}
	}
}

// room cuts results to the caller's reply before the budget charges them,
// so the session pays only for what it receives.
func TestRoomCutsBeforeCharging(t *testing.T) {
	f := setup(t)
	ctx := testdb.Ctx(t)
	for i := range 3 {
		f.add(t, f.eng, f.project, fmt.Sprintf("Queue note %d", i), "Drain the queue first. "+strings.Repeat("Words. ", 20))
	}
	r := f.reader(t, 1<<20)
	sq := kb.SearchQuery{Q: "drain the queue", Kinds: []kb.Kind{kb.KindDocument}}
	all, err := f.svc.Search(ctx, f.project.ID, sq)
	if err != nil || len(all) != 3 {
		t.Fatalf("search = %d, %v", len(all), err)
	}
	out, err := f.svc.SearchFor(ctx, r, sq, int(size(t, all[:1]))+1)
	if err != nil || len(out.Results) != 1 || !out.More || out.Note != "" {
		t.Fatalf("cut search = %+v, %v", out, err)
	}
	if out.Budget.UsedBytes != size(t, out.Results) {
		t.Fatalf("charged %d bytes for %d received", out.Budget.UsedBytes, size(t, out.Results))
	}
}

// A session lists at most MaxServedItems items. A serve past that adds to
// the totals only, while an item already listed still counts its serves.
func TestServedItemsAreCapped(t *testing.T) {
	f := setup(t)
	ctx := testdb.Ctx(t)
	doc := f.add(t, f.eng, f.project, "Capped runbook", "Rotate the signing keys yearly.")
	r := f.reader(t, 1<<20)
	if _, err := f.w.Owner.Exec(ctx, `
		INSERT INTO session_context_usage (session_id, org_id, project_id, used_bytes, unlisted_serves, updated_at)
		VALUES ($1, $2, $3, $4, 0, '2000-01-01')`, r.SessionID, r.OrgID, r.ProjectID, kb.MaxServedItems*10); err != nil {
		t.Fatal(err)
	}
	if _, err := f.w.Owner.Exec(ctx, `
		INSERT INTO session_context_items (session_id, kind, item_id, bytes, times, first_served_at, last_served_at)
		SELECT $1, 'decision', gen_random_uuid(), 10, 1, '2000-01-01', '2000-01-01'
		FROM generate_series(1, $2::int)`, r.SessionID, kb.MaxServedItems); err != nil {
		t.Fatal(err)
	}
	sq := kb.SearchQuery{Q: "rotate the signing keys", Kinds: []kb.Kind{kb.KindDocument}}
	out, err := f.svc.SearchFor(ctx, r, sq, 0)
	if err != nil || len(out.Results) != 1 || out.Results[0].ID != doc.ID {
		t.Fatalf("search = %+v, %v", out, err)
	}
	u, err := f.svc.Usage(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	if len(u.Items) != kb.MaxServedItems || u.UnlistedServes != 1 || u.UsedBytes != kb.MaxServedItems*10+size(t, out.Results) {
		t.Fatalf("usage = %d items, %d unlisted, %d bytes", len(u.Items), u.UnlistedServes, u.UsedBytes)
	}

	// An item already listed adds to its own row.
	listed := u.Items[0]
	if _, err := f.w.Owner.Exec(ctx, `UPDATE session_context_items SET kind = 'document', item_id = $2
		WHERE session_id = $1 AND item_id = $3`, r.SessionID, doc.ID, listed.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SearchFor(ctx, r, sq, 0); err != nil {
		t.Fatal(err)
	}
	u, err = f.svc.Usage(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	if u.UnlistedServes != 1 || u.Items[0].ID != doc.ID || u.Items[0].Times != 2 || u.Items[0].Title != "Capped runbook" {
		t.Fatalf("usage after a listed serve = %d unlisted, first %+v", u.UnlistedServes, u.Items[0])
	}
}

// Usage reads titles from the session's project only. A row naming an item
// in another project, which no search writes, shows no title.
func TestUsageTitlesStayInTheProject(t *testing.T) {
	f := setup(t)
	ctx := testdb.Ctx(t)
	api := f.w.Project(t, "api")
	other := f.add(t, f.eng, api, "Secret plans of api", "Not for web.")
	s, agent := f.w.Session(t, f.eng, api.ID)
	dec, err := f.w.Decisions.Propose(ctx, agent.P, s.ID, decisions.Input{Title: "Secret decision of api",
		Context: "Not for web.", Decision: "Keep it in api.", Consequences: "None."})
	if err != nil {
		t.Fatal(err)
	}
	r := f.reader(t, 1<<20)
	if _, err := f.w.Owner.Exec(ctx, `
		INSERT INTO session_context_usage (session_id, org_id, project_id, used_bytes, unlisted_serves, updated_at)
		VALUES ($1, $2, $3, 50, 0, now())`, r.SessionID, r.OrgID, r.ProjectID); err != nil {
		t.Fatal(err)
	}
	for id, kind := range map[uuid.UUID]kb.Kind{other.ID: kb.KindDocument, dec.ID: kb.KindDecision, uuid.New(): kb.KindDocument} {
		if _, err := f.w.Owner.Exec(ctx, `
			INSERT INTO session_context_items (session_id, kind, item_id, bytes, times, first_served_at, last_served_at)
			VALUES ($1, $2, $3, 25, 1, now(), now())`, r.SessionID, kind, id); err != nil {
			t.Fatal(err)
		}
	}
	u, err := f.svc.Usage(ctx, r)
	if err != nil || len(u.Items) != 3 {
		t.Fatalf("usage = %+v, %v", u, err)
	}
	for _, it := range u.Items {
		if it.Title != "" {
			t.Fatalf("item %s shows title %q from outside the project", it.ID, it.Title)
		}
	}
}

// A session that never searched has used nothing and lists nothing.
func TestUsageOfAQuietSession(t *testing.T) {
	f := setup(t)
	r := f.reader(t, 4096)
	u, err := f.svc.Usage(testdb.Ctx(t), r)
	if err != nil || u.UsedBytes != 0 || u.LimitBytes != 4096 || u.Items == nil || len(u.Items) != 0 {
		t.Fatalf("usage = %+v, %v", u, err)
	}
}
