//go:build integration

package service_test

import (
	"os"
	"strings"
	"testing"

	"github.com/datahelmsman/datahelmsman/internal/config"
)

func TestCassandra(t *testing.T) {
	uri := os.Getenv("DATAHELMSMAN_TEST_CASSANDRA_URI")
	if uri == "" {
		t.Skip("DATAHELMSMAN_TEST_CASSANDRA_URI is not set")
	}
	pool, _, _ := managed(t)
	ctx := t.Context()
	for name, ro := range map[string]bool{"cql": false, "cql-ro": true} {
		if err := pool.AddConnection(alice, config.Connection{Kind: config.KindCassandra, Name: name, URI: uri, ReadOnly: ro}); err != nil {
			t.Fatal(err)
		}
	}
	id, ro := idOf(t, pool, alice, "cql"), idOf(t, pool, alice, "cql-ro")
	if err := pool.Ping(ctx, id); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		"CREATE KEYSPACE IF NOT EXISTS dc_test WITH replication = {'class': 'SimpleStrategy', 'replication_factor': 1}",
		"CREATE TABLE IF NOT EXISTS dc_test.items (id int, ts int, note text, PRIMARY KEY (id, ts))",
		"TRUNCATE dc_test.items",
		"INSERT INTO dc_test.items (id, ts, note) VALUES (1, 1, 'a')",
		"INSERT INTO dc_test.items (id, ts, note) VALUES (1, 2, 'b')",
	} {
		if _, err := pool.CQLExec(ctx, id, stmt, false, false); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	t.Cleanup(func() { _, _ = pool.CQLExec(t.Context(), id, "DROP KEYSPACE IF EXISTS dc_test", false, false) })
	keyspaces, err := pool.CQLKeyspaces(ctx, id)
	if err != nil || !strings.Contains(strings.Join(keyspaces, ","), "dc_test") {
		t.Fatalf("keyspaces: %v %v", keyspaces, err)
	}
	tables, err := pool.CQLTables(ctx, id, "dc_test")
	if err != nil || len(tables) != 1 || tables[0].Name != "items" {
		t.Fatalf("tables: %v %v", tables, err)
	}
	st, err := pool.CQLDescribe(ctx, id, "dc_test", "items")
	if err != nil || len(st.Columns) != 3 {
		t.Fatalf("describe: %+v %v", st, err)
	}
	if !strings.Contains(st.DDL(), "PRIMARY KEY") {
		t.Errorf("ddl: %s", st.DDL())
	}
	page, err := pool.CQLRead(ctx, id, "dc_test", "items", "")
	if err != nil || len(page.Rows) != 2 {
		t.Fatalf("read: %+v %v", page, err)
	}
	if _, err := pool.CQLExec(ctx, ro, "INSERT INTO dc_test.items (id, ts, note) VALUES (2, 1, 'x')", false, false); err == nil {
		t.Error("write succeeded on read-only connection")
	}
	if _, err := pool.CQLExec(ctx, id, "DELETE FROM dc_test.items WHERE id = 1", false, true); err == nil {
		t.Error("delete succeeded with no-delete")
	}
	if _, err := pool.CQLExec(ctx, id, "USE dc_test", false, false); err == nil {
		t.Error("USE accepted")
	}
}
