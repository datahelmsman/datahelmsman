package web

import (
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"sync"
	"time"
)

const (
	sessionCookie  = "mymongo.sid"
	sessionTTL     = 24 * time.Hour
	maxSessions    = 10000
	sessionIDBytes = 32
)

// Session is server-side state tied to a cookie. Sessions live in memory.
type Session struct {
	ID            string
	CSRF          string
	Authenticated bool
	Flash         string
	expires       time.Time
}

// sessionStore is an in-memory session map bounded by maxSessions so an
// anonymous caller cannot make it grow without limit.
type sessionStore struct {
	mu       sync.Mutex
	now      func() time.Time
	sessions map[string]*Session
	path     string
}

func newSessionStore(now func() time.Time, path string) *sessionStore {
	return &sessionStore{now: now, sessions: make(map[string]*Session), path: path}
}

func randomToken() string {
	buffer := make([]byte, sessionIDBytes)
	if _, err := rand.Read(buffer); err != nil {
		panic(err) // crypto/rand failing is unrecoverable
	}
	return base64.RawURLEncoding.EncodeToString(buffer)
}

// load returns the session named by the request cookie, if still valid.
func (s *sessionStore) load(r *http.Request) *Session {
	cookie, err := r.Cookie(sessionCookie)
	if err != nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	session, ok := s.sessions[cookie.Value]
	if !ok {
		return nil
	}
	if !session.expires.After(s.now()) {
		delete(s.sessions, session.ID)
		return nil
	}
	return session
}

// start creates a fresh session and sets its cookie.
func (s *sessionStore) start(w http.ResponseWriter, r *http.Request) *Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.evictLocked()
	session := &Session{ID: randomToken(), CSRF: randomToken(), expires: s.now().Add(sessionTTL)}
	s.sessions[session.ID] = session
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    session.ID,
		Path:     s.path,
		HttpOnly: true,
		Secure:   r.TLS != nil,
		SameSite: http.SameSiteLaxMode,
		Expires:  session.expires,
	})
	return session
}

// get returns the request's session, creating one when absent.
func (s *sessionStore) get(w http.ResponseWriter, r *http.Request) *Session {
	if session := s.load(r); session != nil {
		return session
	}
	return s.start(w, r)
}

// regenerate replaces the session id after a privilege change, so an id
// planted before sign-in cannot be reused afterwards.
func (s *sessionStore) regenerate(w http.ResponseWriter, r *http.Request) *Session {
	s.destroy(r)
	return s.start(w, r)
}

// destroy removes the request's session.
func (s *sessionStore) destroy(r *http.Request) {
	cookie, err := r.Cookie(sessionCookie)
	if err != nil {
		return
	}
	s.mu.Lock()
	delete(s.sessions, cookie.Value)
	s.mu.Unlock()
}

func (s *sessionStore) evictLocked() {
	now := s.now()
	for id, session := range s.sessions {
		if !session.expires.After(now) {
			delete(s.sessions, id)
		}
	}
	for len(s.sessions) >= maxSessions {
		var oldest *Session
		for _, session := range s.sessions {
			if oldest == nil || session.expires.Before(oldest.expires) {
				oldest = session
			}
		}
		delete(s.sessions, oldest.ID)
	}
}

// takeFlash returns and clears the pending flash message.
func (s *sessionStore) takeFlash(session *Session) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	message := session.Flash
	session.Flash = ""
	return message
}

func (s *sessionStore) setFlash(session *Session, message string) {
	s.mu.Lock()
	session.Flash = message
	s.mu.Unlock()
}

func (s *sessionStore) authenticate(session *Session) {
	s.mu.Lock()
	session.Authenticated = true
	s.mu.Unlock()
}

func (s *sessionStore) authenticated(session *Session) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return session.Authenticated
}
