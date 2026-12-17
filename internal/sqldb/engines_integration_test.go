//go:build integration

package sqldb

import (
	"context"
	"os"
	"testing"
)

// Engines with their own dialect that run in a container of their own. Each
// needs its URI in the environment, otherwise the case is skipped.
func TestOwnDialectEngines(t *testing.T) {
	for _, target := range []struct {
		kind, env, schema, idType, textType string
	}{
		{"oracle", "DATAHELMSMAN_TEST_ORACLE_URI", "", "NUMBER(10)", "VARCHAR2(50)"},
		{"firebird", "DATAHELMSMAN_TEST_FIREBIRD_URI", "main", "INTEGER", "VARCHAR(50)"},
		{"exasol", "DATAHELMSMAN_TEST_EXASOL_URI", "DC_TEST", "DECIMAL(10,0)", "VARCHAR(50)"},
		{"libsql", "DATAHELMSMAN_TEST_LIBSQL_URI", "main", "INTEGER", "TEXT"},
	} {
		t.Run(target.kind, func(t *testing.T) {
			uri := os.Getenv(target.env)
			if uri == "" {
				t.Skip(target.env + " is not set")
			}
			ctx := context.Background()
			db, err := Open(ctx, target.kind, uri, Options{})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = db.Close() })
			if target.kind == "exasol" {
				if _, err := db.Console(ctx, ConsoleRequest{SQL: "CREATE SCHEMA IF NOT EXISTS DC_TEST", Confirmed: true}); err != nil {
					t.Fatal(err)
				}
			}
			schemas, err := db.Schemas(ctx)
			if err != nil || len(schemas) == 0 {
				t.Fatalf("schemas: %v %v", schemas, err)
			}
			schema := target.schema
			if schema == "" {
				schema = schemas[0]
				for _, s := range schemas {
					if s == "DATAHELMSMAN" {
						schema = s
					}
				}
			}
			_ = db.DropTable(ctx, schema, "DC_T")
			if _, err := db.CreateTable(ctx, TableSpec{Schema: schema, Name: "DC_T", Columns: []ColumnSpec{
				{Name: "ID", Type: target.idType, NotNull: true, PK: true},
				{Name: "NAME", Type: target.textType},
			}}); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = db.DropTable(ctx, schema, "DC_T") })
			if err := db.Insert(ctx, schema, "DC_T", map[string]FieldValue{"ID": {Text: "1"}, "NAME": {Text: "a"}}); err != nil {
				t.Fatal(err)
			}
			if err := db.Insert(ctx, schema, "DC_T", map[string]FieldValue{"ID": {Text: "2"}, "NAME": {Null: true}}); err != nil {
				t.Fatal(err)
			}
			tables, err := db.Tables(ctx, schema)
			found := false
			for _, tb := range tables {
				found = found || tb.Name == "DC_T"
			}
			if err != nil || !found {
				t.Fatalf("tables: %v %v", tables, err)
			}
			info, err := db.Describe(ctx, schema, "DC_T")
			if err != nil || len(info.Columns) != 2 {
				t.Fatalf("describe: %+v %v", info, err)
			}
			res, err := db.Read(ctx, schema, "DC_T", ReadRequest{Limit: 1})
			if err != nil || len(res.Rows) != 1 {
				t.Fatalf("read: %+v %v", res, err)
			}
			res, err = db.Read(ctx, schema, "DC_T", ReadRequest{Limit: 10, Offset: 1})
			if err != nil || len(res.Rows) != 1 {
				t.Fatalf("read page 2: %+v %v", res, err)
			}
			ro, err := Open(ctx, target.kind, uri, Options{ReadOnly: true})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = ro.Close() }()
			if _, err := ro.Console(ctx, ConsoleRequest{SQL: "DELETE FROM " + schema + ".DC_T"}); err == nil {
				t.Fatal("write succeeded on read-only connection")
			}
		})
	}
}
