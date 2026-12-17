//go:build integration

package sqldb

import (
	"context"
	"os"
	"testing"
)

func TestClickHouse(t *testing.T) {
	uri := os.Getenv("DATAHELMSMAN_TEST_CLICKHOUSE_URI")
	if uri == "" {
		t.Skip("DATAHELMSMAN_TEST_CLICKHOUSE_URI is not set")
	}
	ctx := context.Background()
	db, err := Open(ctx, "clickhouse", uri, Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	schemas, err := db.Schemas(ctx)
	if err != nil || !contains(schemas, "demo") {
		t.Fatalf("schemas: %v %v", schemas, err)
	}
	_ = db.DropTable(ctx, "demo", "dc_t")
	if _, err := db.CreateTable(ctx, TableSpec{Schema: "demo", Name: "dc_t", Columns: []ColumnSpec{
		{Name: "id", Type: "UInt32", NotNull: true, PK: true},
		{Name: "name", Type: "String"},
	}}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.DropTable(ctx, "demo", "dc_t") })
	if _, err := db.Console(ctx, ConsoleRequest{SQL: "INSERT INTO demo.dc_t VALUES (1,'a'),(2,NULL)"}); err != nil {
		t.Fatal(err)
	}
	tables, err := db.Tables(ctx, "demo")
	if err != nil || len(tables) == 0 {
		t.Fatalf("tables: %v %v", tables, err)
	}
	info, err := db.Describe(ctx, "demo", "dc_t")
	if err != nil || len(info.Columns) != 2 {
		t.Fatalf("describe: %+v %v", info, err)
	}
	res, err := db.Read(ctx, "demo", "dc_t", ReadRequest{Limit: 10})
	if err != nil || len(res.Rows) != 2 {
		t.Fatalf("read: %+v %v", res, err)
	}
	ro, err := Open(ctx, "clickhouse", uri, Options{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ro.Close() }()
	if _, err := ro.Console(ctx, ConsoleRequest{SQL: "INSERT INTO demo.dc_t VALUES (3,'c')"}); err == nil {
		t.Fatal("write succeeded on read-only connection")
	}
}
