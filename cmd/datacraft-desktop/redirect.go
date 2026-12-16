package main

import (
	"log/slog"
	"net/http"
	"strings"
)

const maxRedirects = 5

// followRedirects resolves HTTP redirects inside the process. The webview's
// asset scheme does not follow them (it would show the redirect body), but
// the application relies on them after every plain form post.
func followRedirects(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for range maxRedirects {
			probe := &redirectProbe{ResponseWriter: w}
			next.ServeHTTP(probe, r)
			slog.Debug("request", "method", r.Method, "path", r.URL.RequestURI(), "status", probe.status, "bytes", r.ContentLength)
			if !probe.redirect {
				return
			}
			target := probe.location
			if !strings.HasPrefix(target, "/") || strings.HasPrefix(target, "//") {
				// Not ours to follow: let the webview see it as it is.
				probe.flush()
				return
			}
			clone := r.Clone(r.Context())
			clone.Method = http.MethodGet
			clone.Body, clone.ContentLength = http.NoBody, 0
			clone.Header.Del("Content-Type")
			clone.Header.Del("Content-Length")
			clone.URL.Path, clone.URL.RawQuery = target, ""
			if before, after, ok := strings.Cut(target, "?"); ok {
				clone.URL.Path, clone.URL.RawQuery = before, after
			}
			clone.RequestURI = target
			r = clone
		}
		http.Error(w, "too many redirects", http.StatusLoopDetected)
	})
}

// redirectProbe holds a redirect back; everything else passes straight on.
type redirectProbe struct {
	http.ResponseWriter
	status   int
	redirect bool
	location string
	held     bool
}

func (p *redirectProbe) WriteHeader(status int) {
	if p.status != 0 {
		return
	}
	p.status = status
	switch status {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		if location := p.Header().Get("Location"); location != "" {
			p.redirect, p.location, p.held = true, location, true
			return
		}
	}
	p.ResponseWriter.WriteHeader(status)
}

func (p *redirectProbe) Write(data []byte) (int, error) {
	if p.status == 0 {
		p.WriteHeader(http.StatusOK)
	}
	if p.held {
		return len(data), nil
	}
	return p.ResponseWriter.Write(data)
}

func (p *redirectProbe) Flush() {
	if flusher, ok := p.ResponseWriter.(http.Flusher); ok && !p.held {
		flusher.Flush()
	}
}

// flush releases a held redirect to the client.
func (p *redirectProbe) flush() {
	p.held = false
	p.ResponseWriter.WriteHeader(p.status)
}
