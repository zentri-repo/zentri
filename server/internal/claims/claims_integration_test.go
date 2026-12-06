// SPDX-License-Identifier: Apache-2.0

//go:build integration

package claims_test

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/audit"
	"zentri.dev/zentri/server/internal/claims"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/intents"
	"zentri.dev/zentri/server/internal/testdb"
)

type racer struct {
	id     uuid.UUID
	caller testdb.Caller
}

func startSessions(t *testing.T, w *testdb.World, n int) []racer {
	t.Helper()
	eng := w.User(t, "eng", domain.RoleEngineer)
	proj := w.Project(t, "core")
	out := make([]racer, n)
	for i := range out {
		s, c := w.Session(t, eng, proj.ID)
		out[i] = racer{id: s.ID, caller: c}
	}
	return out
}

// race runs one claim request per session at the same moment.
func race(t *testing.T, w *testdb.World, rs []racer, pathsFor func(i int) []string) ([]claims.Result, []error) {
	t.Helper()
	ctx := testdb.Ctx(t)
	results := make([]claims.Result, len(rs))
	errs := make([]error, len(rs))
	gate := make(chan struct{})
	var wg sync.WaitGroup
	for i, r := range rs {
		wg.Go(func() {
			<-gate
			results[i], errs[i] = w.Claims.Request(ctx, r.caller.P.Actor(), r.id, pathsFor(i), claims.Options{})
		})
	}
	close(gate)
	wg.Wait()
	return results, errs
}

func activeHolders(t *testing.T, w *testdb.World, path string) []uuid.UUID {
	t.Helper()
	rows, err := w.Owner.Query(testdb.Ctx(t),
		`SELECT session_id FROM file_claims WHERE path = $1 AND released_at IS NULL`, path)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		out = append(out, id)
	}
	return out
}

func verifyChain(t *testing.T, w *testdb.World) {
	t.Helper()
	rep, err := audit.Verify(testdb.Ctx(t), w.App)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.OK() {
		t.Fatalf("audit chain broken at seq %d: %s", rep.BrokenSeq, rep.Reason)
	}
}

func TestTwentySessionsClaimOnePathExactlyOneWins(t *testing.T) {
	w := testdb.NewWorld(t)
	rs := startSessions(t, w, 20)

	for round := range 3 {
		path := fmt.Sprintf("src/round%d/main.go", round)
		results, errs := race(t, w, rs, func(int) []string { return []string{path} })

		var winner uuid.UUID
		winners := 0
		for i, err := range errs {
			if err != nil {
				t.Fatalf("round %d session %d: %v", round, i, err)
			}
			if len(results[i].Granted) == 1 {
				winners++
				winner = rs[i].id
			}
		}
		if winners != 1 {
			t.Fatalf("round %d: %d sessions won %s, want exactly 1", round, winners, path)
		}
		for i, res := range results {
			if rs[i].id == winner {
				continue
			}
			if len(res.Denied) != 1 || res.Denied[0].Holder.SessionID != winner {
				t.Fatalf("round %d session %d: denied = %+v, want one denial naming %s", round, i, res.Denied, winner)
			}
		}
		if got := activeHolders(t, w, path); len(got) != 1 || got[0] != winner {
			t.Fatalf("round %d: active holders of %s = %v, want [%s]", round, path, got, winner)
		}
	}

	// Each loss told both sides: the loser once, the winner once per loser.
	ctx := testdb.Ctx(t)
	var conflicts int
	if err := w.Owner.QueryRow(ctx, `SELECT count(*) FROM notices WHERE kind = 'claim_conflict'`).Scan(&conflicts); err != nil {
		t.Fatal(err)
	}
	if want := 3 * 19 * 2; conflicts != want {
		t.Errorf("claim_conflict notices = %d, want %d", conflicts, want)
	}
	verifyChain(t, w)
}

