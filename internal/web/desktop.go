package web

import (
	"crypto/subtle"
	"net"
	"net/http"
	"sync/atomic"
)

// Desktop configures the single-user desktop mode: the app is only reachable
// through the loopback address and signs in as one fixed local user once, via
// a start URL carrying a random token.
type Desktop struct {
	// Token is the one-time secret in /desktop/start?token=…
	Token string
	// UserID is the local user that the start URL signs in.
	UserID string
	// Embedded is the native window (no listener, no cookies): every request
	// belongs to UserID, there is no start link and no Host check.
	Embedded bool
}

// desktopStart signs the local user in, once, and sends it to the home page.
func (s *Server) desktopStart(used *atomic.Bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		given := r.URL.Query().Get("token")
		if subtle.ConstantTimeCompare([]byte(given), []byte(s.opts.Desktop.Token)) != 1 || !used.CompareAndSwap(false, true) {
			http.Error(w, "this start link is not valid any more", http.StatusForbidden)
			return
		}
		fresh := s.sessions.regenerate(w, r)
		s.sessions.signIn(fresh, s.opts.Desktop.UserID)
		http.Redirect(w, r, s.url("/"), http.StatusFound)
	}
}

// loopbackOnly answers only requests addressed to a loopback host name. A web
// page that rebinds its own DNS name to 127.0.0.1 sends another Host header
// and is refused, so it cannot talk to the local app.
func loopbackOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		if host != "127.0.0.1" && host != "localhost" && host != "[::1]" && host != "::1" {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
