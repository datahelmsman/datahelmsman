package web

import (
	"net/http"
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
