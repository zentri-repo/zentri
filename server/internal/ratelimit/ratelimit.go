// SPDX-License-Identifier: Apache-2.0

// Package ratelimit keeps one in-memory token bucket per key (threat T16).
// A self-hosted install runs one coordinator, so in-memory limits are enough
// for v0.1 (ADR-0003). The claim request limit is the exception: package
// claims counts it in Postgres (migration 00014), so every coordinator on
// one database shares it. Buckets read time from the injected clock, so
// tests drive them without sleeping.
package ratelimit

import (
	"sync"
	"time"

	"golang.org/x/time/rate"

	"zentri.dev/zentri/server/internal/clock"
)

// Limit is a sustained rate and a burst.
type Limit struct {
	PerSecond float64
	Burst     int
}

// Defaults from ADR-0003 and ADR-0005.
var (
	// SessionToken limits each session token.
	SessionToken = Limit{PerSecond: 20, Burst: 60}
	// UserToken limits each user, admin, or integration token.
	UserToken = Limit{PerSecond: 10, Burst: 30}
	// SlackUser limits each Slack user the bot acts for, keyed by the
	// verified <team_id>:<user_id> of the Zentri-Slack-User header. It sits
	// inside the bot token's own bucket, so one busy Slack user cannot spend
	// every other's share of it, and it slows link-code guesses made as one
	// Slack user (ADR-0010).
	SlackUser = Limit{PerSecond: 1, Burst: 10}
	// Anonymous limits unauthenticated calls and failed logins per client IP.
	Anonymous = Limit{PerSecond: 5, Burst: 20}
	// JoinStart limits the join requests one client IP makes: 10 a minute
	// (ADR-0028).
	JoinStart = Limit{PerSecond: 10.0 / 60, Burst: 10}
	// JoinCodeSession and JoinCodeIP limit the user codes one browser
	// session and one client IP try, right or wrong (ADR-0028).
	JoinCodeSession = Limit{PerSecond: 10.0 / 60, Burst: 10}
	JoinCodeIP      = Limit{PerSecond: 1, Burst: 30}
	// ClaimRequests limits claim requests per session: 60 a minute. Package
	// claims enforces it with a bucket in Postgres, not a Limiter, so the
	// count is shared across coordinators and survives a restart.
	ClaimRequests = Limit{PerSecond: 1, Burst: 60}
	// Notes limits the notes one session posts: 10 a minute (ADR-0007).
	Notes = Limit{PerSecond: 10.0 / 60, Burst: 10}
	// Plans limits the plans one session submits: 30 a minute.
	Plans = Limit{PerSecond: 30.0 / 60, Burst: 30}
	// Snapshots limits the snapshots one session sends: 30 a minute. A
	// snapshot rides on each commit, so an agent that commits once a minute
	// uses a thirtieth of it.
	Snapshots = Limit{PerSecond: 30.0 / 60, Burst: 30}
)

// idleAfter is how long an unused bucket lives before it is dropped. A full
// bucket and a missing bucket behave the same, so dropping is safe once the
// bucket has had time to refill.
const idleAfter = 10 * time.Minute

// Keyed holds one bucket per key.
type Keyed struct {
	limit Limit
	clock clock.Clock

	mu        sync.Mutex
	buckets   map[string]*bucket
	lastSweep time.Time
}

type bucket struct {
	lim  *rate.Limiter
	seen time.Time
}

// New returns a limiter that gives each key its own bucket.
func New(limit Limit, c clock.Clock) *Keyed {
	return &Keyed{limit: limit, clock: c, buckets: map[string]*bucket{}}
}

// Allow takes one token from key's bucket. When the bucket is empty it
// returns false and how long until a token is available.
func (k *Keyed) Allow(key string) (bool, time.Duration) {
	now := k.clock.Now()
	k.mu.Lock()
	defer k.mu.Unlock()
	k.sweep(now)
	b, ok := k.buckets[key]
	if !ok {
		b = &bucket{lim: rate.NewLimiter(rate.Limit(k.limit.PerSecond), k.limit.Burst)}
		k.buckets[key] = b
	}
	b.seen = now
	r := b.lim.ReserveN(now, 1)
	if !r.OK() {
		return false, time.Second
	}
	if d := r.DelayFrom(now); d > 0 {
		r.CancelAt(now)
		return false, d
	}
	return true, 0
}

func (k *Keyed) sweep(now time.Time) {
	if now.Sub(k.lastSweep) < idleAfter {
		return
	}
	k.lastSweep = now
	for key, b := range k.buckets {
		if now.Sub(b.seen) > idleAfter {
			delete(k.buckets, key)
		}
	}
}

// Len reports how many buckets are live. Tests use it.
func (k *Keyed) Len() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return len(k.buckets)
}
