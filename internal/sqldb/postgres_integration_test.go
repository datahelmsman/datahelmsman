//go:build integration

package sqldb

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

// The fixtures come from stacks/dev/init/postgres.
func openPG(t *testing.T, readOnly bool) *DB {
	t.Helper()
	uri := os.Getenv("DATAHELMSMAN_TEST_PG_URI")
	if uri == "" {
		t.Skip("DATAHELMSMAN_TEST_PG_URI is not set")
	}
	db, err := Open(context.Background(), "postgres", uri, Options{ReadOnly: readOnly})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestPostgresExplorer(t *testing.T) {
	db := openPG(t, false)
	ctx := context.Background()
	schemas, err := db.Schemas(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !contains(schemas, "public") || !contains(schemas, "shop") || contains(schemas, "pg_catalog") || contains(schemas, "information_schema") {
		t.Fatalf("schemas: %v", schemas)
	}
	tables, err := db.Tables(ctx, "shop")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, table := range tables {
		names = append(names, table.Name)
		if table.Name == "customer_totals" && !table.View {
			t.Error("customer_totals should be a view")
		}
	}
	if strings.Join(names, ",") != "audit_log,blobs,customer_totals,customers,orders" {
		t.Fatalf("tables: %v", names)
	}
	if _, err := db.Tables(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown schema: %v", err)
	}
}

func TestPostgresDescribe(t *testing.T) {
	db := openPG(t, false)
	ctx := context.Background()
	orders, err := db.Describe(ctx, "shop", "orders")
	if err != nil {
		t.Fatal(err)
	}
	key := orders.PrimaryKey()
	if len(key) != 2 || key[0].Name != "customer_id" || key[1].Name != "number" {
		t.Fatalf("composite pk: %+v", key)
	}
	if len(orders.ForeignKeys) != 1 || !strings.Contains(orders.ForeignKeys[0].Definition, "REFERENCES shop.customers(id)") {
		t.Fatalf("fks: %+v", orders.ForeignKeys)
	}
	if fk := orders.ForeignKeys[0]; len(fk.Columns) != 1 || fk.Columns[0] != "customer_id" || fk.RefTable != "customers" || len(fk.RefColumns) != 1 || fk.RefColumns[0] != "id" || fk.RefSchema == "" {
		t.Fatalf("structured fk: %+v", fk)
	}
	for _, want := range []string{`CREATE TABLE "shop"."orders"`, `"customer_id" integer NOT NULL`, `PRIMARY KEY (customer_id, number)`, `CHECK ((total >= (0)::numeric))`, `CREATE INDEX orders_total_idx`} {
		if !strings.Contains(orders.DDL, want) {
			t.Errorf("ddl lacks %q:\n%s", want, orders.DDL)
		}
	}
	customers, err := db.Describe(ctx, "shop", "customers")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(customers.DDL, "GENERATED ALWAYS AS IDENTITY") || !strings.Contains(customers.DDL, "DEFAULT 0") {
		t.Errorf("ddl:\n%s", customers.DDL)
	}
	if len(customers.Indexes) != 2 { // primary key and unique email
		t.Errorf("indexes: %+v", customers.Indexes)
	}
	audit, err := db.Describe(ctx, "shop", "audit_log")
	if err != nil || len(audit.PrimaryKey()) != 0 {
		t.Fatalf("audit_log must have no pk: %+v %v", audit.PrimaryKey(), err)
	}
	view, err := db.Describe(ctx, "shop", "customer_totals")
	if err != nil || !strings.HasPrefix(view.DDL, `CREATE VIEW "shop"."customer_totals" AS`) {
		t.Fatalf("view: %v\n%s", err, view.DDL)
	}
}

func TestPostgresReadFilterSortPage(t *testing.T) {
	db := openPG(t, false)
	ctx := context.Background()
	result, err := db.Read(ctx, "public", "numbers", ReadRequest{Limit: 50, Offset: 1150, Sort: []SortKey{{Column: "n"}}})
	if err != nil || result.Total != 1200 || len(result.Rows) != 50 || result.Rows[0][0].Text != "1151" {
		t.Fatalf("page: total=%d rows=%d err=%v", result.Total, len(result.Rows), err)
	}
	result, err = db.Read(ctx, "shop", "customers", ReadRequest{Limit: 10, Where: `email LIKE '%@example.org' AND balance > 10`, OrderBy: `balance DESC`})
	if err != nil || result.Total != 2 || result.Rows[0][1].Text != "o'brien@example.org" {
		t.Fatalf("filter: %v %v", result.Rows, err)
	}
	// Value formatting for the PostgreSQL types.
	result, err = db.Read(ctx, "shop", "customers", ReadRequest{Limit: 1, Sort: []SortKey{{Column: "id"}}})
	if err != nil {
		t.Fatal(err)
	}
	row := result.Rows[0]
	if row[3].Text != "12.50" || row[4].Text != "true" || !strings.Contains(row[6].Text, "vip") || !strings.Contains(row[7].Text, "lang") {
		t.Fatalf("formatting: %+v", row)
	}
	blobs, err := db.Read(ctx, "shop", "blobs", ReadRequest{Limit: 5, Sort: []SortKey{{Column: "id"}}})
	if err != nil || !blobs.Rows[0][1].Binary || !blobs.Rows[1][1].Null {
		t.Fatalf("blobs: %+v %v", blobs.Rows, err)
	}
}

func TestPostgresFiltersCannotWrite(t *testing.T) {
	db := openPG(t, false)
	ctx := context.Background()
	for _, where := range []string{
		`1=1; DELETE FROM shop.audit_log`,
		`1=1) OR (1=1`,
		`(SELECT count(*) FROM (DELETE FROM shop.audit_log RETURNING 1) d) > 0`,
		`pg_sleep(0) IS NULL; SELECT 1`,
		`nosuchcolumn = 1`,
	} {
		if _, err := db.Read(ctx, "shop", "audit_log", ReadRequest{Limit: 5, Where: where}); !errors.Is(err, ErrBadFilter) {
			t.Errorf("%q: want ErrBadFilter, got %v", where, err)
		}
	}
	result, err := db.Read(ctx, "shop", "audit_log", ReadRequest{Limit: 5})
	if err != nil || result.Total != 2 {
		t.Fatalf("audit_log changed: total=%d err=%v", result.Total, err)
	}
}

func TestPostgresReadOnlyConnection(t *testing.T) {
	db := openPG(t, true)
	if _, err := db.sql.Exec(`INSERT INTO shop.audit_log (message) VALUES ('x')`); err == nil {
		t.Fatal("write on a read-only connection succeeded")
	}
}

func TestPostgresRejectsUnsafeURIs(t *testing.T) {
	for _, uri := range []string{
		"host=localhost user=x sslrootcert=/etc/passwd",
		"postgres://u@h/db?sslrootcert=/etc/passwd",
		"postgres://u@h/db?options=-c%20search_path%3Dx",
		"mysql://h/db",
	} {
		if _, err := pgxParse(uri, false); err == nil {
			t.Errorf("%q: want an error", uri)
		}
	}
}

func TestPostgresWritesConvertTextToColumnTypes(t *testing.T) {
	db := openPG(t, false)
	ctx := context.Background()
	err := db.Insert(ctx, "shop", "customers", map[string]FieldValue{
		"id": {Default: true}, "email": {Text: "write-test@example.org"}, "name": {Null: true}, "balance": {Text: "1234.50"},
		"active": {Text: "false"}, "created_at": {Default: true}, "tags": {Text: "{a,b}"}, "profile": {Text: `{"k": [1, 2]}`},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = db.sql.Exec(`DELETE FROM shop.customers WHERE email = 'write-test@example.org'`) })
	result, err := db.Read(ctx, "shop", "customers", ReadRequest{Limit: 5, Where: `email = 'write-test@example.org'`})
	if err != nil || len(result.Rows) != 1 {
		t.Fatalf("read back: %v %v", result.Rows, err)
	}
	row := result.Rows[0]
	if row[3].Text != "1234.50" || row[4].Text != "false" || !row[2].Null || row[6].Text != "{a,b}" || !strings.Contains(row[7].Text, `"k"`) {
		t.Fatalf("row: %+v", row)
	}
	key := map[string]string{"id": result.Keys[0][0]}
	loaded, err := db.Row(ctx, "shop", "customers", key)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Update(ctx, "shop", "customers", key, loaded.Revision, map[string]FieldValue{"balance": {Text: "5"}, "active": {Text: "true"}}); err != nil {
		t.Fatal(err)
	}
	if err := db.Update(ctx, "shop", "customers", key, loaded.Revision, map[string]FieldValue{"balance": {Text: "6"}}); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale: %v", err)
	}
	// Server side validation errors reach the user.
	if err := db.Update(ctx, "shop", "customers", key, "", map[string]FieldValue{"balance": {Text: "not a number"}}); !errors.Is(err, ErrBadValue) {
		t.Fatalf("bad number: %v", err)
	}
	// A failed statement must not leave the connection in an aborted transaction.
	if _, err := db.Row(ctx, "shop", "customers", key); err != nil {
		t.Fatalf("after error: %v", err)
	}
	if err := db.Delete(ctx, "shop", "customers", key); err != nil {
		t.Fatal(err)
	}
}

func TestPostgresCompositeKeyAndNoKey(t *testing.T) {
	db := openPG(t, false)
	ctx := context.Background()
	row, err := db.Row(ctx, "shop", "orders", map[string]string{"customer_id": "1", "number": "2"})
	if err != nil || row.Cells[2].Text != "20.50" {
		t.Fatalf("composite: %+v %v", row, err)
	}
	if err := db.Insert(ctx, "shop", "audit_log", map[string]FieldValue{"message": {Text: "x"}}); !errors.Is(err, ErrNoPrimaryKey) {
		t.Fatalf("no pk insert: %v", err)
	}
	// A restricted constraint error is a user error, not a crash.
	if err := db.Insert(ctx, "shop", "orders", map[string]FieldValue{"customer_id": {Text: "999"}, "number": {Text: "1"}, "total": {Text: "1"}}); !errors.Is(err, ErrBadValue) {
		t.Fatalf("fk violation: %v", err)
	}
	if err := db.Insert(ctx, "shop", "orders", map[string]FieldValue{"customer_id": {Text: "1"}, "number": {Text: "3"}, "total": {Text: "-1"}}); !errors.Is(err, ErrBadValue) {
		t.Fatalf("check violation: %v", err)
	}
}

func TestPostgresReadOnlyBlocksWrites(t *testing.T) {
	db := openPG(t, true)
	if err := db.Insert(context.Background(), "shop", "customers", map[string]FieldValue{"email": {Text: "x@y"}}); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("got %v", err)
	}
}

