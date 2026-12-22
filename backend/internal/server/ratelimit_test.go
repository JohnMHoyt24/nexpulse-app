package server

import (
	"fmt"
	"testing"
	"time"
)

// newTestLimiter returns a limiter whose clock the test moves by hand.
func newTestLimiter(limit int, window time.Duration) (*failureLimiter, *time.Time) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	l := newFailureLimiter(limit, window)
	l.now = func() time.Time { return now }
	return l, &now
}

func TestFailureLimiter(t *testing.T) {
	const limit = 3
	const window = 10 * time.Minute

	tests := []struct {
		name      string
		failures  int
		advance   time.Duration
		reset     bool
		wantRetry time.Duration
	}{
		{"no failures", 0, 0, false, 0},
		{"below the limit", limit - 1, 0, false, 0},
		{"at the limit", limit, 0, false, window},
		{"at the limit, partway through the window", limit, 4 * time.Minute, false, 6 * time.Minute},
		{"window ended", limit, window, false, 0},
		{"reset after success", limit, 0, true, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			l, now := newTestLimiter(limit, window)
			for range tt.failures {
				l.recordFailure("key")
			}
			if tt.reset {
				l.reset("key")
			}
			*now = now.Add(tt.advance)

			if got := l.retryAfter("key"); got != tt.wantRetry {
				t.Errorf("retryAfter = %v, want %v", got, tt.wantRetry)
			}
		})
	}
}

func TestFailureLimiterKeysAreIndependent(t *testing.T) {
	l, _ := newTestLimiter(1, time.Minute)
	l.recordFailure("a")

	if l.retryAfter("a") == 0 {
		t.Error("key a should be limited")
	}
	if l.retryAfter("b") != 0 {
		t.Error("key b should not be limited by key a's failures")
	}
}

func TestFailureLimiterStartsNewWindow(t *testing.T) {
	l, now := newTestLimiter(2, time.Minute)
	l.recordFailure("key")
	*now = now.Add(time.Minute)
	l.recordFailure("key") // first failure of a new window, not the second of the old

	if got := l.retryAfter("key"); got != 0 {
		t.Errorf("retryAfter = %v, want 0", got)
	}
}

func TestFailureLimiterPrunesExpiredEntries(t *testing.T) {
	l, now := newTestLimiter(1, time.Minute)
	for i := range limiterPruneSize {
		l.recordFailure(fmt.Sprint(i))
	}
	*now = now.Add(time.Minute)
	l.recordFailure("new")

	if got := len(l.entries); got != 1 {
		t.Errorf("entries = %d after pruning, want 1", got)
	}
}
