package web

import (
	"net/http/httptest"
	"testing"
	"time"
)

func TestAnonymousFloodDoesNotEvictSignedInSessions(t *testing.T) {
	now := time.Unix(0, 0)
	store := newSessionStore(func() time.Time { return now }, "/", false)
	user := store.start(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
	store.signIn(user, "alice")
	for i := 0; i < 2*maxSessions; i++ {
		now = now.Add(time.Millisecond)
		store.start(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
	}
	store.mu.Lock()
	_, alive := store.sessions[user.ID]
	n := len(store.sessions)
	store.mu.Unlock()
	if !alive {
		t.Error("the signed-in session was evicted by anonymous ones")
	}
	if n > maxSessions {
		t.Errorf("%d sessions held", n)
	}
}
