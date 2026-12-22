package server

import (
	"sync"
	"time"
)

const (
	// maxFailedLogins is how many failed logins one key (an IP address or an
	// email) may have within loginWindow before further attempts are refused.
	maxFailedLogins = 10
	loginWindow     = 15 * time.Minute

	// limiterPruneSize is the number of tracked keys above which expired
	// entries are swept, so the map can't grow without bound.
	limiterPruneSize = 10_000
)

// failureLimiter counts failures per key in fixed windows and refuses a key
// once it reaches its limit, until its window ends.
//
// State is in memory, so it assumes a single API instance (as the checker
// does) and resets on restart. Running several instances would need a shared
// store such as Postgres or Redis.
type failureLimiter struct {
	limit  int
	window time.Duration
	now    func() time.Time // replaceable in tests

	mu      sync.Mutex
	entries map[string]*limiterEntry
}

type limiterEntry struct {
	failures    int
	windowStart time.Time
}

func newFailureLimiter(limit int, window time.Duration) *failureLimiter {
	return &failureLimiter{
		limit:   limit,
		window:  window,
		now:     time.Now,
		entries: map[string]*limiterEntry{},
	}
}

// retryAfter returns how long key must wait before trying again, or 0 if it
// may try now.
func (l *failureLimiter) retryAfter(key string) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()

	e, ok := l.entries[key]
	if !ok {
		return 0
	}
	elapsed := l.now().Sub(e.windowStart)
	if elapsed >= l.window {
		delete(l.entries, key)
		return 0
	}
	if e.failures < l.limit {
		return 0
	}
	return l.window - elapsed
}

// recordFailure counts one failure against key.
func (l *failureLimiter) recordFailure(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	e, ok := l.entries[key]
	if !ok || now.Sub(e.windowStart) >= l.window {
		if len(l.entries) >= limiterPruneSize {
			l.pruneLocked(now)
		}
		l.entries[key] = &limiterEntry{failures: 1, windowStart: now}
		return
	}
	e.failures++
}

// reset forgets key's failures, after a successful login.
func (l *failureLimiter) reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.entries, key)
}

// pruneLocked deletes entries whose window has ended. l.mu must be held.
func (l *failureLimiter) pruneLocked(now time.Time) {
	for key, e := range l.entries {
		if now.Sub(e.windowStart) >= l.window {
			delete(l.entries, key)
		}
	}
}
