package ratelimit

import (
	"sync"
	"sync/atomic"
	"time"
)

const (
	// A bucket refills completely within refillPeriod (burst is one minute's
	// quota), and a full bucket behaves exactly like a new one. So any bucket
	// idle for longer than this can be dropped without changing a decision.
	refillPeriod    = time.Minute
	cleanupInterval = time.Minute
	// sweepThreshold triggers an extra sweep between cleanups when many new keys
	// arrive at once, so the map cannot grow freely for a whole interval.
	sweepThreshold = 10000
	minSweepGap    = time.Second
)

// RateLimiter enforces a per-key token bucket rate limit.
type RateLimiter struct {
	mu   sync.RWMutex
	keys map[string]*tokenBucket
	rate float64 // tokens per nanosecond
	max  float64 // maximum token accumulation (burst = full per-minute quota)

	lastSweep int64 // unix nanoseconds; guarded by mu
}

type tokenBucket struct {
	mu         sync.Mutex
	tokens     float64
	lastRefill int64 // unix nanoseconds
	lastAccess int64 // unix nanoseconds; accessed atomically for cleanup reads
}

// NewRateLimiter creates a rate limiter allowing requestsPerMinute calls per key.
func NewRateLimiter(requestsPerMinute int) *RateLimiter {
	rl := &RateLimiter{
		keys: make(map[string]*tokenBucket),
		rate: float64(requestsPerMinute) / float64(time.Minute),
		max:  float64(requestsPerMinute),
	}
	go rl.cleanup()
	return rl
}

// RateLimited returns true if the key has exceeded its rate limit.
func (r *RateLimiter) RateLimited(key string) bool {
	r.mu.RLock()
	bucket, exists := r.keys[key]
	r.mu.RUnlock()

	if !exists {
		r.mu.Lock()
		bucket, exists = r.keys[key]
		if !exists {
			now := time.Now().UnixNano()
			bucket = &tokenBucket{
				tokens:     r.max,
				lastRefill: now,
				lastAccess: now,
			}
			if len(r.keys) >= sweepThreshold && now-r.lastSweep >= int64(minSweepGap) {
				r.sweepLocked(now)
			}
			r.keys[key] = bucket
		}
		r.mu.Unlock()
	}

	return bucket.consume(r.rate, r.max)
}

func (b *tokenBucket) consume(rate, max float64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()

	now := time.Now().UnixNano()
	elapsed := float64(now - b.lastRefill)
	b.tokens = min(b.tokens+elapsed*rate, max)
	b.lastRefill = now
	atomic.StoreInt64(&b.lastAccess, now)

	if b.tokens < 1 {
		return true
	}
	b.tokens--
	return false
}

func (r *RateLimiter) cleanup() {
	ticker := time.NewTicker(cleanupInterval)
	defer ticker.Stop()

	for range ticker.C {
		r.mu.Lock()
		r.sweepLocked(time.Now().UnixNano())
		r.mu.Unlock()
	}
}

// sweepLocked drops every bucket that has been idle long enough to have fully
// refilled. Only such buckets are removed, never active ones, so eviction can't
// hand a throttled key a fresh quota. Callers must hold r.mu for writing.
func (r *RateLimiter) sweepLocked(now int64) {
	cutoff := now - int64(refillPeriod)
	for key, bucket := range r.keys {
		if atomic.LoadInt64(&bucket.lastAccess) < cutoff {
			delete(r.keys, key)
		}
	}
	r.lastSweep = now
}
