package service_test

import (
	"strings"
	"testing"

	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/service"
	"github.com/datahelmsman/datahelmsman/internal/tunnel"
	"github.com/datahelmsman/datahelmsman/internal/tunnel/tunneltest"
)

func TestTunnelSettingsAreSealedAndKeepTheirSecretsOnEdit(t *testing.T) {
	pool, db, _ := managed(t)
	server := tunneltest.Start(t, "hop-secret")
	cfg := server.Config("hop-secret")
	cfg.HostKey = "" // the service looks the key up and pins it

	if err := pool.AddConnection(alice, config.Connection{Kind: "postgres", Name: "behind", URI: "postgres://u:p@db.internal:5432/x", SSH: &cfg}); err != nil {
		t.Fatal(err)
	}
	id := idOf(t, pool, alice, "behind")

	views := pool.VisibleConnections(alice)
	var got *tunnel.Config
	for _, v := range views {
		if v.ID == id {
			got = v.SSH
		}
	}
	if got == nil || got.HostKey != server.Fingerprint {
		t.Fatalf("host key was not pinned: %+v", got)
	}

	// The store holds the settings sealed, not as readable JSON.
	records, err := db.Connections()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range records {
		if r.ID == id && (r.SSH == "" || strings.Contains(r.SSH, "hop-secret") || strings.Contains(r.SSH, server.Fingerprint)) {
			t.Fatalf("ssh settings are not sealed: %q", r.SSH)
		}
	}

	// Editing with empty secrets keeps the stored password and host key.
	edit := tunnel.Config{Host: cfg.Host, Port: cfg.Port, User: cfg.User, Auth: tunnel.AuthPassword}
	if err := pool.UpdateConnectionTunnel(alice, id, "", false, false, &service.TunnelChange{Enabled: true, Config: edit}); err != nil {
		t.Fatal(err)
	}
	for _, v := range pool.VisibleConnections(alice) {
		if v.ID == id && (v.SSH == nil || v.SSH.Password != "hop-secret" || v.SSH.HostKey != server.Fingerprint) {
			t.Fatalf("edit lost the stored secrets: %+v", v.SSH)
		}
	}

	// The settings survive a restart.
	reloaded := service.NewPool(nil, 10)
	box := managedBox(t)
	if err := reloaded.UseStore(db, box); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, v := range reloaded.VisibleConnections(alice) {
		found = found || (v.ID == id && v.SSH != nil && v.SSH.User == "u")
	}
	if !found {
		t.Fatal("tunnel settings were not loaded again")
	}

	// Switching the tunnel off removes it.
	if err := pool.UpdateConnectionTunnel(alice, id, "", false, false, &service.TunnelChange{}); err != nil {
		t.Fatal(err)
	}
	for _, v := range pool.VisibleConnections(alice) {
		if v.ID == id && v.SSH != nil {
			t.Fatal("tunnel still configured")
		}
	}
}

func TestTunnelNeedsValidSettingsAndAReachableServer(t *testing.T) {
	pool, _, _ := managed(t)
	bad := tunnel.Config{Host: "", User: "u", Auth: tunnel.AuthPassword, Password: "p"}
	if err := pool.AddConnection(alice, config.Connection{Kind: "postgres", Name: "x", URI: "postgres://h/d", SSH: &bad}); err == nil {
		t.Fatal("tunnel without host accepted")
	}
	server := tunneltest.Start(t, "right")
	wrong := server.Config("wrong")
	wrong.HostKey = ""
	if err := pool.AddConnection(alice, config.Connection{Kind: "postgres", Name: "y", URI: "postgres://h/d", SSH: &wrong}); err == nil {
		t.Fatal("wrong ssh password accepted")
	}
	file := server.Config("right")
	if err := pool.AddConnection(alice, config.Connection{Kind: "sqlite", Name: "z", URI: "a.db", SSH: &file}); err == nil {
		t.Fatal("ssh tunnel for a SQLite file accepted")
	}
}