func TestPostgresConsole(t *testing.T) {
	db := openPG(t, false)
	ctx := context.Background()
	result, err := db.Console(ctx, ConsoleRequest{SQL: `
		CREATE TEMP TABLE scratch (id int, note text);
		INSERT INTO scratch VALUES (1, 'a;b'), (2, $$c;d$$) RETURNING id, note;
		SELECT count(*) AS n FROM scratch;`})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Results) != 3 || result.Results[1].Err != "" || len(result.Results[1].Rows) != 2 || result.Results[2].Rows[0][0].Text != "2" {
		t.Fatalf("results: %+v", result.Results)
	}
	if result.Results[2].Columns[0].Name != "n" || result.Results[2].Columns[0].Type == "" {
		t.Errorf("columns: %+v", result.Results[2].Columns)
	}
	// Temp tables, search_path and open transactions do not survive the run.
	if res, _ := db.Console(ctx, ConsoleRequest{SQL: `SELECT * FROM scratch`}); res.Results[0].Err == "" {
		t.Error("temporary table leaked into the next run")
	}
	if _, err := db.Console(ctx, ConsoleRequest{SQL: `SET search_path = shop; BEGIN; DELETE FROM audit_log WHERE false`}); err != nil {
		t.Fatal(err)
	}
	if res, _ := db.Console(ctx, ConsoleRequest{SQL: `SHOW search_path`}); strings.Contains(res.Results[0].Rows[0][0].Text, "shop") {
		t.Error("search_path leaked")
	}
}

