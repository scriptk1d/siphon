// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package core

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

// RateLimiter implements a thread-safe token bucket bandwidth controller with a lock-free
// zero-allocation fast path whenever throttling is disabled (limitBPS <= 0).
type RateLimiter struct {
	limitBPS atomic.Int64
	mu       sync.Mutex
	tokens   float64
	lastTick time.Time
}

// NewRateLimiter constructs a bandwidth limiter with initialBPS (0 = unlimited).
func NewRateLimiter(initialBPS int64) *RateLimiter {
	rl := &RateLimiter{lastTick: time.Now()}
	rl.SetLimitBPS(initialBPS)
	return rl
}

// SetLimitBPS updates the maximum allowed throughput in bytes per second.
func (r *RateLimiter) SetLimitBPS(bps int64) {
	if bps < 0 {
		bps = 0
	}
	r.limitBPS.Store(bps)
	if bps > 0 {
		r.mu.Lock()
		r.tokens = float64(bps)
		r.lastTick = time.Now()
		r.mu.Unlock()
	}
}

// LimitBPS returns the active bytes-per-second ceiling (0 = unlimited).
func (r *RateLimiter) LimitBPS() int64 {
	return r.limitBPS.Load()
}

// WaitN blocks until n bytes are permitted by the token bucket or ctx is canceled.
func (r *RateLimiter) WaitN(ctx context.Context, n int) error {
	if n <= 0 || r.limitBPS.Load() <= 0 {
		return nil
	}
	want := float64(n)
	for {
		bps := r.limitBPS.Load()
		if bps <= 0 {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}

		r.mu.Lock()
		now := time.Now()
		elapsed := now.Sub(r.lastTick).Seconds()
		r.lastTick = now
		maxBurst := float64(bps)
		if maxBurst < want {
			maxBurst = want
		}
		r.tokens += elapsed * float64(bps)
		if r.tokens > maxBurst {
			r.tokens = maxBurst
		}
		if r.tokens >= want {
			r.tokens -= want
			r.mu.Unlock()
			return nil
		}
		deficit := want - r.tokens
		waitDur := time.Duration(deficit / float64(bps) * float64(time.Second))
		r.mu.Unlock()

		if waitDur < 2*time.Millisecond {
			waitDur = 2 * time.Millisecond
		}
		timer := time.NewTimer(waitDur)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}
