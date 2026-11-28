package bridge

import (
	"sync"
	"time"
)

// rateLimiter 按来源键统计窗口内的失败尝试（无效令牌 / 配对请求）。
// 携带有效令牌的请求在调用方直接放行，不经过这里。
type rateLimiter struct {
	window time.Duration
	limit  int

	mu     sync.Mutex
	events map[string][]time.Time
}

// newRateLimiter 构造一个失败尝试限流器。
func newRateLimiter(limit int, window time.Duration) *rateLimiter {
	if limit <= 0 {
		limit = DefaultRateLimitFailures
	}
	if window <= 0 {
		window = DefaultRateLimitWindow
	}
	return &rateLimiter{window: window, limit: limit, events: make(map[string][]time.Time)}
}

// allow 判断该来源是否还能再尝试一次；被限流时返回 false 与建议的 Retry-After。
func (l *rateLimiter) allow(key string, now time.Time) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	events := l.pruneLocked(key, now)
	if len(events) < l.limit {
		return true, 0
	}
	retry := events[0].Add(l.window).Sub(now)
	if retry <= 0 {
		retry = time.Second
	}
	return false, retry
}

// record 记录一次失败尝试。
func (l *rateLimiter) record(key string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	events := l.pruneLocked(key, now)
	l.events[key] = append(events, now)
}

// pruneLocked 丢弃窗口外的旧事件并返回剩余事件（调用方已持锁）。
func (l *rateLimiter) pruneLocked(key string, now time.Time) []time.Time {
	events := l.events[key]
	cut := now.Add(-l.window)
	keep := 0
	for keep < len(events) && !events[keep].After(cut) {
		keep++
	}
	if keep > 0 {
		events = append([]time.Time(nil), events[keep:]...)
		if len(events) == 0 {
			delete(l.events, key)
		} else {
			l.events[key] = events
		}
	}
	return events
}