func TestOverlappingClaimsDoNotDeadlock(t *testing.T) {
	w := testdb.NewWorld(t)
	rs := startSessions(t, w, 20)
	paths := make([]string, 12)
	for i := range paths {
		paths[i] = fmt.Sprintf("pkg/file%02d.go", i)
	}
	// Every session asks for most of the same paths, each in its own order.
	_, errs := race(t, w, rs, func(i int) []string {
		mine := append([]string(nil), paths[i%3:]...)
		rand.Shuffle(len(mine), func(a, b int) { mine[a], mine[b] = mine[b], mine[a] })
		return mine
	})
	for i, err := range errs {
		if err != nil {
			t.Fatalf("session %d: %v", i, err)
		}
	}
	for _, p := range paths {
		if got := activeHolders(t, w, p); len(got) != 1 {
			t.Errorf("%s has %d active holders, want 1", p, len(got))
		}
	}
	verifyChain(t, w)
}

func TestPartialGrantNamesHolderAndNotifiesBoth(t *testing.T) {
	w := testdb.NewWorld(t)
	rs := startSessions(t, w, 2)
	a, b := rs[0], rs[1]
	ctx := testdb.Ctx(t)

	if _, err := w.Claims.Request(ctx, a.caller.P.Actor(), a.id, []string{"x.go", "y.go"}, claims.Options{}); err != nil {
		t.Fatal(err)
	}
	res, err := w.Claims.Request(ctx, b.caller.P.Actor(), b.id, []string{"./z.go", "y.go"}, claims.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Granted) != 1 || res.Granted[0].Path != "z.go" {
		t.Fatalf("granted = %+v, want z.go", res.Granted)
	}
	if len(res.Denied) != 1 || res.Denied[0].Path != "y.go" || res.Denied[0].Holder.SessionID != a.id ||
		res.Denied[0].Holder.UserHandle != "eng" || res.Denied[0].Holder.IntentSummary != "" {
		t.Fatalf("denied = %+v, want y.go held by session a of eng, with no intent", res.Denied)
	}
	// Asking again for the same path folds into the same notices.
	if _, err := w.Claims.Request(ctx, b.caller.P.Actor(), b.id, []string{"y.go"}, claims.Options{}); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		session uuid.UUID
		role    string
	}{{b.id, "requester"}, {a.id, "holder"}} {
		ns, err := w.Notices.List(ctx, tc.session, true)
		if err != nil {
			t.Fatal(err)
		}
		if len(ns) != 1 || ns[0].Kind != domain.NoticeClaimConflict || ns[0].Count != 2 {
			t.Fatalf("%s notices = %+v, want one claim_conflict seen twice", tc.role, ns)
		}
		var payload map[string]any
		if err := json.Unmarshal(ns[0].Payload, &payload); err != nil {
			t.Fatal(err)
		}
		if payload["role"] != tc.role {
			t.Errorf("notice role = %v, want %s", payload["role"], tc.role)
		}
	}

	released, err := w.Claims.Release(ctx, a.caller.P.Actor(), a.id, []string{"y.go"}, false)
	if err != nil || len(released) != 1 {
		t.Fatalf("release = %v, %v", released, err)
	}
	res, err = w.Claims.Request(ctx, b.caller.P.Actor(), b.id, []string{"y.go"}, claims.Options{})
	if err != nil || len(res.Granted) != 1 {
		t.Fatalf("after release: %+v, %v", res, err)
	}
	verifyChain(t, w)
}

