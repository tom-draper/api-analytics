package routes

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestHealthProbeCachesWithinTTL(t *testing.T) {
	var calls atomic.Int32
	h := &healthProbe{
		ping:    func(context.Context) error { calls.Add(1); return nil },
		ttl:     time.Hour,
		timeout: time.Second,
	}
	for range 5 {
		if err := h.status(context.Background()); err != nil {
			t.Fatalf("status() = %v, want nil", err)
		}
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("ping called %d times, want 1", got)
	}
}

func TestHealthProbeIgnoresCallerCancellation(t *testing.T) {
	// A caller that disconnects mid-check must not cache a cancellation error
	// for the next caller: the ping runs on its own context.
	release := make(chan struct{})
	h := &healthProbe{
		ping: func(ctx context.Context) error {
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		},
		ttl:     time.Hour,
		timeout: time.Second,
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := h.status(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled caller got %v, want context.Canceled", err)
	}

	close(release)
	if err := h.status(context.Background()); err != nil {
		t.Errorf("next caller got %v, want nil", err)
	}
}

func TestHealthProbeSharesInflightPing(t *testing.T) {
	var calls atomic.Int32
	release := make(chan struct{})
	h := &healthProbe{
		ping: func(context.Context) error {
			calls.Add(1)
			<-release
			return nil
		},
		ttl:     time.Hour,
		timeout: time.Second,
	}

	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			if err := h.status(context.Background()); err != nil {
				t.Errorf("status() = %v, want nil", err)
			}
		})
	}
	// Let every caller reach the shared wait before the ping finishes.
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()

	if got := calls.Load(); got != 1 {
		t.Errorf("ping called %d times, want 1", got)
	}
}

func TestHealthProbeTimesOutHungPing(t *testing.T) {
	h := &healthProbe{
		ping: func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		},
		ttl:     time.Hour,
		timeout: 20 * time.Millisecond,
	}
	start := time.Now()
	err := h.status(context.Background())
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("status() = %v, want context.DeadlineExceeded", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("status() took %v, want it bounded by the ping timeout", elapsed)
	}
}

func TestHealthProbeRechecksAfterTTL(t *testing.T) {
	var calls atomic.Int32
	h := &healthProbe{
		ping: func(context.Context) error {
			if calls.Add(1) == 1 {
				return errors.New("down")
			}
			return nil
		},
		ttl:     10 * time.Millisecond,
		timeout: time.Second,
	}
	if err := h.status(context.Background()); err == nil {
		t.Fatal("first status() = nil, want error")
	}
	time.Sleep(20 * time.Millisecond)
	if err := h.status(context.Background()); err != nil {
		t.Errorf("status() after TTL = %v, want nil", err)
	}
}
