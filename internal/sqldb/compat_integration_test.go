//go:build integration

package sqldb

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
)

// compatTargets are servers that speak another engine's wire protocol and are
// used through its connection kind. `task compat:up` starts them.
var compatTargets = []struct {
	name, kind, env string
	// create is the script that makes the table dc_compat with the rows
	// (1,'alpha',10.50), (2,'beta',20.00), (3,'gamma',30.25).
	create []string
	// noPK is set for engines without primary keys.
	noPK bool
	// noDump is set for engines without a dump.
	noDump bool
}{
	{name: "cockroachdb", kind: "postgres", env: "DATAHELMSMAN_TEST_COCKROACH_URI", create: pgCreate},
	{name: "timescaledb", kind: "postgres", env: "DATAHELMSMAN_TEST_TIMESCALE_URI", create: pgCreate},
	{name: "yugabytedb", kind: "postgres", env: "DATAHELMSMAN_TEST_YUGABYTE_URI", create: pgCreate},
	{name: "questdb", kind: "questdb", env: "DATAHELMSMAN_TEST_QUESTDB_URI", noPK: true, noDump: true, create: []string{
		`CREATE TABLE dc_compat (id INT, name VARCHAR, amount DOUBLE)`,
		`INSERT INTO dc_compat VALUES (1,'alpha',10.5),(2,'beta',20.0),(3,'gamma',30.25)`,
	}},
	{name: "h2", kind: "h2", env: "DATAHELMSMAN_TEST_H2_URI", noDump: true, create: pgCreate},
	{name: "tidb", kind: "mysql", env: "DATAHELMSMAN_TEST_TIDB_URI", create: myCreate},
	{name: "percona", kind: "mysql", env: "DATAHELMSMAN_TEST_PERCONA_URI", create: myCreate},
}

var pgCreate = []string{
	`CREATE TABLE dc_compat (id integer PRIMARY KEY, name varchar(50) NOT NULL, amount numeric(10,2))`,
	`INSERT INTO dc_compat VALUES (1,'alpha',10.50),(2,'beta',20.00),(3,'gamma',30.25)`,
}

var myCreate = []string{
	"CREATE TABLE dc_compat (id int PRIMARY KEY, name varchar(50) NOT NULL, amount decimal(10,2))",
	"INSERT INTO dc_compat VALUES (1,'alpha',10.50),(2,'beta',20.00),(3,'gamma',30.25)",
}

func TestWireCompatibleServers(t *testing.T) {
	for _, target := range compatTargets {
		t.Run(target.name, func(t *testing.T) {
			uri := os.Getenv(target.env)
			if uri == "" {
				t.Skip(target.env + " is not set")
			}
			ctx := context.Background()
			db, err := Open(ctx, target.kind, uri, Options{})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = db.Close() }()

			run := func(statements ...string) {
				t.Helper()
				for _, statement := range statements {
					result, err := db.Console(ctx, ConsoleRequest{SQL: statement, Confirmed: true})
					if err != nil {
						t.Fatalf("%s: %v", statement, err)
					}
					for _, r := range result.Results {
						if r.Err != "" {
							t.Fatalf("%s: %s", statement, r.Err)
						}
					}
				}
			}
			run(`DROP TABLE IF EXISTS dc_compat`)
			run(target.create...)
			defer func() { _, _ = db.Console(ctx, ConsoleRequest{SQL: `DROP TABLE IF EXISTS dc_compat`, Confirmed: true}) }()

			schemas, err := db.Schemas(ctx)
			if err != nil || len(schemas) == 0 {
				t.Fatalf("Schemas = %v, %v", schemas, err)
			}
			schema := ""
			for _, name := range schemas {
				tables, err := db.Tables(ctx, name)
				if err != nil {
					t.Fatalf("Tables(%s): %v", name, err)
				}
				for _, table := range tables {
					if table.Name == "dc_compat" {
						schema = name
					}
				}
			}
			if schema == "" {
				t.Fatalf("dc_compat not listed in any of %v", schemas)
			}

			info, err := db.Describe(ctx, schema, "dc_compat")
			if err != nil {
				t.Fatalf("Describe: %v", err)
			}
			if len(info.Columns) != 3 || info.DDL == "" {
				t.Fatalf("Describe = %d columns, ddl %q", len(info.Columns), info.DDL)
			}
			if !target.noPK && len(info.PrimaryKey()) != 1 {
				t.Fatalf("primary key not found: %+v", info.PrimaryKey())
			}

			page, err := db.Read(ctx, schema, "dc_compat", ReadRequest{Limit: 2, Offset: 1, Sort: []SortKey{{Column: "id"}}})
			if err != nil || page.Total != 3 || len(page.Rows) != 2 || page.Rows[0][1].Text != "beta" {
				t.Fatalf("Read page: total=%d rows=%d err=%v", page.Total, len(page.Rows), err)
			}
			filtered, err := db.Read(ctx, schema, "dc_compat", ReadRequest{Limit: 10, Where: `name LIKE 'g%'`})
			if err != nil || filtered.Total != 1 {
				t.Fatalf("Read filter: total=%d err=%v", filtered.Total, err)
			}

			if !target.noPK {
				if err := db.Insert(ctx, schema, "dc_compat", map[string]FieldValue{"id": {Text: "4"}, "name": {Text: "delta"}, "amount": {Null: true}}); err != nil {
					t.Fatalf("Insert: %v", err)
				}
				row, err := db.Row(ctx, schema, "dc_compat", map[string]string{"id": "4"})
				if err != nil {
					t.Fatalf("Row: %v", err)
				}
				if err := db.Update(ctx, schema, "dc_compat", map[string]string{"id": "4"}, row.Revision, map[string]FieldValue{"name": {Text: "DELTA"}}); err != nil {
					t.Fatalf("Update: %v", err)
				}
				if err := db.Delete(ctx, schema, "dc_compat", map[string]string{"id": "4"}); err != nil {
					t.Fatalf("Delete: %v", err)
				}
			}

			var csv bytes.Buffer
			if err := db.Export(ctx, schema, "dc_compat", ReadRequest{Sort: []SortKey{{Column: "id"}}}, "csv", &csv); err != nil || !strings.Contains(csv.String(), "gamma") {
				t.Fatalf("Export: %v\n%s", err, csv.String())
			}
			if target.noDump {
				return
			}
			var dump bytes.Buffer
			if err := db.Dump(ctx, &dump, DumpRequest{Schema: schema, Table: "dc_compat"}); err != nil || !strings.Contains(dump.String(), "alpha") {
				t.Fatalf("Dump: %v\n%s", err, dump.String())
			}
		})
	}
}
