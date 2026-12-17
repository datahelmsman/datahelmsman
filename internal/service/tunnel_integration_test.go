//go:build integration

package service_test

import (
	"os"
	"testing"

	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/tunnel/tunneltest"
)

// TestEveryEngineConnectsThroughAnSSHTunnel opens each server of the
// development stack through an in-process SSH server and checks that the
// traffic really went through it.
func TestEveryEngineConnectsThroughAnSSHTunnel(t *testing.T) {
	targets := []struct{ kind, env string }{
		{config.KindMongo, "DATAHELMSMAN_TEST_URI"},
		{config.KindPostgres, "DATAHELMSMAN_TEST_PG_URI"},
		{config.KindMySQL, "DATAHELMSMAN_TEST_MYSQL_URI"},
		{config.KindMariaDB, "DATAHELMSMAN_TEST_MARIADB_URI"},
		{config.KindMSSQL, "DATAHELMSMAN_TEST_MSSQL_URI"},
	}
	for _, target := range targets {
		t.Run(target.kind, func(t *testing.T) {
			uri := os.Getenv(target.env)
			if uri == "" {
				t.Skip(target.env + " is not set")
			}
			pool, _, _ := managed(t)
			server := tunneltest.Start(t, "hop")
			cfg := server.Config("hop")
			cfg.HostKey = ""
			if err := pool.AddConnection(alice, config.Connection{Kind: target.kind, Name: "via", URI: uri, SSH: &cfg}); err != nil {
				t.Fatal(err)
			}
			if err := pool.Ping(t.Context(), idOf(t, pool, alice, "via")); err != nil {
				t.Fatalf("ping through tunnel: %v", err)
			}
			if server.Dials() == 0 {
				t.Fatal("connection did not use the tunnel")
			}
		})
	}
}
