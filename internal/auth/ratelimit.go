package auth

import (
	"sync"
	"time"
)

// rateLimiter implements a thread-safe per-key sliding-window rate limiter.
type rateLimiter struct {
	mu      sync.Mutex
	limit   int
	window  time.Duration
	entries map[string][]time.Time
	now     func() time.Time
}

func newRateLimiter(limit int, window time.Duration) *rateLimiter {
	return &rateLimiter{
		limit:   limit,
		window:  window,
		entries: make(map[string][]time.Time),
		now:     func() time.Time { return time.Now().UTC() },
	}
}

// Allow checks whether key can perform an action at the current time.
// When denied, it returns false and the duration until the oldest attempt expires.
func (rl *rateLimiter) Allow(key string) (bool, time.Duration) {
	now := rl.now()
	cutoff := now.Add(-rl.window)

	rl.mu.Lock()
	defer rl.mu.Unlock()

	if len(rl.entries) > 256 {
		for k, times := range rl.entries {
			if len(times) == 0 || !times[len(times)-1].After(cutoff) {
				delete(rl.entries, k)
			}
		}
	}

	attempts := rl.entries[key]
	pruned := attempts[:0]
	for _, t := range attempts {
		if t.After(cutoff) {
			pruned = append(pruned, t)
		}
	}

	if len(pruned) >= rl.limit {
		rl.entries[key] = pruned
		retryAfter := pruned[0].Add(rl.window).Sub(now)
		if retryAfter < time.Second {
			retryAfter = time.Second
		}
		return false, retryAfter
	}

	pruned = append(pruned, now)
	rl.entries[key] = pruned
	return true, 0
}
