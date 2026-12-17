package web

import (
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"sync"
	"time"
)

const (
	sessionCookie  = "datahelmsman.sid"
	sessionTTL     = 24 * time.Hour
	maxSessions    = 10000
	sessionIDBytes = 32
)

// Session is server-side state tied to a cookie. Sessions live in memory.
type Session struct {
	ID            string
	CSRF          string
	Authenticated bool
	UserID        string
	// pendingUser is set after a correct password while the second factor
	// is still missing; it is not a sign-in.
	pendingUser     string
	pendingUntil    time.Time
	pendingFailures int
	// webauthnState is the in-flight passkey ceremony.
	webauthnState []byte
	webauthnUntil time.Time
	Flash         string
	expires       time.Time
	// lastSeen orders the sessions for eviction: the ones nobody uses go first.
	lastSeen time.Time
}

// sessionStore is an in-memory session map bounded by maxSessions so an
// anonymous caller cannot make it grow without limit.
type sessionStore struct {
	mu       sync.Mutex
	now      func() time.Time
	sessions map[string]*Session
	path     string
	secure   bool
	// fixed, when set, is the only session: the embedded desktop window has
	// no cookie jar to rely on and exactly one user.
	fixed *Session
}

func newSessionStore(now func() time.Time, path string, secure bool) *sessionStore {
	return &sessionStore{now: now, sessions: make(map[string]*Session), path: path, secure: secure}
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
	if s.fixed != nil {
		return s.fixed
	}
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
	session.lastSeen = s.now()
	return session
}

// start creates a fresh session and sets its cookie.
func (s *sessionStore) start(w http.ResponseWriter, r *http.Request) *Session {
	if s.fixed != nil {
		return s.fixed
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.evictLocked()
	session := &Session{ID: randomToken(), CSRF: randomToken(), expires: s.now().Add(sessionTTL), lastSeen: s.now()}
	s.sessions[session.ID] = session
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    session.ID,
		Path:     s.path,
		HttpOnly: true,
		Secure:   s.secure || r.TLS != nil,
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
	if s.fixed != nil {
		return
	}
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
	// Still full: drop the session nobody has used for longest, anonymous
	// ones first, so a flood of anonymous requests cannot sign users out.
	for len(s.sessions) >= maxSessions {
		var victim *Session
		for _, session := range s.sessions {
			switch {
			case victim == nil:
				victim = session
			case victim.Authenticated != session.Authenticated:
				if !session.Authenticated {
					victim = session
				}
			case session.lastSeen.Before(victim.lastSeen):
				victim = session
			}
		}
		delete(s.sessions, victim.ID)
	}
}

// dropUser ends every session of a user except keep, after a password change
// or reset, so a stolen cookie stops working.
func (s *sessionStore) dropUser(userID string, keep *Session) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, session := range s.sessions {
		if session != keep && session.Authenticated && session.UserID == userID {
			delete(s.sessions, id)
		}
	}
}

// forget tells the browser to delete the session cookie.
func (s *sessionStore) forget(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: s.path, MaxAge: -1, HttpOnly: true, Secure: s.secure || r.TLS != nil, SameSite: http.SameSiteLaxMode})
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

func (s *sessionStore) signIn(session *Session, userID string) {
	s.mu.Lock()
	session.Authenticated = true
	session.UserID = userID
	s.mu.Unlock()
}

// userID returns the signed-in user's id, or "" for an anonymous session.
func (s *sessionStore) userID(session *Session) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !session.Authenticated {
		return ""
	}
	return session.UserID
}

const (
	pendingTTL        = 5 * time.Minute
	maxSecondFailures = 5
)

// setPending records that the password was right and a second factor is due.
func (s *sessionStore) setPending(session *Session, userID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	session.pendingUser, session.pendingUntil, session.pendingFailures = userID, s.now().Add(pendingTTL), 0
}

// pending returns the user waiting for a second factor, or "".
func (s *sessionStore) pending(session *Session) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if session.pendingUser == "" || !session.pendingUntil.After(s.now()) {
		session.pendingUser = ""
		return ""
	}
	return session.pendingUser
}

// failPending counts a wrong code and drops the pending state after too many,
// so the password has to be entered again.
func (s *sessionStore) failPending(session *Session) (stillPending bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	session.pendingFailures++
	if session.pendingFailures >= maxSecondFailures {
		session.pendingUser = ""
		return false
	}
	return true
}

// setWebAuthn keeps the state of a passkey ceremony between its two requests.
func (s *sessionStore) setWebAuthn(session *Session, state []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	session.webauthnState, session.webauthnUntil = state, s.now().Add(pendingTTL)
}

// takeWebAuthn returns and clears the ceremony state; a ceremony can only be
// finished once.
func (s *sessionStore) takeWebAuthn(session *Session) []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := session.webauthnState
	session.webauthnState = nil
	if !session.webauthnUntil.After(s.now()) {
		return nil
	}
	return state
}
