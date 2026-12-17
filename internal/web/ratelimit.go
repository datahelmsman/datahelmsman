package web

import (
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// rateLimiter is a fixed-window limiter keyed by client address. It uses the
// TCP peer address; behind a trusted reverse proxy (trustProxy) it uses the
// last X-Forwarded-For entry, the one that proxy appended. The table is
// bounded: expired entries are swept at most once per window fraction and the
// oldest are dropped beyond maxKeys.
type rateLimiter struct {
	mu         sync.Mutex
	now        func() time.Time
	window     time.Duration
	max        int
	message    string
	trustProxy bool
	hits       map[string]*window
	swept      time.Time
}

// maxKeys bounds the number of clients the limiter remembers.
const maxKeys = 10000

type window struct {
	start time.Time
	count int
}

func newRateLimiter(now func() time.Time, windowLength time.Duration, max int, message string, trustProxy bool) *rateLimiter {
	return &rateLimiter{now: now, window: windowLength, max: max, message: message, trustProxy: trustProxy, hits: make(map[string]*window)}
}

func (l *rateLimiter) client(r *http.Request) string {
	if l.trustProxy {
		if forwarded := r.Header.Get("X-Forwarded-For"); forwarded != "" {
			parts := strings.Split(forwarded, ",")
			if last := strings.TrimSpace(parts[len(parts)-1]); last != "" {
				return last
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (l *rateLimiter) allow(r *http.Request) bool {
	host := l.client(r)
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if now.Sub(l.swept) >= l.window/10 || len(l.hits) >= maxKeys {
		l.swept = now
		for key, entry := range l.hits {
			if now.Sub(entry.start) >= l.window {
				delete(l.hits, key)
			}
		}
		for key := range l.hits {
			if len(l.hits) < maxKeys {
				break
			}
			delete(l.hits, key) // still full: forget arbitrary clients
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
