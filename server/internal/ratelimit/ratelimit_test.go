// SPDX-License-Identifier: Apache-2.0

package ratelimit

import (
	"testing"
	"time"

	"zentri.dev/zentri/server/internal/clock"
)

// Threat T16: each token has its own bucket. One noisy token cannot spend
// another's budget, and a drained bucket refills at the sustained rate.
func TestRateLimitPerToken(t *testing.T) {
	c := clock.NewFake(time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC))
	l := New(SessionToken, c)

	for i := 0; i < SessionToken.Burst; i++ {
		if ok, _ := l.Allow("token-a"); !ok {
			t.Fatalf("request %d inside the burst was refused", i+1)
		}
	}
	ok, wait := l.Allow("token-a")
	if ok || wait <= 0 {
		t.Fatalf("request past the burst: ok=%v wait=%v", ok, wait)
	}
	if ok, _ := l.Allow("token-b"); !ok {
		t.Fatal("a second token was limited by the first token's traffic")
	}

	c.Advance(time.Second)
	allowed := 0
	for i := 0; i < 100; i++ {
		if ok, _ := l.Allow("token-a"); ok {
			allowed++
		}
	}
	if allowed != int(SessionToken.PerSecond) {
		t.Fatalf("after one second the bucket refilled %d tokens, want %v", allowed, SessionToken.PerSecond)
	}
}

func TestIdleBucketsAreDropped(t *testing.T) {
	c := clock.NewFake(time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC))
	l := New(UserToken, c)
	l.Allow("old")
	c.Advance(2 * idleAfter)
	l.Allow("new")
	if n := l.Len(); n != 1 {
		t.Fatalf("live buckets = %d, want 1", n)
	}
}
