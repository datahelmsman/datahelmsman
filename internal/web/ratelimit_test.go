package web

import (
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

func TestRateLimiterStaysBounded(t *testing.T) {
	now := time.Unix(0, 0)
	l := newRateLimiter(func() time.Time { return now }, time.Hour, 5, "x", false)
	for i := 0; i < 3*maxKeys; i++ {
		r := httptest.NewRequest("POST", "/login", nil)
		r.RemoteAddr = strconv.Itoa(i) + ".example:1"
		l.allow(r)
	}
	if len(l.hits) > maxKeys {
		t.Fatalf("table grew to %d entries", len(l.hits))
	}
}

func TestRateLimiterKeysByForwardedAddressOnlyBehindATrustedProxy(t *testing.T) {
	for _, trusted := range []bool{false, true} {
		l := newRateLimiter(time.Now, time.Hour, 1, "x", trusted)
		allowed := 0
		for _, client := range []string{"1.1.1.1", "2.2.2.2"} {
			r := httptest.NewRequest("POST", "/login", nil)
			r.RemoteAddr = "10.0.0.1:5"
			r.Header.Set("X-Forwarded-For", "9.9.9.9, "+client)
			if l.allow(r) {
				allowed++
			}
		}
		if want := map[bool]int{false: 1, true: 2}[trusted]; allowed != want {
			t.Errorf("trusted=%v: %d clients allowed, want %d", trusted, allowed, want)
		}
	}
}
