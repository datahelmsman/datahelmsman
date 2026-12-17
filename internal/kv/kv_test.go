package kv

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
)

func newClient(t *testing.T) (*Client, *miniredis.Miniredis) {
	t.Helper()
	srv := miniredis.RunT(t)
	c, err := Connect(context.Background(), "redis://"+srv.Addr(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c, srv
}

func TestParseURIRejectsUnknownOptions(t *testing.T) {
	if _, err := ParseURI("redis://h:6379?bogus=1", nil); err == nil {
		t.Fatal("unknown option accepted")
	}
	if _, err := ParseURI("http://h", nil); err == nil {
		t.Fatal("wrong scheme accepted")
	}
}

func TestTreeGroupsByDelimiter(t *testing.T) {
	c, srv := newClient(t)
	_ = srv.Set("user:1", "a")
	_ = srv.Set("user:2", "b")
	_ = srv.Set("cfg", "c")
	nodes, _, err := c.Tree(context.Background(), "", ":")
	if err != nil {
		t.Fatal(err)
	}
	var folder, key bool
	for _, n := range nodes {
		if n.Prefix == "user:" && n.Count == 2 {
			folder = true
		}
		if n.Key == "cfg" {
			key = true
		}
	}
	if !folder || !key {
		t.Fatalf("tree = %+v", nodes)
	}
}

func TestGetSetDeleteAndTTL(t *testing.T) {
	ctx := context.Background()
	c, srv := newClient(t)
	if err := c.SetString(ctx, "k", "v", false); err != nil {
		t.Fatal(err)
	}
	v, err := c.Get(ctx, "k")
	if err != nil || v.Type != "string" || v.String != "v" {
		t.Fatalf("get = %+v, %v", v, err)
	}
	if err := c.SetTTL(ctx, "k", time.Minute); err != nil {
		t.Fatal(err)
	}
	if srv.TTL("k") <= 0 {
		t.Fatal("ttl not set")
	}
	srv.HSet("h", "f", "1")
	if err := c.HashSet(ctx, "h", "g", "2"); err != nil {
		t.Fatal(err)
	}
	if err := c.Delete(ctx, "k"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Get(ctx, "k"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after delete: %v", err)
	}
}

func TestConsolePolicy(t *testing.T) {
	ctx := context.Background()
	c, _ := newClient(t)
	if out, err := c.Exec(ctx, `SET a "x y"`, Policy{}); err != nil || out == "" {
		t.Fatalf("set: %q %v", out, err)
	}
	if out, err := c.Exec(ctx, "GET a", Policy{ReadOnly: true}); err != nil || out != `"x y"` {
		t.Fatalf("get: %q %v", out, err)
	}
	for _, tc := range []struct {
		line string
		p    Policy
	}{
		{"SET a b", Policy{ReadOnly: true}},
		{"DEL a", Policy{NoDelete: true}},
		{"FLUSHALL", Policy{ReadOnly: true}},
		{"EVAL 'return 1' 0", Policy{NoDelete: true}},
		{"CONFIG GET *", Policy{}},
		{"SHUTDOWN", Policy{}},
	} {
		if _, err := c.Exec(ctx, tc.line, tc.p); !errors.Is(err, ErrForbidden) {
			t.Errorf("%q with %+v: err = %v", tc.line, tc.p, err)
		}
	}
	// Emptying the database needs CONFIRM.
	if _, err := c.Exec(ctx, "FLUSHALL", Policy{}); !errors.Is(err, ErrForbidden) {
		t.Errorf("FLUSHALL without confirmation: %v", err)
	}
	if out, err := c.Exec(ctx, "FLUSHALL CONFIRM", Policy{}); err != nil || out != `"OK"` {
		t.Errorf("FLUSHALL CONFIRM: %q %v", out, err)
	}
	if _, err := SplitCommand(`GET "a`); err == nil {
		t.Error("unbalanced quote accepted")
	}
}
