package web

import (
	"net/http"
	"strings"
	"time"
)

// preAuthBodyLimit caps the bodies of the sign-in and registration routes,
// which anyone can reach.
const preAuthBodyLimit = 1 << 20

// longWrite lifts the server's write timeout for a response that streams a
// download or export; the timeout still protects every other response.
func longWrite(w http.ResponseWriter) {
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(time.Hour))
}

// limitBody caps the request body of every method; routes with their own,
// smaller limit apply it on top.
func limitBody(limit int64, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil && r.Body != http.NoBody {
			r.Body = http.MaxBytesReader(w, r.Body, limit)
		}
		next.ServeHTTP(w, r)
	})
}

// smallBody wraps a handler of an unauthenticated route.
func smallBody(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil && r.Body != http.NoBody {
			r.Body = http.MaxBytesReader(w, r.Body, preAuthBodyLimit)
		}
		next(w, r)
	}
}

// contentSecurityPolicy keeps pages to their own scripts and styles. htmx
// evaluates the filters in hx-trigger and hx-on attributes, so 'unsafe-eval'
// stays; inline scripts, other origins and framing do not.
const contentSecurityPolicy = "default-src 'self'; script-src 'self' 'unsafe-eval'; style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data:; connect-src 'self'; object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'"

// secureHeaders adds the browser-hardening headers to every response and
// stops pages with database content from being cached. A handler that sets
// its own Cache-Control (downloads) keeps it; static files stay cacheable.
func secureHeaders(secure bool, staticPrefix string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", contentSecurityPolicy)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		if secure || r.TLS != nil {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		if !strings.HasPrefix(r.URL.Path, staticPrefix) {
			h.Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}