func TestPostgresConsoleServerSideChecks(t *testing.T) {
	db := openPG(t, false)
	ctx := context.Background()
	result, err := db.Console(ctx, ConsoleRequest{CheckOnly: true, SQL: `SELECT * FROM shop.customers; SELECT * FROM shop.nope; SELEC 1`})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Results[0].Checked || result.Results[1].Err == "" || !strings.Contains(result.Results[2].Err, "syntax") {
		t.Fatalf("results: %+v", result.Results)
	}
	// An error found by the check prevents the earlier statements from running.
	result, err = db.Console(ctx, ConsoleRequest{SQL: `INSERT INTO shop.audit_log (message) VALUES ('should not exist'); SELEC 1`})
	if err != nil || len(result.Results) != 1 || result.Results[0].Err == "" {
		t.Fatalf("results: %+v %v", result.Results, err)
	}
	read, _ := db.Read(ctx, "shop", "audit_log", ReadRequest{Limit: 5, Where: `message = 'should not exist'`})
	if read.Total != 0 {
		t.Fatal("statement ran before the syntax error was found")
	}
}

func TestPostgresConsoleReadOnly(t *testing.T) {
	db := openPG(t, false)
	ctx := context.Background()
	for _, script := range []string{
		`DELETE FROM shop.audit_log`, `SET default_transaction_read_only = off`, `COMMIT`,
		`WITH d AS (DELETE FROM shop.audit_log RETURNING *) SELECT * FROM d`, `EXPLAIN ANALYZE DELETE FROM shop.audit_log`,
		`DO $$ BEGIN DELETE FROM shop.audit_log; END $$`,
	} {
		if _, err := db.Console(ctx, ConsoleRequest{SQL: script, ReadOnly: true, Confirmed: true}); !errors.Is(err, ErrForbidden) {
			t.Errorf("%q: %v", script, err)
		}
	}
	// Functions with side effects fail inside the read-only transaction.
	result, err := db.Console(ctx, ConsoleRequest{SQL: `SELECT nextval(pg_get_serial_sequence('shop.customers', 'id'))`, ReadOnly: true})
	if err != nil || result.Results[0].Err == "" {
		t.Fatalf("nextval in read-only mode: %+v %v", result.Results, err)
	}
	if res, err := db.Console(ctx, ConsoleRequest{SQL: `SELECT count(*) FROM shop.audit_log`, ReadOnly: true}); err != nil || res.Results[0].Rows[0][0].Text != "2" {
		t.Fatalf("read: %+v %v", res, err)
	}
}

