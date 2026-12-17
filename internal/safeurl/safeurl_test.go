package safeurl

import (
	"strings"
	"testing"
)

func TestParseErrorsDoNotRepeatTheURL(t *testing.T) {
	_, err := Parse("postgres://user:hunter2@host:notaport/db")
	if err == nil {
		t.Fatal("bad port accepted")
	}
	if strings.Contains(err.Error(), "hunter2") {
		t.Errorf("error leaks the password: %v", err)
	}
	if u, err := Parse("redis://h:6379"); err != nil || u.Host != "h:6379" {
		t.Errorf("good URL: %v %v", u, err)
	}
}
