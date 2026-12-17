//go:build integration

package sqldb

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

// mysqlTargets are the servers under test; the fixtures come from
// stacks/dev/init/mysql. A server is skipped when its URI is not set.
var mysqlTargets = []struct{ kind, env string }{
	{"mysql", "DATAHELMSMAN_TEST_MYSQL_URI"},
	{"mariadb", "DATAHELMSMAN_TEST_MARIADB_URI"},
}

// eachMySQL runs fn once per configured server.
func eachMySQL(t *testing.T, fn func(t *testing.T, kind, uri string)) {
	t.Helper()
	ran := false
	for _, target := range mysqlTargets {
		uri := os.Getenv(target.env)
		if uri == "" {
			continue
		}
		ran = true
		t.Run(target.kind, func(t *testing.T) { fn(t, target.kind, uri) })
	}
	if !ran {
		t.Skip("DATAHELMSMAN_TEST_MYSQL_URI / DATAHELMSMAN_TEST_MARIADB_URI are not set")
	}
}

func openMy(t *testing.T, kind, uri string, readOnly bool) *DB {
	t.Helper()
	db, err := Open(context.Background(), kind, uri, Options{ReadOnly: readOnly})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestMySQLExplorer(t *testing.T) {
	eachMySQL(t, func(t *testing.T, kind, uri string) {
		db := openMy(t, kind, uri, false)
		ctx := context.Background()
		schemas, err := db.Schemas(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !contains(schemas, "shop") || !contains(schemas, "datahelmsman_dev") || contains(schemas, "mysql") || contains(schemas, "information_schema") || contains(schemas, "sys") {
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
		if strings.Join(names, ",") != "audit_log,blobs,customer_totals,customers,numbers,orders" {
			t.Fatalf("tables: %v", names)
		}
		if _, err := db.Tables(ctx, "nope"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("unknown schema: %v", err)
		}
	})
}

func TestMySQLDescribe(t *testing.T) {
	eachMySQL(t, func(t *testing.T, kind, uri string) {
		db := openMy(t, kind, uri, false)
		ctx := context.Background()
		orders, err := db.Describe(ctx, "shop", "orders")
		if err != nil {
			t.Fatal(err)
		}
		key := orders.PrimaryKey()
		if len(key) != 2 || key[0].Name != "customer_id" || key[1].Name != "number" {
			t.Fatalf("composite pk: %+v", key)
		}
		if len(orders.ForeignKeys) != 1 || !strings.Contains(orders.ForeignKeys[0].Definition, "REFERENCES `shop`.`customers` (`id`)") ||
			!strings.Contains(orders.ForeignKeys[0].Definition, "ON DELETE CASCADE") {
			t.Fatalf("fks: %+v", orders.ForeignKeys)
		}
		if fk := orders.ForeignKeys[0]; len(fk.Columns) != 1 || fk.Columns[0] != "customer_id" || fk.RefTable != "customers" || len(fk.RefColumns) != 1 || fk.RefColumns[0] != "id" || fk.RefSchema == "" {
			t.Fatalf("structured fk: %+v", fk)
		}
		if len(orders.Indexes) != 2 { // primary key and the total index (the primary key also serves the foreign key)
			t.Errorf("indexes: %+v", orders.Indexes)
		}
		for _, want := range []string{"CREATE TABLE `orders`", "PRIMARY KEY (`customer_id`,`number`)", "orders_total_idx"} {
			if !strings.Contains(orders.DDL, want) {
				t.Errorf("ddl lacks %q:\n%s", want, orders.DDL)
			}
		}
		customers, err := db.Describe(ctx, "shop", "customers")
		if err != nil {
			t.Fatal(err)
		}
		if id := customers.Columns[0]; id.PK != 1 || !strings.Contains(id.Extra, "auto_increment") || id.Nullable {
			t.Errorf("id column: %+v", id)
		}
		if customers.Columns[3].Default == nil || *customers.Columns[3].Default != "0.00" {
			t.Errorf("balance default: %v", customers.Columns[3].Default)
		}
		if customers.Columns[2].Default != nil {
			t.Errorf("name has no default, got %q", *customers.Columns[2].Default)
		}
		audit, err := db.Describe(ctx, "shop", "audit_log")
		if err != nil || len(audit.PrimaryKey()) != 0 {
			t.Fatalf("audit_log must have no pk: %+v %v", audit.PrimaryKey(), err)
		}
		view, err := db.Describe(ctx, "shop", "customer_totals")
		if err != nil || !strings.HasPrefix(view.DDL, "CREATE VIEW `customer_totals` AS") || strings.Contains(view.DDL, "`shop`.") {
			t.Fatalf("view: %v\n%s", err, view.DDL)
		}
	})
}

func TestMySQLReadFilterSortPage(t *testing.T) {
	eachMySQL(t, func(t *testing.T, kind, uri string) {
		db := openMy(t, kind, uri, false)
		ctx := context.Background()
		result, err := db.Read(ctx, "shop", "numbers", ReadRequest{Limit: 50, Offset: 1150, Sort: []SortKey{{Column: "n"}}})
		if err != nil || result.Total != 1200 || len(result.Rows) != 50 || result.Rows[0][0].Text != "1151" {
			t.Fatalf("page: total=%d rows=%d err=%v", result.Total, len(result.Rows), err)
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
		if row[3].Text != "12.50" || row[4].Text != "1" || !strings.Contains(row[7].Text, "lang") || row[8].Text != "line one\nline two" {
			t.Fatalf("formatting: %+v", row)
		}
		blobs, err := db.Read(ctx, "shop", "blobs", ReadRequest{Limit: 5, Sort: []SortKey{{Column: "id"}}})
		if err != nil || !blobs.Rows[0][1].Binary || !blobs.Rows[1][1].Null {
			t.Fatalf("blobs: %+v %v", blobs.Rows, err)
		}
	})
}

func TestMySQLFiltersCannotWrite(t *testing.T) {
	eachMySQL(t, func(t *testing.T, kind, uri string) {
		db := openMy(t, kind, uri, false)
		ctx := context.Background()
		for _, where := range []string{
			"1=1; DELETE FROM shop.audit_log",
			"1=1) OR (1=1",
			"1=1 # rest is hidden",
			"1=1 /*! OR 1=1 */",
			"'a' = 'a\\\\' ; DELETE FROM audit_log",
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
	})
}

func TestMySQLReadOnly(t *testing.T) {
	eachMySQL(t, func(t *testing.T, kind, uri string) {
		db := openMy(t, kind, uri, true)
		if _, err := db.sql.Exec("INSERT INTO shop.audit_log (message) VALUES ('x')"); err == nil {
			t.Fatal("write on a read-only connection succeeded")
		}
		if err := db.Insert(context.Background(), "shop", "customers", map[string]FieldValue{"email": {Text: "x@y"}}); !errors.Is(err, ErrReadOnly) {
			t.Fatalf("got %v", err)
		}
		ctx := context.Background()
		for _, script := range []string{"DELETE FROM shop.audit_log", "SET SESSION TRANSACTION READ WRITE", "COMMIT", "UPDATE shop.audit_log SET message = 'x'"} {
			if _, err := db.Console(ctx, ConsoleRequest{SQL: script, ReadOnly: true, Confirmed: true}); !errors.Is(err, ErrForbidden) {
				t.Errorf("%q: %v", script, err)
			}
		}
		res, err := db.Console(ctx, ConsoleRequest{SQL: "SELECT COUNT(*) FROM shop.audit_log", ReadOnly: true})
		if err != nil || res.Results[0].Rows[0][0].Text != "2" {
			t.Fatalf("read: %+v %v", res, err)
		}
	})
}

func TestMySQLWritesConvertTextToColumnTypes(t *testing.T) {
	eachMySQL(t, func(t *testing.T, kind, uri string) {
		db := openMy(t, kind, uri, false)
		ctx := context.Background()
		err := db.Insert(ctx, "shop", "customers", map[string]FieldValue{
			"id": {Default: true}, "email": {Text: "write-test@example.org"}, "name": {Null: true}, "balance": {Text: "1234.50"},
			"active": {Text: "0"}, "created_at": {Default: true}, "profile": {Text: `{"k": [1, 2]}`},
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
		if row[3].Text != "1234.50" || row[4].Text != "0" || !row[2].Null || !strings.Contains(row[7].Text, `"k"`) {
			t.Fatalf("row: %+v", row)
		}
		key := map[string]string{"id": result.Keys[0][0]}
		loaded, err := db.Row(ctx, "shop", "customers", key)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Update(ctx, "shop", "customers", key, loaded.Revision, map[string]FieldValue{"balance": {Text: "5"}, "active": {Text: "1"}}); err != nil {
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
	})
}

func TestMySQLCompositeKeyAndNoKey(t *testing.T) {
	eachMySQL(t, func(t *testing.T, kind, uri string) {
		db := openMy(t, kind, uri, false)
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
		// A table whose columns all have defaults takes an empty insert.
		if _, err := db.sql.Exec("CREATE TABLE datahelmsman_dev.empty_probe (id INT AUTO_INCREMENT PRIMARY KEY, at TIMESTAMP DEFAULT CURRENT_TIMESTAMP)"); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = db.sql.Exec("DROP TABLE IF EXISTS datahelmsman_dev.empty_probe") })
		if err := db.Insert(ctx, "datahelmsman_dev", "empty_probe", map[string]FieldValue{"id": {Default: true}}); err != nil {
			t.Fatalf("empty insert: %v", err)
		}
	})
}

func TestMySQLBigintKeysAreExact(t *testing.T) {
	eachMySQL(t, func(t *testing.T, kind, uri string) {
		db := openMy(t, kind, uri, false)
		ctx := context.Background()
		if _, err := db.sql.Exec("CREATE TABLE datahelmsman_dev.big_probe (id BIGINT PRIMARY KEY, label VARCHAR(10))"); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = db.sql.Exec("DROP TABLE IF EXISTS datahelmsman_dev.big_probe") })
		// Both ids map to the same double, so a float comparison would hit both.
		if _, err := db.sql.Exec("INSERT INTO datahelmsman_dev.big_probe VALUES (9007199254740993, 'a'), (9007199254740992, 'b')"); err != nil {
			t.Fatal(err)
		}
		if err := db.Update(ctx, "datahelmsman_dev", "big_probe", map[string]string{"id": "9007199254740993"}, "", map[string]FieldValue{"label": {Text: "changed"}}); err != nil {
			t.Fatal(err)
		}
		var other string
		if err := db.sql.QueryRow("SELECT label FROM datahelmsman_dev.big_probe WHERE id = 9007199254740992").Scan(&other); err != nil || other != "b" {
			t.Fatalf("the neighbouring row changed: %q %v", other, err)
		}
	})
}

func TestMySQLConsole(t *testing.T) {
	eachMySQL(t, func(t *testing.T, kind, uri string) {
		db := openMy(t, kind, uri, false)
		ctx := context.Background()
		result, err := db.Console(ctx, ConsoleRequest{SQL: `
			CREATE TEMPORARY TABLE scratch (id int, note text);
			INSERT INTO scratch VALUES (1, 'a;b'), (2, 'c\';d');
			SELECT COUNT(*) AS n FROM scratch; # trailing comment
			SHOW TABLES FROM shop;
			DESCRIBE shop.orders;`})
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Results) != 5 {
			t.Fatalf("results: %+v", result.Results)
		}
		for _, one := range result.Results {
			if one.Err != "" {
				t.Fatalf("statement failed: %+v", one)
			}
		}
		if result.Results[1].Affected != 2 || result.Results[2].Rows[0][0].Text != "2" || result.Results[2].Columns[0].Name != "n" || len(result.Results[3].Rows) != 6 {
			t.Fatalf("results: %+v", result.Results)
		}
		// Temporary tables and the selected database do not survive the run.
		if res, _ := db.Console(ctx, ConsoleRequest{SQL: "SELECT * FROM scratch"}); res.Results[0].Err == "" {
			t.Error("temporary table leaked into the next run")
		}
		if _, err := db.Console(ctx, ConsoleRequest{SQL: "USE shop; START TRANSACTION; DELETE FROM audit_log WHERE 1 = 0"}); err != nil {
			t.Fatal(err)
		}
		res, _ := db.Console(ctx, ConsoleRequest{SQL: "SELECT DATABASE()"})
		if got := res.Results[0].Rows[0][0].Text; got == "shop" {
			t.Error("USE leaked into the next run")
		}
		// LOAD DATA LOCAL would read a file of the machine running DataHelmsman.
		res, _ = db.Console(ctx, ConsoleRequest{SQL: "CREATE TEMPORARY TABLE t (l TEXT); LOAD DATA LOCAL INFILE '/etc/passwd' INTO TABLE t", Confirmed: true})
		if len(res.Results) < 2 || res.Results[1].Err == "" {
			t.Errorf("LOAD DATA LOCAL must fail: %+v", res.Results)
		}
	})
}

func TestMySQLConsoleServerSideChecks(t *testing.T) {
	eachMySQL(t, func(t *testing.T, kind, uri string) {
		db := openMy(t, kind, uri, false)
		ctx := context.Background()
		result, err := db.Console(ctx, ConsoleRequest{CheckOnly: true, SQL: "SELECT * FROM shop.customers; SELECT * FROM shop.nope; SELEC 1; SET @a = 1"})
		if err != nil {
			t.Fatal(err)
		}
		if !result.Results[0].Checked || result.Results[1].Err == "" || result.Results[2].Err == "" || result.Results[3].Err != "" {
			t.Fatalf("results: %+v", result.Results)
		}
		result, err = db.Console(ctx, ConsoleRequest{SQL: "INSERT INTO shop.audit_log (message) VALUES ('should not exist'); SELEC 1"})
		if err != nil || len(result.Results) != 1 || result.Results[0].Err == "" {
			t.Fatalf("results: %+v %v", result.Results, err)
		}
		read, _ := db.Read(ctx, "shop", "audit_log", ReadRequest{Limit: 5, Where: "message = 'should not exist'"})
		if read.Total != 0 {
			t.Fatal("statement ran before the syntax error was found")
		}
	})
}

func TestMySQLCreateAndDropTable(t *testing.T) {
	eachMySQL(t, func(t *testing.T, kind, uri string) {
		db := openMy(t, kind, uri, false)
		ctx := context.Background()
		_, _ = db.sql.Exec("DROP TABLE IF EXISTS datahelmsman_dev.ddl_probe")
		statement, err := db.CreateTable(ctx, TableSpec{Schema: "datahelmsman_dev", Name: "ddl_probe", Columns: []ColumnSpec{
			{Name: "id", Type: "bigint", PK: true, AutoIncrement: true},
			{Name: "label", Type: "varchar(20)", NotNull: true, Default: "x"},
			{Name: "price", Type: "decimal(8, 2)", Default: "9.5"},
			{Name: "at", Type: "timestamp", Default: "CURRENT_TIMESTAMP"},
		}})
		if err != nil {
			t.Fatalf("%s\n%v", statement, err)
		}
		if err := db.Insert(ctx, "datahelmsman_dev", "ddl_probe", map[string]FieldValue{"id": {Default: true}}); err != nil {
			t.Fatal(err)
		}
		info, err := db.Describe(ctx, "datahelmsman_dev", "ddl_probe")
		if err != nil || len(info.PrimaryKey()) != 1 || !strings.Contains(info.DDL, "AUTO_INCREMENT") {
			t.Fatalf("describe: %+v %v", info.DDL, err)
		}
		if _, err := db.CreateTable(ctx, TableSpec{Schema: "datahelmsman_dev", Name: "ddl_probe", Columns: []ColumnSpec{{Name: "a", Type: "text"}}}); !errors.Is(err, ErrBadValue) {
			t.Errorf("duplicate: %v", err)
		}
		if _, err := db.CreateTable(ctx, TableSpec{Schema: "datahelmsman_dev", Name: "ddl_bad", Columns: []ColumnSpec{{Name: "a", Type: "text", AutoIncrement: true}}}); !errors.Is(err, ErrBadSpec) {
			t.Errorf("auto increment on text: %v", err)
		}
		if err := db.DropTable(ctx, "datahelmsman_dev", "ddl_probe"); err != nil {
			t.Fatal(err)
		}
		if err := db.DropTable(ctx, "datahelmsman_dev", "ddl_probe"); !errors.Is(err, ErrNotFound) {
			t.Errorf("drop unknown: %v", err)
		}
	})
}

func TestMySQLDatabases(t *testing.T) {
	eachMySQL(t, func(t *testing.T, kind, uri string) {
		db := openMy(t, kind, uri, false)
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
			if database.Name == "mysql" || database.Name == "sys" {
				t.Errorf("system database listed: %s", database.Name)
			}
		}
		if !current || !probe {
			t.Fatalf("list: %+v", list)
		}
		if err := db.DropDatabase(ctx, "datahelmsman_dev"); !errors.Is(err, ErrBadValue) {
			t.Errorf("dropping the current database: %v", err)
		}
		if err := db.DropDatabase(ctx, "datahelmsman_probe`; DROP DATABASE datahelmsman_dev; --"); !errors.Is(err, ErrNotFound) {
			t.Errorf("injected name: %v", err)
		}
		if err := db.DropDatabase(ctx, "datahelmsman_probe"); err != nil {
			t.Fatal(err)
		}
		if err := openMy(t, kind, uri, true).CreateDatabase(ctx, "nope"); !errors.Is(err, ErrReadOnly) {
			t.Errorf("read-only create: %v", err)
		}
	})
}

// TestMySQLDumpRoundTrip dumps the shop database, restores the script under
// another database name and dumps that again: the scripts must be identical.
func TestMySQLDumpRoundTrip(t *testing.T) {
	eachMySQL(t, func(t *testing.T, kind, uri string) {
		db := openMy(t, kind, uri, false)
		ctx := context.Background()
		script := dumpToString(t, db, DumpRequest{Schema: "shop", Name: "fixture"})
		for _, want := range []string{"CREATE DATABASE IF NOT EXISTS `shop`", "USE `shop`;", "CREATE TABLE `customers`", "INSERT INTO `shop`.`customers`",
			"CREATE VIEW `customer_totals`", "X'00FF10'", "FOREIGN KEY", "AUTO_INCREMENT="} {
			if !strings.Contains(script, want) {
				t.Errorf("dump lacks %q", want)
			}
		}
		if strings.Index(script, "INSERT INTO") > strings.Index(script, "CREATE VIEW") {
			t.Error("views must come after the data")
		}

		_, _ = db.sql.Exec("DROP DATABASE IF EXISTS datahelmsman_restore")
		t.Cleanup(func() { _, _ = db.sql.Exec("DROP DATABASE IF EXISTS datahelmsman_restore") })
		relocated := strings.ReplaceAll(script, "`shop`", "`datahelmsman_restore`")
		restoreScript(t, db.sql, relocated, mysqlDialect{}.CheckOptions())

		again := dumpToString(t, db, DumpRequest{Schema: "datahelmsman_restore", Name: "fixture"})
		again = strings.ReplaceAll(again, "`datahelmsman_restore`", "`shop`")
		if volatileHeader.ReplaceAllString(script, "") != volatileHeader.ReplaceAllString(again, "") {
			a, b := strings.Split(volatileHeader.ReplaceAllString(script, ""), "\n"), strings.Split(volatileHeader.ReplaceAllString(again, ""), "\n")
			for i := 0; i < len(a) && i < len(b); i++ {
				if a[i] != b[i] {
					t.Fatalf("round trip differs at line %d:\n original: %s\n restored: %s", i, a[i], b[i])
				}
			}
			t.Fatalf("round trip differs in length: %d vs %d lines", len(a), len(b))
		}
		// Values survived byte for byte, including the AUTO_INCREMENT counter.
		var name string
		if err := db.sql.QueryRow("SELECT name FROM datahelmsman_restore.customers WHERE id = 3").Scan(&name); err != nil || name != `Miles "Chief" O'Brien \ back` {
			t.Fatalf("restored value: %q %v", name, err)
		}
		if err := db.Insert(ctx, "datahelmsman_restore", "customers", map[string]FieldValue{"id": {Default: true}, "email": {Text: "after-restore@example.org"}}); err != nil {
			t.Fatalf("auto increment not restored: %v", err)
		}
		var id int
		if err := db.sql.QueryRow("SELECT id FROM datahelmsman_restore.customers WHERE email = 'after-restore@example.org'").Scan(&id); err != nil || id <= 3 {
			t.Fatalf("next id: %d %v", id, err)
		}
	})
}

func TestMySQLDumpSelection(t *testing.T) {
	eachMySQL(t, func(t *testing.T, kind, uri string) {
		db := openMy(t, kind, uri, false)
		one := dumpToString(t, db, DumpRequest{Schema: "shop", Table: "orders", SchemaOnly: true})
		if strings.Contains(one, "INSERT INTO") || strings.Contains(one, "CREATE TABLE `customers`") {
			t.Errorf("selection:\n%s", one)
		}
		view := dumpToString(t, db, DumpRequest{Schema: "shop", Table: "customer_totals"})
		if !strings.Contains(view, "CREATE VIEW `customer_totals`") || strings.Contains(view, ";;") {
			t.Errorf("view:\n%s", view)
		}
		numbers := dumpToString(t, db, DumpRequest{Schema: "shop", Table: "numbers", DataOnly: true})
		if got := strings.Count(numbers, "INSERT INTO"); got != 3 {
			t.Errorf("1200 rows should need 3 statements, got %d", got)
		}
	})
}
