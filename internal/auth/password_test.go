package auth

import (
	"strings"
	"testing"
)

func TestPasswordHashRoundTrip(t *testing.T) {
	p := Params{Memory: 8, Time: 1, Threads: 1}
	hash, err := hashPassword("secret secret", p)
	if err != nil || !strings.HasPrefix(hash, "$argon2id$v=19$m=8,t=1,p=1$") {
		t.Fatalf("hash = %q, %v", hash, err)
	}
	if ok, err := verifyPassword("secret secret", hash); !ok || err != nil {
		t.Errorf("verify = %v, %v", ok, err)
	}
	if ok, _ := verifyPassword("secret secreT", hash); ok {
		t.Error("wrong password accepted")
	}
	again, _ := hashPassword("secret secret", p)
	if again == hash {
		t.Error("salt is not random")
	}
	for _, bad := range []string{"", "plain", "$argon2i$v=19$m=8,t=1,p=1$AA$AA", "$argon2id$v=19$m=x$AA$AA", "$argon2id$v=19$m=8,t=1,p=1$!!$AA"} {
		if ok, err := verifyPassword("x", bad); ok || err == nil {
			t.Errorf("%q accepted: %v, %v", bad, ok, err)
		}
	}
}