func TestPostgresCreateAndDropTable(t *testing.T) {
	db := openPG(t, false)
	ctx := context.Background()
	_, _ = db.sql.Exec(`DROP TABLE IF EXISTS shop.ddl_probe`)
	statement, err := db.CreateTable(ctx, TableSpec{Schema: "shop", Name: "ddl_probe", Columns: []ColumnSpec{
		{Name: "id", Type: "bigint", PK: true, AutoIncrement: true},
		{Name: "label", Type: "varchar(20)", NotNull: true, Default: "x"},
		{Name: "price", Type: "numeric(8, 2)", Default: "9.5"},
		{Name: "at", Type: "timestamptz", Default: "now()"},
		{Name: "tags", Type: "text[]"},
	}})
	if err != nil {
		t.Fatalf("%s\n%v", statement, err)
	}
	if err := db.Insert(ctx, "shop", "ddl_probe", map[string]FieldValue{"id": {Default: true}, "tags": {Text: "{a}"}}); err != nil {
		t.Fatal(err)
	}
	info, err := db.Describe(ctx, "shop", "ddl_probe")
	if err != nil || len(info.PrimaryKey()) != 1 || !strings.Contains(info.DDL, "GENERATED BY DEFAULT AS IDENTITY") {
		t.Fatalf("describe: %+v %v", info.DDL, err)
	}
	if _, err := db.CreateTable(ctx, TableSpec{Schema: "shop", Name: "ddl_probe", Columns: []ColumnSpec{{Name: "a", Type: "text"}}}); !errors.Is(err, ErrBadValue) {
		t.Errorf("duplicate: %v", err)
	}
	if err := db.DropTable(ctx, "shop", "ddl_probe"); err != nil {
		t.Fatal(err)
	}
	if err := db.DropTable(ctx, "shop", "customer_totals_nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("drop unknown: %v", err)
	}
}

