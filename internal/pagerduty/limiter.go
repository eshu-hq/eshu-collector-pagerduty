// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pagerduty

import (
	"context"
	"sync"
	"time"
)

// requestLimiter is a mutex-guarded token bucket pacing outbound provider
// calls. now is a test hook; nil selects time.Now.
type requestLimiter struct {
	mu     sync.Mutex
	tokens float64
	last   time.Time
	rate   float64
	burst  float64
	now    func() time.Time
}

func newRequestLimiter(rate, burst float64) *requestLimiter {
	return &requestLimiter{tokens: burst, rate: rate, burst: burst}
}

func (l *requestLimiter) clock() time.Time {
	if l.now != nil {
		return l.now()
	}
	return time.Now()
}

// take blocks until one token is available or ctx ends. A nil limiter (unit
// tests) returns immediately.
func (l *requestLimiter) take(ctx context.Context) error {
	if l == nil {
		return nil
	}
	for {
		l.mu.Lock()
		now := l.clock()
		if l.last.IsZero() {
			l.last = now
		}
		if elapsed := now.Sub(l.last).Seconds(); elapsed > 0 {
			l.tokens += elapsed * l.rate
			if l.tokens > l.burst {
				l.tokens = l.burst
			}
			l.last = now
		}
		if l.tokens >= 1 {
			l.tokens--
			l.mu.Unlock()
			return nil
		}
		wait := time.Duration((1 - l.tokens) / l.rate * float64(time.Second))
		l.mu.Unlock()
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}
