// SPDX-License-Identifier: Apache-2.0

//go:build integration

package claims_test

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/claims"
	"zentri.dev/zentri/server/internal/clock"
	"zentri.dev/zentri/server/internal/testdb"
)

// coordinator is one claim service with its own pool and clock, as one
// zentri-server process would have.
type coordinator struct {
	name  string
	svc   *claims.Service
	clock *clock.Fake
}

// anotherCoordinator starts another claim service on w's database, with a
// pool and a clock of its own, set to start.
func anotherCoordinator(t *testing.T, w *testdb.World, name string, start time.Time) coordinator {
	t.Helper()
	c := clock.NewFake(start)
	return coordinator{name: name, svc: claims.NewService(w.AppPool(t), c, w.Metrics), clock: c}
}

func limited(err error) bool {
	ae, ok := apperr.As(err)
	return ok && ae.Code == "claim_rate_limited"
}

// TestClaimRateLimitIsShared runs two coordinators, each with its own pool
// and clock, on one database. A session's 60 claim requests a minute are
// one budget across both.
func TestClaimRateLimitIsShared(t *testing.T) {
	w := testdb.NewWorld(t)
	ctx := testdb.Ctx(t)
	rs := startSessions(t, w, 4)
	a := coordinator{name: "A", svc: w.Claims, clock: w.Clock}
	b := anotherCoordinator(t, w, "B", w.Clock.Now())
	both := []coordinator{a, b}
	request := func(c coordinator, r racer, path string) error {
		_, err := c.svc.Request(ctx, r.caller.P.Actor(), r.id, []string{path}, claims.Options{})
		return err
	}
	advance := func(d time.Duration) {
		a.clock.Advance(d)
		b.clock.Advance(d)
	}

	t.Run("60 requests across two coordinators, then both refuse", func(t *testing.T) {
		r := rs[0]
		for i := range 60 {
			c := both[i%2]
			if err := request(c, r, fmt.Sprintf("shared/%d.go", i)); err != nil {
				t.Fatalf("request %d on %s: %v", i+1, c.name, err)
			}
		}
		for _, c := range both {
			if err := request(c, r, "shared/late.go"); !limited(err) {
				t.Fatalf("61st request on %s: err = %v, want claim_rate_limited", c.name, err)
			}
		}
		// A second refills one token, which either coordinator may spend.
		advance(time.Second)
		if err := request(b, r, "shared/late.go"); err != nil {
			t.Fatalf("a second later on B: %v", err)
		}
		if err := request(a, r, "shared/later.go"); !limited(err) {
			t.Fatalf("A after B spent the refill: err = %v, want claim_rate_limited", err)
		}
	})

	t.Run("a restarted coordinator keeps the count", func(t *testing.T) {
		r := rs[1]
		for i := range 60 {
			if err := request(a, r, fmt.Sprintf("restart/%d.go", i)); err != nil {
				t.Fatalf("request %d: %v", i+1, err)
			}
		}
		restarted := coordinator{name: "A restarted", svc: claims.NewService(w.App, a.clock, w.Metrics), clock: a.clock}
		if err := request(restarted, r, "restart/late.go"); !limited(err) {
			t.Fatalf("after a restart: err = %v, want claim_rate_limited", err)
		}
	})

	t.Run("a lagging clock refills nothing", func(t *testing.T) {
		r := rs[2]
		lag := anotherCoordinator(t, w, "C", a.clock.Now().Add(-10*time.Second))
		for i := range 59 {
			if err := request(a, r, fmt.Sprintf("skew/%d.go", i)); err != nil {
				t.Fatalf("request %d: %v", i+1, err)
			}
		}
		// C's clock reads 10 s before the bucket's last charge. It may spend
		// the token left, but that charge must not move the bucket's time
		// back, or A would see 10 s of refill that never passed.
		if err := request(lag, r, "skew/59.go"); err != nil {
			t.Fatalf("the 60th request, 10 s behind: %v", err)
		}
		for _, c := range []coordinator{lag, a} {
			if err := request(c, r, "skew/late.go"); !limited(err) {
				t.Fatalf("61st request on %s: err = %v, want claim_rate_limited", c.name, err)
			}
		}
		// Level with the last charge, no time has passed. A second after it,
		// one token has.
		lag.clock.Advance(10 * time.Second)
		if err := request(lag, r, "skew/late.go"); !limited(err) {
			t.Fatalf("level with the last charge: err = %v, want claim_rate_limited", err)
		}
		lag.clock.Advance(time.Second)
		if err := request(lag, r, "skew/late.go"); err != nil {
			t.Fatalf("a second past the last charge: %v", err)
		}
	})

	t.Run("concurrent requests on two coordinators grant exactly 60", func(t *testing.T) {
		r := rs[3]
		const n = 100
		errs := make([]error, n)
		gate := make(chan struct{})
		var wg sync.WaitGroup
		for i := range n {
			wg.Go(func() {
				<-gate
				errs[i] = request(both[i%2], r, fmt.Sprintf("burst/%d.go", i))
			})
		}
		close(gate)
		wg.Wait()
		granted, refused := 0, 0
		for i, err := range errs {
			switch {
			case err == nil:
				granted++
			case limited(err):
				refused++
			default:
				t.Errorf("request %d: unexpected error %v", i, err)
			}
		}
		if granted != 60 || refused != n-60 {
			t.Fatalf("granted %d and refused %d of %d, want 60 and %d", granted, refused, n, n-60)
		}
		var held int
		if err := w.Owner.QueryRow(ctx, `SELECT count(*) FROM file_claims WHERE session_id = $1 AND released_at IS NULL`,
			r.id).Scan(&held); err != nil || held != 60 {
			t.Fatalf("claims held = %d, %v, want 60", held, err)
		}
	})
}