func TestPostgresDatabases(t *testing.T) {
	db := openPG(t, false)
	ctx := context.Background()
	if !db.HasDatabases() {
		t.Fatal("postgres must support databases")
	}
	_, _ = db.sql.Exec(`DROP DATABASE IF EXISTS datahelmsman_probe`)
	if err := db.CreateDatabase(ctx, "datahelmsman_probe"); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateDatabase(ctx, "datahelmsman_probe"); !errors.Is(err, ErrBadValue) {
		t.Errorf("duplicate: %v", err)
	}
	list, err := db.Databases(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var current, probe bool
	for _, database := range list {
		current = current || (database.Current && database.Name == "datahelmsman_dev")
		probe = probe || database.Name == "datahelmsman_probe"
		if database.Name == "template0" || database.Name == "template1" {
			t.Errorf("template listed: %s", database.Name)
		}
	}
	if !current || !probe {
		t.Fatalf("list: %+v", list)
	}
	if err := db.DropDatabase(ctx, "datahelmsman_dev"); !errors.Is(err, ErrBadValue) {
		t.Errorf("dropping the current database: %v", err)
	}
	if err := db.DropDatabase(ctx, `datahelmsman_probe"; DROP DATABASE datahelmsman_dev; --`); !errors.Is(err, ErrNotFound) {
		t.Errorf("injected name: %v", err)
	}
	if err := db.DropDatabase(ctx, "datahelmsman_probe"); err != nil {
		t.Fatal(err)
	}
	ro := openPG(t, true)
	if err := ro.CreateDatabase(ctx, "nope"); !errors.Is(err, ErrReadOnly) {
		t.Errorf("read-only create: %v", err)
	}
}

// TestPostgresDumpRoundTrip dumps the fixture schemas, restores the script into
// a fresh database and dumps that again: the two scripts must be identical.
func TestPostgresDumpRoundTrip(t *testing.T) {
	db := openPG(t, false)
	ctx := context.Background()
	script := dumpToString(t, db, DumpRequest{Name: "fixture"})
	for _, want := range []string{"CREATE SCHEMA IF NOT EXISTS \"shop\";", `CREATE TABLE "shop"."customers"`, "OVERRIDING SYSTEM VALUE", `ADD CONSTRAINT "orders_customer_id_fkey"`,
		"CREATE VIEW", "pg_catalog.setval", "E'\\\\x00ff10'"} {
		if !strings.Contains(script, want) {
			t.Errorf("dump lacks %q", want)
		}
	}
	// Foreign keys and indexes come after the data, views last.
	if strings.Index(script, "INSERT INTO") > strings.Index(script, "ADD CONSTRAINT") || strings.Index(script, "ADD CONSTRAINT") > strings.Index(script, "CREATE VIEW") {
		t.Error("statement order: want data, then constraints, then views")
	}

	_, _ = db.sql.Exec(`DROP DATABASE IF EXISTS datahelmsman_restore`)
	if err := db.CreateDatabase(ctx, "datahelmsman_restore"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = db.sql.Exec(`DROP DATABASE IF EXISTS datahelmsman_restore`) })
	target := strings.Replace(os.Getenv("DATAHELMSMAN_TEST_PG_URI"), "/datahelmsman_dev", "/datahelmsman_restore", 1)
	restored, err := Open(ctx, "postgres", target, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = restored.Close() }()
	restoreScript(t, restored.sql, script, postgresDialect{}.CheckOptions())

	again := dumpToString(t, restored, DumpRequest{Name: "fixture"})
	if volatileHeader.ReplaceAllString(script, "") != volatileHeader.ReplaceAllString(again, "") {
		a, b := strings.Split(volatileHeader.ReplaceAllString(script, ""), "\n"), strings.Split(volatileHeader.ReplaceAllString(again, ""), "\n")
		for i := 0; i < len(a) && i < len(b); i++ {
			if a[i] != b[i] {
				t.Fatalf("round trip differs at line %d:\n original: %s\n restored: %s", i, a[i], b[i])
			}
		}
		t.Fatalf("round trip differs in length: %d vs %d lines", len(a), len(b))
	}
	// Identity counters continue after the restored rows.
	if err := restored.Insert(ctx, "shop", "customers", map[string]FieldValue{"id": {Default: true}, "email": {Text: "after-restore@example.org"}}); err != nil {
		t.Fatalf("identity sequence not restored: %v", err)
	}
}

func TestPostgresDumpSelectionAndKinds(t *testing.T) {
	db := openPG(t, false)
	one := dumpToString(t, db, DumpRequest{Schema: "shop", Table: "orders", SchemaOnly: true})
	if strings.Contains(one, "INSERT INTO") || strings.Contains(one, `"customers"`) && strings.Contains(one, "CREATE TABLE \"shop\".\"customers\"") {
		t.Errorf("selection:\n%s", one)
	}
	view := dumpToString(t, db, DumpRequest{Schema: "shop", Table: "customer_totals"})
	if !strings.Contains(view, `CREATE VIEW "shop"."customer_totals"`) || strings.Contains(view, ";;") {
		t.Errorf("view:\n%s", view)
	}
	numbers := dumpToString(t, db, DumpRequest{Schema: "public", Table: "numbers", DataOnly: true})
	if got := strings.Count(numbers, "INSERT INTO"); got != 3 {
		t.Errorf("1200 rows should need 3 statements, got %d", got)
	}
}
