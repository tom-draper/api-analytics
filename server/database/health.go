package database

import (
	"context"
	"sync"
	"time"
)

// HealthProbe caches the result of a database ping for ttl. Concurrent callers
// that find the cache stale share one in-flight ping instead of queueing on a
// lock held for the duration of the ping. The ping runs on its own context, not
// the caller's, so a client disconnecting mid-check can't cache a spurious
// "context canceled" failure for everyone else.
type HealthProbe struct {
	ping    func(context.Context) error
	ttl     time.Duration
	timeout time.Duration

	mu        sync.Mutex
	lastCheck time.Time
	lastErr   error
	checked   bool
	inflight  chan struct{}
}

// NewHealthProbe returns a probe that calls ping at most once per ttl, bounding
// each ping by timeout so a hung connection reports unhealthy rather than
// blocking callers indefinitely.
func NewHealthProbe(ping func(context.Context) error, ttl, timeout time.Duration) *HealthProbe {
	return &HealthProbe{ping: ping, ttl: ttl, timeout: timeout}
}

// Status returns the cached ping result, refreshing it when stale. It returns
// ctx.Err() if ctx ends before a refresh completes.
func (h *HealthProbe) Status(ctx context.Context) error {
	h.mu.Lock()
	if h.checked && time.Since(h.lastCheck) <= h.ttl {
		err := h.lastErr
		h.mu.Unlock()
		return err
	}
	if h.inflight == nil {
		h.inflight = make(chan struct{})
		go h.refresh(h.inflight)
	}
	done := h.inflight
	h.mu.Unlock()

	select {
	case <-done:
	case <-ctx.Done():
		return ctx.Err()
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	return h.lastErr
}

func (h *HealthProbe) refresh(done chan struct{}) {
	ctx, cancel := context.WithTimeout(context.Background(), h.timeout)
	defer cancel()
	err := h.ping(ctx)

	h.mu.Lock()
	h.lastErr = err
	h.lastCheck = time.Now()
	h.checked = true
	h.inflight = nil
	h.mu.Unlock()
	close(done)
}