// TestClaimRateBucketsArePruned shows the sweep deletes buckets idle for an
// hour by the database clock and keeps younger ones, that a pruned session
// gets a full bucket as it would have after an hour anyway, and that the
// coordinator's role can delete buckets only through the prune.
func TestClaimRateBucketsArePruned(t *testing.T) {
	w := testdb.NewWorld(t)
	ctx := testdb.Ctx(t)
	rs := startSessions(t, w, 2)
	idle, recent := rs[0], rs[1]
	spend := func(r racer, prefix string) {
		t.Helper()
		for i := range 60 {
			if _, err := w.Claims.Request(ctx, r.caller.P.Actor(), r.id, []string{fmt.Sprintf("%s/%d.go", prefix, i)}, claims.Options{}); err != nil {
				t.Fatalf("%s request %d: %v", prefix, i+1, err)
			}
		}
	}
	spend(idle, "idle")
	spend(recent, "recent")
	// The fake clock is not the database's, so place both buckets relative
	// to the database's now(), which the prune reads.
	for _, b := range []struct {
		r   racer
		age string
	}{{idle, "61 minutes"}, {recent, "59 minutes"}} {
		if _, err := w.Owner.Exec(ctx, `UPDATE claim_rate_buckets SET updated_at = now() - $2::interval WHERE session_id = $1`,
			b.r.id, b.age); err != nil {
			t.Fatal(err)
		}
	}

	res, err := w.Sessions.SweepOnce(ctx)
	if err != nil || res.PrunedBuckets != 1 {
		t.Fatalf("sweep = %+v, %v, want one bucket pruned", res, err)
	}
	var left []string
	rows, err := w.Owner.Query(ctx, `SELECT session_id::text FROM claim_rate_buckets`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		left = append(left, id)
	}
	if rows.Err() != nil || len(left) != 1 || left[0] != recent.id.String() {
		t.Fatalf("buckets after the prune = %v, %v, want only %s", left, rows.Err(), recent.id)
	}
	if n, err := w.Claims.PruneRateBuckets(ctx); err != nil || n != 0 {
		t.Fatalf("second prune = %d, %v, want 0", n, err)
	}

	// An hour later the idle session's bucket would be full, and with no row
	// it is: 60 requests, then a refusal.
	w.Clock.Advance(61 * time.Minute)
	spend(idle, "idle-again")
	if _, err := w.Claims.Request(ctx, idle.caller.P.Actor(), idle.id, []string{"idle-again/late.go"}, claims.Options{}); !limited(err) {
		t.Fatalf("61st request after the prune: err = %v, want claim_rate_limited", err)
	}

	_, err = w.App.Exec(ctx, `DELETE FROM claim_rate_buckets`)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
		t.Fatalf("zentri_app DELETE: err = %v, want permission denied", err)
	}
	var publicRuns, appRuns, definer bool
	var owner string
	var config []string
	if err := w.Owner.QueryRow(ctx, `
		SELECT has_function_privilege('public', 'prune_claim_rate_buckets()', 'EXECUTE'),
		       has_function_privilege('zentri_app', 'prune_claim_rate_buckets()', 'EXECUTE'),
		       p.prosecdef, pg_get_userbyid(p.proowner), p.proconfig
		FROM pg_proc p WHERE p.proname = 'prune_claim_rate_buckets'`).Scan(
		&publicRuns, &appRuns, &definer, &owner, &config); err != nil {
		t.Fatal(err)
	}
	if publicRuns || !appRuns {
		t.Errorf("PUBLIC runs the prune %v, zentri_app %v; want false, true", publicRuns, appRuns)
	}
	if !definer || owner != "zentri_retention" || len(config) != 1 || config[0] != "search_path=pg_catalog, pg_temp" {
		t.Errorf("prune is definer %v, owned by %q, config %q", definer, owner, config)
	}
}
