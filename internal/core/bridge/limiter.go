package bridge

import (
	"sync"
	"time"
)

type rateLimiter struct {
	window time.Duration
	limit  int
	mu     sync.Mutex
	events map[string][]time.Time
}

func newRateLimiter(limit int, window time.Duration) *rateLimiter {
	if limit <= 0 {
		limit = DefaultRateLimitFailures
	}
	if window <= 0 {
		window = DefaultRateLimitWindow
	}
	return &rateLimiter{window: window, limit: limit, events: make(map[string][]time.Time)}
}

func (l *rateLimiter) allow(key string, now time.Time) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	ev := l.pruneLocked(key, now)
	if len(ev) < l.limit {
		return true, 0
	}
	return false, max(time.Second, ev[0].Add(l.window).Sub(now))
}

func (l *rateLimiter) record(key string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events[key] = append(l.pruneLocked(key, now), now)
}

func (l *rateLimiter) pruneLocked(key string, now time.Time) []time.Time {
	ev, cut, keep := l.events[key], now.Add(-l.window), 0
	for keep < len(ev) && !ev[keep].After(cut) {
		keep++
	}
	if keep > 0 {
		ev = append([]time.Time(nil), ev[keep:]...)
		if len(ev) == 0 {
			delete(l.events, key)
		} else {
			l.events[key] = ev
		}
	}
	return ev
}