// A hook that reports an edit after the fact makes the denial an unclaimed
// edit, which both sessions hear about ahead of a plain conflict.
func TestUnclaimedEditNotifiesBoth(t *testing.T) {
	w := testdb.NewWorld(t)
	ctx := testdb.Ctx(t)
	alice := w.User(t, "alice", domain.RoleEngineer)
	bob := w.User(t, "bob", domain.RoleEngineer)
	proj := w.Project(t, "core")
	reg, err := w.Intents.Register(ctx, alice.P, proj, intents.RegisterInput{
		Input: intents.Input{Prompt: "retry failed billing webhooks with backoff"}})
	if err != nil || reg.Session == nil {
		t.Fatalf("register = %+v, %v, want a session", reg, err)
	}
	a, aTok := reg.Session.ID, w.Caller(t, reg.Token)
	bs, bTok := w.Session(t, bob, proj.ID)
	b := bs.ID

	if _, err := w.Claims.Request(ctx, aTok.P.Actor(), a, []string{"pay.go"}, claims.Options{}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		res, err := w.Claims.Request(ctx, bTok.P.Actor(), b, []string{"pay.go"}, claims.Options{AlreadyEdited: true})
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Denied) != 1 || res.Denied[0].Holder.SessionID != a {
			t.Fatalf("denied = %+v, want pay.go held by a", res.Denied)
		}
		if got := res.Denied[0].Holder.IntentSummary; !strings.Contains(got, "billing webhooks") {
			t.Fatalf("holder intent_summary = %q, want the holder's task", got)
		}
	}

	for _, tc := range []struct {
		session      uuid.UUID
		role, other  string
		otherSession uuid.UUID
		digest       string
	}{
		{b, "editor", "holder", a, "- You edited pay.go, which @alice's session holds."},
		{a, "holder", "editor", b, "- @bob's session edited pay.go, which you hold, without a claim."},
	} {
		ns, err := w.Notices.List(ctx, tc.session, true)
		if err != nil {
			t.Fatal(err)
		}
		if len(ns) != 1 || ns[0].Kind != domain.NoticeUnclaimedEdit || ns[0].Count != 2 {
			t.Fatalf("%s notices = %+v, want one unclaimed_edit seen twice", tc.role, ns)
		}
		var payload map[string]any
		if err := json.Unmarshal(ns[0].Payload, &payload); err != nil {
			t.Fatal(err)
		}
		other, _ := payload[tc.other].(map[string]any)
		if payload["role"] != tc.role || other["session_id"] != tc.otherSession.String() {
			t.Errorf("%s payload = %s", tc.role, ns[0].Payload)
		}
		d, err := w.Notices.Digest(ctx, tc.session)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(d, tc.digest) || !strings.HasSuffix(d, "(x2)") {
			t.Errorf("%s digest = %q, want %q and a count of 2", tc.role, d, tc.digest)
		}
	}
	verifyChain(t, w)
}

// A session that was refused a path, or edited it while another held it,
// hears when the path is free, whether its holder releases it or lets it
// expire. A session that already ended does not.
func TestReleaseTellsTheSessionsThatWereRefused(t *testing.T) {
	w := testdb.NewWorld(t)
	rs := startSessions(t, w, 4)
	a, b, c, d := rs[0], rs[1], rs[2], rs[3]
	ctx := testdb.Ctx(t)
	request := func(r racer, edited bool, paths ...string) {
		t.Helper()
		if _, err := w.Claims.Request(ctx, r.caller.P.Actor(), r.id, paths, claims.Options{AlreadyEdited: edited}); err != nil {
			t.Fatal(err)
		}
	}
	released := func(r racer) []string {
		t.Helper()
		ns, err := w.Notices.List(ctx, r.id, true)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, n := range ns {
			if n.Kind != domain.NoticeClaimReleased {
				continue
			}
			var p struct {
				Paths []string `json:"paths"`
				From  struct {
					SessionID uuid.UUID `json:"session_id"`
				} `json:"from"`
			}
			if err := json.Unmarshal(n.Payload, &p); err != nil {
				t.Fatal(err)
			}
			if p.From.SessionID != a.id {
				t.Errorf("claim_released from %s, want %s", p.From.SessionID, a.id)
			}
			out = append(out, p.Paths...)
		}
		return out
	}
	unacked := func(r racer, kind domain.NoticeKind) int {
		t.Helper()
		ns, err := w.Notices.List(ctx, r.id, true)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, x := range ns {
			if x.Kind == kind {
				n++
			}
		}
		return n
	}

	request(a, false, "x.go", "y.go")
	request(b, false, "y.go")
	request(c, true, "x.go")
	request(d, false, "y.go")
	if _, err := w.Owner.Exec(ctx, `UPDATE sessions SET status = 'done', ended_at = now() WHERE id = $1`, d.id); err != nil {
		t.Fatal(err)
	}

	if _, err := w.Claims.Release(ctx, a.caller.P.Actor(), a.id, []string{"y.go"}, false); err != nil {
		t.Fatal(err)
	}
	if got := released(b); fmt.Sprint(got) != "[y.go]" {
		t.Errorf("b heard %v released, want [y.go]", got)
	}
	if got := unacked(b, domain.NoticeClaimConflict); got != 0 {
		t.Errorf("b still has %d unacked claim_conflict notices after y.go was released, want 0", got)
	}
	if got := unacked(c, domain.NoticeUnclaimedEdit); got != 1 {
		t.Errorf("c has %d unacked unclaimed_edit notices while x.go is still held, want 1", got)
	}
	if got := released(c); len(got) != 0 {
		t.Errorf("c heard %v released before x.go was, want nothing", got)
	}
	if got := released(d); len(got) != 0 {
		t.Errorf("ended session d heard %v released, want nothing", got)
	}
	digest, err := w.Notices.Digest(ctx, b.id)
	if err != nil {
		t.Fatal(err)
	}
	if want := "- @eng's session released y.go, which you were refused."; !strings.Contains(digest, want) {
		t.Errorf("b digest = %q, want %q", digest, want)
	}

	w.Clock.Advance(claims.DefaultTTL + time.Second)
	if _, err := w.Claims.ExpireDue(ctx); err != nil {
		t.Fatal(err)
	}
	if got := released(c); fmt.Sprint(got) != "[x.go]" {
		t.Errorf("c heard %v released after x.go expired, want [x.go]", got)
	}
	if got := unacked(c, domain.NoticeUnclaimedEdit); got != 0 {
		t.Errorf("c still has %d unacked unclaimed_edit notices after x.go expired, want 0", got)
	}
	verifyChain(t, w)
}

