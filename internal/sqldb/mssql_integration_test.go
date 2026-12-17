//go:build integration

package sqldb

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

// The fixtures come from stacks/dev/init/mssql.
func openMS(t *testing.T, readOnly bool) *DB {
	t.Helper()
	uri := os.Getenv("DATAHELMSMAN_TEST_MSSQL_URI")
	if uri == "" {
		t.Skip("DATAHELMSMAN_TEST_MSSQL_URI is not set")
	}
	db, err := Open(context.Background(), "mssql", uri, Options{ReadOnly: readOnly})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestMSSQLExplorer(t *testing.T) {
	db := openMS(t, false)
	ctx := context.Background()
	schemas, err := db.Schemas(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !contains(schemas, "dbo") || !contains(schemas, "shop") || contains(schemas, "sys") || contains(schemas, "INFORMATION_SCHEMA") || contains(schemas, "db_owner") {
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

func TestMSSQLDescribe(t *testing.T) {
	db := openMS(t, false)
	ctx := context.Background()
	orders, err := db.Describe(ctx, "shop", "orders")
	if err != nil {
		t.Fatal(err)
	}
	key := orders.PrimaryKey()
	if len(key) != 2 || key[0].Name != "customer_id" || key[1].Name != "number" {
		t.Fatalf("composite pk: %+v", key)
	}
	if len(orders.ForeignKeys) != 1 || !strings.Contains(orders.ForeignKeys[0].Definition, "REFERENCES [shop].[customers] ([id])") ||
		!strings.Contains(orders.ForeignKeys[0].Definition, "ON DELETE CASCADE") {
		t.Fatalf("fks: %+v", orders.ForeignKeys)
	}
	if fk := orders.ForeignKeys[0]; len(fk.Columns) != 1 || fk.Columns[0] != "customer_id" || fk.RefTable != "customers" || len(fk.RefColumns) != 1 || fk.RefColumns[0] != "id" || fk.RefSchema == "" {
		t.Fatalf("structured fk: %+v", fk)
	}
	if len(orders.Indexes) != 2 {
		t.Errorf("indexes: %+v", orders.Indexes)
	}
	for _, want := range []string{"CREATE TABLE [shop].[orders]", "[total] decimal(12,2) NOT NULL", "CONSTRAINT [orders_pk] PRIMARY KEY CLUSTERED ([customer_id], [number])",
		"CONSTRAINT [orders_total_check] CHECK", "CREATE NONCLUSTERED INDEX [orders_total_idx]", "ADD CONSTRAINT [orders_customer_fk] FOREIGN KEY"} {
		if !strings.Contains(orders.DDL, want) {
			t.Errorf("ddl lacks %q:\n%s", want, orders.DDL)
		}
	}
	customers, err := db.Describe(ctx, "shop", "customers")
	if err != nil {
		t.Fatal(err)
	}
	if id := customers.Columns[0]; id.PK != 1 || id.Extra != "IDENTITY(1,1)" || id.Nullable || id.Type != "int" {
		t.Errorf("id column: %+v", id)
	}
	if customers.Columns[1].Type != "nvarchar(190)" || customers.Columns[8].Type != "nvarchar(max)" || customers.Columns[5].Type != "datetime2(3)" || customers.Columns[3].Type != "decimal(12,2)" {
		t.Errorf("types: %+v", customers.Columns)
	}
	if customers.Columns[3].Default == nil || !strings.Contains(*customers.Columns[3].Default, "0") {
		t.Errorf("balance default: %v", customers.Columns[3].Default)
	}
	audit, err := db.Describe(ctx, "shop", "audit_log")
	if err != nil || len(audit.PrimaryKey()) != 0 {
		t.Fatalf("audit_log must have no pk: %+v %v", audit.PrimaryKey(), err)
	}
	view, err := db.Describe(ctx, "shop", "customer_totals")
	if err != nil || !strings.HasPrefix(strings.ToUpper(view.DDL), "CREATE VIEW SHOP.CUSTOMER_TOTALS") {
		t.Fatalf("view: %v\n%s", err, view.DDL)
	}
}

func TestMSSQLReadFilterSortPage(t *testing.T) {
	db := openMS(t, false)
	ctx := context.Background()
	result, err := db.Read(ctx, "dbo", "numbers", ReadRequest{Limit: 50, Offset: 1150, Sort: []SortKey{{Column: "n"}}})
	if err != nil || result.Total != 1200 || len(result.Rows) != 50 || result.Rows[0][0].Text != "1151" {
		t.Fatalf("page: total=%d rows=%d err=%v", result.Total, len(result.Rows), err)
	}
	// Without any order SQL Server still pages.
	result, err = db.Read(ctx, "dbo", "numbers", ReadRequest{Limit: 10})
	if err != nil || len(result.Rows) != 10 {
		t.Fatalf("unordered page: %d %v", len(result.Rows), err)
	}
	result, err = db.Read(ctx, "shop", "customers", ReadRequest{Limit: 10, Where: "email LIKE '%@example.org' AND balance > 10", OrderBy: "balance DESC"})
	if err != nil || result.Total != 2 || result.Rows[0][1].Text != "o'brien@example.org" || result.Rows[0][2].Text != `Miles "Chief" O'Brien \ back` {
		t.Fatalf("filter: %v %v", result.Rows, err)
	}
	result, err = db.Read(ctx, "shop", "customers", ReadRequest{Limit: 1, Sort: []SortKey{{Column: "id"}}})
	if err != nil {
		t.Fatal(err)
	}
	row := result.Rows[0]
	if row[3].Text != "12.50" || row[4].Text != "true" || row[7].Text != "6F9619FF-8B86-D011-B42D-00C04FC964FF" || row[8].Text != "line one\nline two" ||
		!strings.HasPrefix(row[5].Text, "20") || strings.Contains(row[5].Text, "0001-01-01") {
		t.Fatalf("formatting: %+v", row)
	}
	blobs, err := db.Read(ctx, "shop", "blobs", ReadRequest{Limit: 5, Sort: []SortKey{{Column: "id"}}})
	if err != nil || !blobs.Rows[0][1].Binary || !blobs.Rows[1][1].Null {
		t.Fatalf("blobs: %+v %v", blobs.Rows, err)
	}
}

func TestMSSQLFiltersCannotWrite(t *testing.T) {
	db := openMS(t, false)
	ctx := context.Background()
	for _, where := range []string{
		"1=1; DELETE FROM shop.audit_log",
		"1=1) OR (1=1",
		"1=1 -- rest is hidden",
		"1 = (SELECT 1 FROM OPENROWSET('SQLNCLI', 'x', 'SELECT 1'))",
		"1 = NEXT VALUE FOR dbo.some_sequence",
		"nosuchcolumn = 1",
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

func TestMSSQLReadOnly(t *testing.T) {
	db := openMS(t, true)
	ctx := context.Background()
	if err := db.Insert(ctx, "shop", "customers", map[string]FieldValue{"email": {Text: "x@y"}}); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("got %v", err)
	}
	for _, script := range []string{"DELETE FROM shop.audit_log", "EXEC sp_who", "UPDATE shop.audit_log SET message = 'x'", "SET IDENTITY_INSERT shop.customers ON", "SELECT 1 INTO #t"} {
		if _, err := db.Console(ctx, ConsoleRequest{SQL: script, ReadOnly: true, Confirmed: true}); !errors.Is(err, ErrForbidden) {
			t.Errorf("%q: %v", script, err)
		}
	}
	res, err := db.Console(ctx, ConsoleRequest{SQL: "SELECT COUNT(*) FROM shop.audit_log", ReadOnly: true})
	if err != nil || res.Results[0].Err != "" || res.Results[0].Rows[0][0].Text != "2" {
		t.Fatalf("read: %+v %v", res, err)
	}
	if _, err := db.Read(ctx, "shop", "audit_log", ReadRequest{Limit: 5}); err != nil {
		t.Fatalf("read on read-only connection: %v", err)
	}
}

func TestMSSQLWritesConvertTextToColumnTypes(t *testing.T) {
	db := openMS(t, false)
	ctx := context.Background()
	err := db.Insert(ctx, "shop", "customers", map[string]FieldValue{
		"id": {Default: true}, "email": {Text: "write-test@example.org"}, "name": {Text: "Zoë 日本"}, "balance": {Text: "1234.50"},
		"active": {Text: "false"}, "created_at": {Text: "2026-01-02T03:04:05.678"}, "uid": {Text: "0e984725-c51c-4bf4-9960-e1c80e27aba0"}, "bio": {Null: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = db.sql.Exec("DELETE FROM shop.customers WHERE email = 'write-test@example.org'") })
	result, err := db.Read(ctx, "shop", "customers", ReadRequest{Limit: 5, Where: "email = 'write-test@example.org'"})
	if err != nil || len(result.Rows) != 1 {
		t.Fatalf("read back: %v %v", result.Rows, err)
	}
	row := result.Rows[0]
	if row[2].Text != "Zoë 日本" || row[3].Text != "1234.50" || row[4].Text != "false" || row[5].Text != "2026-01-02T03:04:05.678" ||
		!strings.EqualFold(row[7].Text, "0e984725-c51c-4bf4-9960-e1c80e27aba0") || !row[8].Null {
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
	if err := db.Update(ctx, "shop", "customers", key, "", map[string]FieldValue{"balance": {Text: "not a number"}}); !errors.Is(err, ErrBadValue) {
		t.Fatalf("bad number: %v", err)
	}
	if _, err := db.Row(ctx, "shop", "customers", key); err != nil {
		t.Fatalf("after error: %v", err)
	}
	if err := db.Delete(ctx, "shop", "customers", key); err != nil {
		t.Fatal(err)
	}
}

func TestMSSQLCompositeKeyAndNoKey(t *testing.T) {
	db := openMS(t, false)
	ctx := context.Background()
	row, err := db.Row(ctx, "shop", "orders", map[string]string{"customer_id": "1", "number": "2"})
	if err != nil || row.Cells[2].Text != "20.50" {
		t.Fatalf("composite: %+v %v", row, err)
	}
	if err := db.Insert(ctx, "shop", "audit_log", map[string]FieldValue{"message": {Text: "x"}}); !errors.Is(err, ErrNoPrimaryKey) {
		t.Fatalf("no pk insert: %v", err)
	}
	if err := db.Insert(ctx, "shop", "orders", map[string]FieldValue{"customer_id": {Text: "999"}, "number": {Text: "1"}, "total": {Text: "1"}}); !errors.Is(err, ErrBadValue) {
		t.Fatalf("fk violation: %v", err)
	}
	if err := db.Insert(ctx, "shop", "orders", map[string]FieldValue{"customer_id": {Text: "1"}, "number": {Text: "3"}, "total": {Text: "-1"}}); !errors.Is(err, ErrBadValue) {
		t.Fatalf("check violation: %v", err)
	}
}

func TestMSSQLConsole(t *testing.T) {
	db := openMS(t, false)
	ctx := context.Background()
	result, err := db.Console(ctx, ConsoleRequest{SQL: `
		CREATE TABLE #scratch (id int, note nvarchar(50));
		INSERT INTO #scratch VALUES (1, N'a;b'), (2, N'c''d');
		SELECT COUNT(*) AS n FROM #scratch;
		SELECT TOP 2 name FROM sys.tables ORDER BY name;`})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Results) != 4 {
		t.Fatalf("results: %+v", result.Results)
	}
	for _, one := range result.Results {
		if one.Err != "" {
			t.Fatalf("statement failed: %+v", one)
		}
	}
	if result.Results[1].Affected != 2 || result.Results[2].Rows[0][0].Text != "2" || result.Results[2].Columns[0].Name != "n" || len(result.Results[3].Rows) != 2 {
		t.Fatalf("results: %+v", result.Results)
	}
	if res, _ := db.Console(ctx, ConsoleRequest{SQL: "SELECT * FROM #scratch"}); res.Results[0].Err == "" {
		t.Error("temporary table leaked into the next run")
	}
	if _, err := db.Console(ctx, ConsoleRequest{SQL: "BEGIN TRANSACTION; DELETE FROM shop.audit_log WHERE 1 = 0"}); err != nil {
		t.Fatal(err)
	}
	if res, err := db.Console(ctx, ConsoleRequest{SQL: "SELECT @@TRANCOUNT"}); err != nil || res.Results[0].Rows[0][0].Text != "0" {
		t.Errorf("open transaction leaked: %+v %v", res, err)
	}
}

func TestMSSQLConsoleServerSideChecks(t *testing.T) {
	db := openMS(t, false)
	ctx := context.Background()
	result, err := db.Console(ctx, ConsoleRequest{CheckOnly: true, SQL: "SELECT * FROM shop.customers; SELECT * FROM shop.nope; SELECT * FORM shop.customers"})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Results[0].Checked || result.Results[1].Err == "" || result.Results[2].Err == "" {
		t.Fatalf("results: %+v", result.Results)
	}
	result, err = db.Console(ctx, ConsoleRequest{SQL: "INSERT INTO shop.audit_log (message) VALUES (N'should not exist'); SELECT * FORM x"})
	if err != nil || len(result.Results) != 1 || result.Results[0].Err == "" {
		t.Fatalf("results: %+v %v", result.Results, err)
	}
	read, _ := db.Read(ctx, "shop", "audit_log", ReadRequest{Limit: 5, Where: "message = 'should not exist'"})
	if read.Total != 0 {
		t.Fatal("statement ran before the syntax error was found")
	}
}

func TestMSSQLCreateAndDropTable(t *testing.T) {
	db := openMS(t, false)
	ctx := context.Background()
	_, _ = db.sql.Exec("DROP TABLE IF EXISTS shop.ddl_probe")
	statement, err := db.CreateTable(ctx, TableSpec{Schema: "shop", Name: "ddl_probe", Columns: []ColumnSpec{
		{Name: "id", Type: "bigint", PK: true, AutoIncrement: true},
		{Name: "label", Type: "nvarchar(20)", NotNull: true, Default: "é x"},
		{Name: "price", Type: "decimal(8, 2)", Default: "9.5"},
		{Name: "at", Type: "datetime2", Default: "SYSUTCDATETIME()"},
		{Name: "notes", Type: "nvarchar(max)"},
	}})
	if err != nil {
		t.Fatalf("%s\n%v", statement, err)
	}
	if err := db.Insert(ctx, "shop", "ddl_probe", map[string]FieldValue{"id": {Default: true}}); err != nil {
		t.Fatal(err)
	}
	info, err := db.Describe(ctx, "shop", "ddl_probe")
	if err != nil || len(info.PrimaryKey()) != 1 || info.Columns[0].Extra != "IDENTITY(1,1)" {
		t.Fatalf("describe: %+v %v", info.DDL, err)
	}
	if _, err := db.CreateTable(ctx, TableSpec{Schema: "shop", Name: "ddl_probe", Columns: []ColumnSpec{{Name: "a", Type: "int"}}}); !errors.Is(err, ErrBadValue) {
		t.Errorf("duplicate: %v", err)
	}
	if err := db.DropTable(ctx, "shop", "ddl_probe"); err != nil {
		t.Fatal(err)
	}
	if err := db.DropTable(ctx, "shop", "ddl_probe"); !errors.Is(err, ErrNotFound) {
		t.Errorf("drop unknown: %v", err)
	}
}

func TestMSSQLDatabases(t *testing.T) {
	db := openMS(t, false)
	ctx := context.Background()
	if !db.HasDatabases() {
		t.Fatal("must support databases")
	}
	_, _ = db.sql.Exec("DROP DATABASE IF EXISTS datahelmsman_probe")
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
		if database.Name == "master" || database.Name == "tempdb" {
			t.Errorf("system database listed: %s", database.Name)
		}
	}
	if !current || !probe {
		t.Fatalf("list: %+v", list)
	}
	if err := db.DropDatabase(ctx, "datahelmsman_dev"); !errors.Is(err, ErrBadValue) {
		t.Errorf("dropping the current database: %v", err)
	}
	if err := db.DropDatabase(ctx, "datahelmsman_probe]; DROP DATABASE datahelmsman_dev; --"); !errors.Is(err, ErrNotFound) {
		t.Errorf("injected name: %v", err)
	}
	if err := db.DropDatabase(ctx, "datahelmsman_probe"); err != nil {
		t.Fatal(err)
	}
	if err := openMS(t, true).CreateDatabase(ctx, "nope"); !errors.Is(err, ErrReadOnly) {
		t.Errorf("read-only create: %v", err)
	}
}

// TestMSSQLDumpRoundTrip dumps the shop schema, restores the script into a
// fresh database and dumps that again: the scripts must be identical.
func TestMSSQLDumpRoundTrip(t *testing.T) {
	db := openMS(t, false)
	ctx := context.Background()
	script := dumpToString(t, db, DumpRequest{Schema: "shop", Name: "fixture"})
	for _, want := range []string{"IF SCHEMA_ID(N'shop') IS NULL", "CREATE TABLE [shop].[customers]", "SET IDENTITY_INSERT [shop].[customers] ON;", "DBCC CHECKIDENT",
		"EXEC(N'CREATE VIEW", "0x00FF10", "N'Miles \"Chief\" O''Brien \\ back'", "FOREIGN KEY", "6F9619FF-8B86-D011-B42D-00C04FC964FF"} {
		if !strings.Contains(script, want) {
			t.Errorf("dump lacks %q", want)
		}
	}
	if strings.Index(script, "INSERT INTO") > strings.Index(script, "ADD CONSTRAINT") || strings.Index(script, "ADD CONSTRAINT") > strings.Index(script, "EXEC(N'CREATE VIEW") {
		t.Error("statement order: want data, then constraints, then views")
	}

	_, _ = db.sql.Exec("DROP DATABASE IF EXISTS datahelmsman_restore")
	if err := db.CreateDatabase(ctx, "datahelmsman_restore"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = db.sql.Exec("ALTER DATABASE datahelmsman_restore SET SINGLE_USER WITH ROLLBACK IMMEDIATE")
		_, _ = db.sql.Exec("DROP DATABASE IF EXISTS datahelmsman_restore")
	})
	target := strings.Replace(os.Getenv("DATAHELMSMAN_TEST_MSSQL_URI"), "database=datahelmsman_dev", "database=datahelmsman_restore", 1)
	restored, err := Open(ctx, "mssql", target, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = restored.Close() }()
	restoreScript(t, restored.sql, script, mssqlDialect{}.CheckOptions())

	again := dumpToString(t, restored, DumpRequest{Schema: "shop", Name: "fixture"})
	if volatileHeader.ReplaceAllString(script, "") != volatileHeader.ReplaceAllString(again, "") {
		a, b := strings.Split(volatileHeader.ReplaceAllString(script, ""), "\n"), strings.Split(volatileHeader.ReplaceAllString(again, ""), "\n")
		for i := 0; i < len(a) && i < len(b); i++ {
			if a[i] != b[i] {
				t.Fatalf("round trip differs at line %d:\n original: %s\n restored: %s", i, a[i], b[i])
			}
		}
		t.Fatalf("round trip differs in length: %d vs %d lines", len(a), len(b))
	}
	// The identity counter continues after the restored rows.
	if err := restored.Insert(ctx, "shop", "customers", map[string]FieldValue{"id": {Default: true}, "email": {Text: "after-restore@example.org"}}); err != nil {
		t.Fatalf("identity not restored: %v", err)
	}
	var id int
	if err := restored.sql.QueryRow("SELECT id FROM shop.customers WHERE email = 'after-restore@example.org'").Scan(&id); err != nil || id <= 3 {
		t.Fatalf("next id: %d %v", id, err)
	}
}

func TestMSSQLDumpSelection(t *testing.T) {
	db := openMS(t, false)
	one := dumpToString(t, db, DumpRequest{Schema: "shop", Table: "orders", SchemaOnly: true})
	if strings.Contains(one, "INSERT INTO") || strings.Contains(one, "CREATE TABLE [shop].[customers]") {
		t.Errorf("selection:\n%s", one)
	}
	view := dumpToString(t, db, DumpRequest{Schema: "shop", Table: "customer_totals"})
	if !strings.Contains(view, "EXEC(N'CREATE VIEW") || strings.Contains(view, ";;") {
		t.Errorf("view:\n%s", view)
	}
	numbers := dumpToString(t, db, DumpRequest{Schema: "dbo", Table: "numbers", DataOnly: true})
	if got := strings.Count(numbers, "INSERT INTO"); got != 3 {
		t.Errorf("1200 rows should need 3 statements, got %d", got)
	}
}
