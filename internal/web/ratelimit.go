package web

import (
	"net"
	"net/http"
	"sync"
	"time"
)

// rateLimiter is a fixed-window limiter keyed by client address. It uses the
// TCP peer address only; forwarded headers are client-controlled.
type rateLimiter struct {
	mu      sync.Mutex
	now     func() time.Time
	window  time.Duration
	max     int
	message string
	hits    map[string]*window
}

type window struct {
	start time.Time
	count int
}

func newRateLimiter(now func() time.Time, windowLength time.Duration, max int, message string) *rateLimiter {
	return &rateLimiter{now: now, window: windowLength, max: max, message: message, hits: make(map[string]*window)}
}

func (l *rateLimiter) allow(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	for key, entry := range l.hits {
		if now.Sub(entry.start) >= l.window {
			delete(l.hits, key)
		}
	}
	entry, ok := l.hits[host]
	if !ok {
		entry = &window{start: now}
		l.hits[host] = entry
	}
	entry.count++
	return entry.count <= l.max
}

// wrap rejects requests over the limit with 429.
func (l *rateLimiter) wrap(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !l.allow(r) {
			w.Header().Set("Retry-After", "900")
			http.Error(w, l.message, http.StatusTooManyRequests)
			return
		}
		next(w, r)
	}
}