func TestClaimTTLExpiry(t *testing.T) {
	w := testdb.NewWorld(t)
	rs := startSessions(t, w, 2)
	a, b := rs[0], rs[1]
	ctx := testdb.Ctx(t)
	claim := func(r racer, path string) claims.Result {
		t.Helper()
		res, err := w.Claims.Request(ctx, r.caller.P.Actor(), r.id, []string{path}, claims.Options{})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	reason := func(path string, session uuid.UUID) string {
		t.Helper()
		var r *string
		if err := w.Owner.QueryRow(ctx, `SELECT release_reason FROM file_claims WHERE path = $1 AND session_id = $2`,
			path, session).Scan(&r); err != nil {
			t.Fatal(err)
		}
		if r == nil {
			return ""
		}
		return *r
	}

	t.Run("a later request takes an expired claim", func(t *testing.T) {
		claim(a, "a.go")
		w.Clock.Advance(claims.DefaultTTL - time.Minute)
		if res := claim(b, "a.go"); len(res.Denied) != 1 {
			t.Fatalf("before the TTL: %+v, want denied", res)
		}
		w.Clock.Advance(time.Minute)
		if res := claim(b, "a.go"); len(res.Granted) != 1 {
			t.Fatalf("at the TTL: %+v, want granted", res)
		}
		if got := reason("a.go", a.id); got != string(domain.ReleaseExpired) {
			t.Errorf("release_reason = %q, want expired", got)
		}
	})

	t.Run("the sweeper expires claims", func(t *testing.T) {
		claim(a, "b.go")
		w.Clock.Advance(claims.DefaultTTL + time.Second)
		n, err := w.Claims.ExpireDue(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if n < 1 {
			t.Fatalf("ExpireDue released %d claims, want at least 1", n)
		}
		if got := reason("b.go", a.id); got != string(domain.ReleaseExpired) {
			t.Errorf("release_reason = %q, want expired", got)
		}
		if got := activeHolders(t, w, "b.go"); len(got) != 0 {
			t.Errorf("b.go still held by %v", got)
		}
	})

	t.Run("a heartbeat renews claims", func(t *testing.T) {
		claim(a, "c.go")
		w.Clock.Advance(20 * time.Minute)
		if _, n, err := w.Sessions.Heartbeat(ctx, a.id, nil); err != nil || n < 1 {
			t.Fatalf("heartbeat extended %d claims, err %v", n, err)
		}
		w.Clock.Advance(20 * time.Minute)
		if res := claim(b, "c.go"); len(res.Denied) != 1 {
			t.Fatalf("40 minutes after the claim, 20 after a heartbeat: %+v, want denied", res)
		}
	})
	verifyChain(t, w)
}

func TestClaimQuotaPerSession(t *testing.T) {
	w := testdb.NewWorld(t)
	rs := startSessions(t, w, 3)
	ctx := testdb.Ctx(t)

	t.Run("at most 500 active claims", func(t *testing.T) {
		r := rs[0]
		many := make([]string, claims.MaxActivePerSession)
		for i := range many {
			many[i] = fmt.Sprintf("gen/f%03d.go", i)
		}
		res, err := w.Claims.Request(ctx, r.caller.P.Actor(), r.id, many, claims.Options{})
		if err != nil || len(res.Granted) != len(many) {
			t.Fatalf("500 paths: granted %d, err %v", len(res.Granted), err)
		}
		_, err = w.Claims.Request(ctx, r.caller.P.Actor(), r.id, []string{"one-more.go"}, claims.Options{})
		if ae, ok := apperr.As(err); !ok || ae.Code != "claim_quota_exceeded" || ae.Status != 429 {
			t.Fatalf("501st claim: err = %v, want claim_quota_exceeded (429)", err)
		}
		// Renewing a held path does not count against the quota.
		if _, err := w.Claims.Request(ctx, r.caller.P.Actor(), r.id, many[:1], claims.Options{}); err != nil {
			t.Fatalf("renewing a held path: %v", err)
		}
		if _, err := w.Claims.Release(ctx, r.caller.P.Actor(), r.id, many[:1], false); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Claims.Request(ctx, r.caller.P.Actor(), r.id, []string{"one-more.go"}, claims.Options{}); err != nil {
			t.Fatalf("after a release: %v", err)
		}
	})

	t.Run("at most 60 requests a minute", func(t *testing.T) {
		r := rs[1]
		for i := range 60 {
			if _, err := w.Claims.Request(ctx, r.caller.P.Actor(), r.id, []string{fmt.Sprintf("r/%d.go", i)}, claims.Options{}); err != nil {
				t.Fatalf("request %d: %v", i+1, err)
			}
		}
		_, err := w.Claims.Request(ctx, r.caller.P.Actor(), r.id, []string{"r/late.go"}, claims.Options{})
		if ae, ok := apperr.As(err); !ok || ae.Code != "claim_rate_limited" {
			t.Fatalf("61st request: err = %v, want claim_rate_limited", err)
		}
		w.Clock.Advance(time.Second)
		if _, err := w.Claims.Request(ctx, r.caller.P.Actor(), r.id, []string{"r/late.go"}, claims.Options{}); err != nil {
			t.Fatalf("a second later: %v", err)
		}
	})

	t.Run("renewing held paths is free", func(t *testing.T) {
		r := rs[2]
		request := func(paths ...string) error {
			_, err := w.Claims.Request(ctx, r.caller.P.Actor(), r.id, paths, claims.Options{})
			return err
		}
		if err := request("hot.go", "warm.go"); err != nil {
			t.Fatal(err)
		}
		for i := range 100 {
			if err := request("./hot.go", "warm.go"); err != nil {
				t.Fatalf("renewal %d: %v", i+1, err)
			}
		}
		// The first request spent one token, so 59 new paths fit.
		for i := range 59 {
			if err := request(fmt.Sprintf("n/%d.go", i)); err != nil {
				t.Fatalf("new path %d after the renewals: %v", i+1, err)
			}
		}
		for _, paths := range [][]string{{"n/late.go"}, {"hot.go", "n/late.go"}} {
			if ae, ok := apperr.As(request(paths...)); !ok || ae.Code != "claim_rate_limited" {
				t.Fatalf("request for %v with no tokens left: err = %v, want claim_rate_limited", paths, ae)
			}
		}
		if err := request("hot.go"); err != nil {
			t.Fatalf("renewal with no tokens left: %v", err)
		}
	})
}
