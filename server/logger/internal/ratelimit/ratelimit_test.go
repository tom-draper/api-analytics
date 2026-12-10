package ratelimit

import (
	"fmt"
	"sync/atomic"
	"testing"
	"time"
)

func TestRateLimit(t *testing.T) {
	// Create a rate limiter with 10 accesses per minute
	ratelimiter := NewRateLimiter(10)

	expecteds := []bool{false, false, false, false, false, false, false, false, false, false, true, true, true, true, true}

	for i, expected := range expecteds {
		got := ratelimiter.RateLimited("test1")
		if got != expected {
			t.Errorf("%d: got %t, expected %t", i, got, expected)
		}
	}

	for i, expected := range expecteds {
		got := ratelimiter.RateLimited("test2")
		if got != expected {
			t.Errorf("%d: got %t, expected %t", i, got, expected)
		}
	}

	for i, expected := range expecteds {
		got := ratelimiter.RateLimited("test3")
		if got != expected {
			t.Errorf("%d: got %t, expected %t", i, got, expected)
		}
	}
}

func TestSweepKeepsActiveBuckets(t *testing.T) {
	r := &RateLimiter{keys: make(map[string]*tokenBucket), rate: 1, max: 1}
	now := time.Now().UnixNano()

	r.RateLimited("active")
	r.keys["idle"] = &tokenBucket{lastAccess: now - int64(2*refillPeriod)}

	r.sweepLocked(now)

	if _, ok := r.keys["idle"]; ok {
		t.Error("idle bucket survived the sweep")
	}
	if _, ok := r.keys["active"]; !ok {
		t.Error("active bucket was swept, which would reset its quota")
	}
}

func TestSweepTriggeredAtThreshold(t *testing.T) {
	r := &RateLimiter{keys: make(map[string]*tokenBucket), rate: 1, max: 1}
	stale := time.Now().Add(-2 * refillPeriod).UnixNano()
	for i := range sweepThreshold {
		b := &tokenBucket{}
		atomic.StoreInt64(&b.lastAccess, stale)
		r.keys[fmt.Sprint(i)] = b
	}

	r.RateLimited("new")

	if got := len(r.keys); got != 1 {
		t.Errorf("len(keys) = %d after inserting past the threshold, want 1", got)
	}
}
