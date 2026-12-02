package translate

import (
	"context"
	"sync"
	"time"
)

// RateLimiter is a token bucket shared by every request of a job. Zero RPM means unlimited.
type RateLimiter struct {
	once sync.Once
	ch   chan struct{}
	stop chan struct{}
}

// NewRateLimiter starts a refill goroutine when rpm > 0; call Stop when the job ends.
func NewRateLimiter(rpm int) *RateLimiter {
	if rpm <= 0 {
		return &RateLimiter{}
	}
	rl := &RateLimiter{ch: make(chan struct{}, rpm), stop: make(chan struct{})}
	// Pre-fill ~10% of capacity (2..30) so jobs don't stall at startup.
	prefill := min(max(rpm/10, 2), 30)
	for i := 0; i < prefill && i < rpm; i++ {
		rl.ch <- struct{}{}
	}
	go func() {
		t := time.NewTicker(time.Minute / time.Duration(rpm))
		defer t.Stop()
		for {
			select {
			case <-t.C:
				select {
				case rl.ch <- struct{}{}:
				default:
				}
			case <-rl.stop:
				return
			}
		}
	}()
	return rl
}

// Acquire blocks until a token is available or ctx is done.
func (rl *RateLimiter) Acquire(ctx context.Context) error {
	if rl == nil || rl.ch == nil {
		return nil
	}
	select {
	case <-rl.ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Stop ends the refill goroutine. Safe to call more than once and on an unlimited limiter.
func (rl *RateLimiter) Stop() {
	if rl != nil && rl.stop != nil {
		rl.once.Do(func() { close(rl.stop) })
	}
}
