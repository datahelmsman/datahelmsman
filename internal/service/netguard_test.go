package service_test

import (
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/service"
	"github.com/datahelmsman/datahelmsman/internal/tunnel"
)

var blocked = []string{"postgres://u:p@127.0.0.1:5432/x", "postgres://u:p@localhost/x", "postgres://u:p@10.0.0.5/x", "postgres://u:p@169.254.169.254/x", "postgres://u:p@[::1]/x"}

func TestNetworkGuardRefusesLocalAndPrivateTargets(t *testing.T) {
	pool, _, _ := managed(t)
	for i, uri := range blocked {
		// Without the guard the connection can be saved.
		if err := pool.AddConnection(alice, config.Connection{Kind: "postgres", Name: "open" + strconv.Itoa(i), URI: uri}); err != nil {
			t.Fatalf("unguarded %s: %v", uri, err)
		}
	}
	pool.SetNetworkGuard(true)
	for i, uri := range blocked {
		err := pool.AddConnection(alice, config.Connection{Kind: "postgres", Name: "guarded" + strconv.Itoa(i), URI: uri})
		if !errors.Is(err, service.ErrBadConnection) {
			t.Errorf("guarded %s: err = %v, want ErrBadConnection", uri, err)
		}
	}
	// An edit may not point an existing connection at a local address either.
	if err := pool.AddConnection(alice, config.Connection{Kind: "postgres", Name: "public", URI: "postgres://u:p@93.184.216.34/x"}); err != nil {
		t.Fatal(err)
	}
	id := idOf(t, pool, alice, "public")
	if err := pool.UpdateConnection(alice, id, "postgres://u:p@127.0.0.1/x", false, false); !errors.Is(err, service.ErrBadConnection) {
		t.Errorf("edit to loopback: %v", err)
	}
}

func TestTunnelChangeNeedsOwnershipBeforeAnythingTouchesTheNetwork(t *testing.T) {
	pool, _, _ := managed(t)
	if err := pool.AddConnection(alice, config.Connection{Kind: "postgres", Name: "mine", URI: "postgres://u:p@93.184.216.34/x"}); err != nil {
		t.Fatal(err)
	}
	id := idOf(t, pool, alice, "mine")
	start := time.Now()
	// 203.0.113.1 does not answer; probing it would take the whole timeout.
	err := pool.UpdateConnectionTunnel(service.Principal{ID: "mallory"}, id, "", false, false,
		&service.TunnelChange{Enabled: true, Config: tunnel.Config{Host: "203.0.113.1", Port: 22, User: "x", Auth: tunnel.AuthPassword, Password: "x"}})
	if err == nil {
		t.Fatal("a stranger changed the tunnel")
	}
	if time.Since(start) > 3*time.Second {
		t.Errorf("the host was probed before the owner was checked (%s)", time.Since(start))
	}
}

func TestNothingOpensAfterClose(t *testing.T) {
	pool, _, _ := managed(t)
	if err := pool.AddConnection(alice, config.Connection{Kind: "postgres", Name: "pg", URI: "postgres://u:p@93.184.216.34/x"}); err != nil {
		t.Fatal(err)
	}
	id := idOf(t, pool, alice, "pg")
	if err := pool.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := pool.Ping(t.Context(), id); !errors.Is(err, service.ErrPoolClosed) {
		t.Errorf("Ping after Close: %v", err)
	}
}

func TestRemovingAUserRemovesTheirConnections(t *testing.T) {
	pool, db, _ := managed(t)
	for _, name := range []string{"one", "two"} {
		if err := pool.AddConnection(alice, config.Connection{Kind: "postgres", Name: name, URI: "postgres://u:p@93.184.216.34/x", Shared: true}); err != nil {
			t.Fatal(err)
		}
	}
	bob := service.Principal{ID: "bob"}
	if err := pool.AddConnection(bob, config.Connection{Kind: "postgres", Name: "bobs", URI: "postgres://u:p@93.184.216.34/x"}); err != nil {
		t.Fatal(err)
	}
	if err := pool.RemoveConnectionsOf("alice"); err != nil {
		t.Fatal(err)
	}
	// Bob sees his own and the operator's "default"; nothing of Alice's.
	for _, view := range pool.VisibleConnections(bob) {
		if view.Owner == "alice" {
			t.Errorf("a connection of the removed user is still visible: %q", view.Name)
		}
	}
	stored, err := db.Connections()
	if err != nil || len(stored) != 1 {
		t.Errorf("store holds %d connections (%v), want 1", len(stored), err)
	}
}
