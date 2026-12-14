//go:build integration

package sqldb

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// checkRelations runs on every engine: orders.customer_id references
// customers.id in the shop fixtures.
func checkRelations(t *testing.T, db *DB) {
	t.Helper()
	ctx := context.Background()
	references, err := db.ReferencedBy(ctx, "shop", "customers")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, reference := range references {
		if reference.Table == "orders" && len(reference.Key.Columns) == 1 && reference.Key.Columns[0] == "customer_id" {
			found = true
		}
	}
	if !found {
		t.Fatalf("customers is not reported as referenced by orders: %+v", references)
	}
	// Orders of customer 1 are two rows in the fixtures.
	result, err := db.Read(ctx, "shop", "orders", ReadRequest{Match: []Match{{Column: "customer_id", Value: "1"}}, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if result.Total != 2 || len(result.Rows) != 2 {
		t.Errorf("match customer_id=1: total=%d rows=%d", result.Total, len(result.Rows))
	}
	if len(result.ForeignKeys) != 1 || result.ForeignKeys[0].RefTable != "customers" {
		t.Errorf("foreign keys: %+v", result.ForeignKeys)
	}
	// The snippet statement runs on the engine and finds the same rows.
	statement, err := db.SelectSQL(ctx, "shop", "orders", ReadRequest{Match: []Match{{Column: "customer_id", Value: "1"}}, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := db.sql.QueryContext(ctx, statement)
	if err != nil {
		t.Fatalf("%s: %v", statement, err)
	}
	count := 0
	for rows.Next() {
		count++
	}
	_ = rows.Close()
	if count != 2 {
		t.Errorf("%s returned %d rows, want 2", statement, count)
	}
	graph, err := db.Graph(ctx, "shop")
	if err != nil {
		t.Fatal(err)
	}
	related := false
	for _, info := range graph.Tables {
		for _, key := range info.ForeignKeys {
			related = related || (info.Table.Name == "orders" && key.RefTable == "customers")
		}
		if info.Table.View {
			t.Errorf("view %s in the graph", info.Table.Name)
		}
	}
	if !related || len(graph.Tables) < 4 {
		t.Errorf("graph: %d tables, orders→customers found: %v", len(graph.Tables), related)
	}
	hostile, err := db.Read(ctx, "shop", "orders", ReadRequest{Match: []Match{{Column: "note", Value: "x' OR '1'='1"}}, Limit: 10})
	if err != nil || hostile.Total != 0 {
		t.Errorf("hostile value: total=%d err=%v", hostile.Total, err)
	}
}

func TestPostgresRelations(t *testing.T) { checkRelations(t, openPG(t, false)) }

func TestMySQLRelations(t *testing.T) {
	eachMySQL(t, func(t *testing.T, kind, uri string) { checkRelations(t, openMy(t, kind, uri, false)) })
}

func TestMSSQLRelations(t *testing.T) { checkRelations(t, openMS(t, false)) }

func checkExplain(t *testing.T, db *DB, supported bool) {
	t.Helper()
	result, err := db.Console(context.Background(), ConsoleRequest{SQL: "SELECT * FROM shop.customers WHERE id = 1", Explain: true})
	if !supported {
		if err == nil {
			t.Fatal("explain should be refused on this engine")
		}
		return
	}
	if err != nil || len(result.Results) != 1 || result.Results[0].Err != "" || len(result.Results[0].Rows) == 0 {
		t.Fatalf("explain: %+v, %v", result, err)
	}
}

func TestPostgresExplain(t *testing.T) { checkExplain(t, openPG(t, false), true) }

func TestMySQLExplain(t *testing.T) {
	eachMySQL(t, func(t *testing.T, kind, uri string) { checkExplain(t, openMy(t, kind, uri, false), true) })
}

func TestMSSQLExplainIsRefused(t *testing.T) { checkExplain(t, openMS(t, false), false) }

func checkImport(t *testing.T, db *DB) {
	t.Helper()
	ctx := context.Background()
	cleanup := func() { _, _ = db.sql.ExecContext(ctx, "DELETE FROM shop.orders WHERE number >= 900") }
	cleanup()
	t.Cleanup(cleanup)
	count := func() int {
		var n int
		if err := db.sql.QueryRowContext(ctx, "SELECT COUNT(*) FROM shop.orders WHERE number >= 900").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	file := "customer_id,number,total,note\n1,900,12.50,first\n1,901,3,\n2,902,0.99,\"a,b\"\n"
	dry, err := db.ImportCSV(ctx, "shop", "orders", strings.NewReader(file), ImportOptions{EmptyAsNull: true, DryRun: true})
	if err != nil || dry.Rows != 3 || count() != 0 {
		t.Fatalf("dry run: %+v %v count=%d", dry, err, count())
	}
	result, err := db.ImportCSV(ctx, "shop", "orders", strings.NewReader(file), ImportOptions{EmptyAsNull: true})
	if err != nil || result.Rows != 3 || count() != 3 {
		t.Fatalf("import: %+v %v count=%d", result, err, count())
	}
	// The same keys again: the server refuses, and nothing from this file stays.
	if _, err := db.ImportCSV(ctx, "shop", "orders", strings.NewReader("customer_id,number,total\n1,903,1\n1,900,1\n"), ImportOptions{}); !errors.Is(err, ErrBadValue) {
		t.Errorf("duplicate key: %v", err)
	}
	if count() != 3 {
		t.Errorf("a failed import left rows: %d", count())
	}
	if _, err := db.ImportCSV(ctx, "shop", "orders", strings.NewReader("customer_id,number,total\n1,904,not-a-number\n"), ImportOptions{}); !errors.Is(err, ErrBadValue) {
		t.Errorf("bad number: %v", err)
	}
}

func TestPostgresImport(t *testing.T) { checkImport(t, openPG(t, false)) }

func TestMySQLImport(t *testing.T) {
	eachMySQL(t, func(t *testing.T, kind, uri string) { checkImport(t, openMy(t, kind, uri, false)) })
}

func TestMSSQLImport(t *testing.T) { checkImport(t, openMS(t, false)) }

func checkBatch(t *testing.T, db *DB) {
	t.Helper()
	ctx := context.Background()
	cleanup := func() { _, _ = db.sql.ExecContext(ctx, "DELETE FROM shop.orders WHERE number >= 910") }
	cleanup()
	t.Cleanup(cleanup)
	file := "customer_id,number,total,note\n1,910,1,a\n1,911,2,b\n1,912,3,c\n"
	if _, err := db.ImportCSV(ctx, "shop", "orders", strings.NewReader(file), ImportOptions{}); err != nil {
		t.Fatal(err)
	}
	read := func() map[string]string {
		result, err := db.Read(ctx, "shop", "orders", ReadRequest{Where: "number >= 910", Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		notes := map[string]string{}
		var number, note int
		for index, column := range result.Columns {
			switch column.Name {
			case "number":
				number = index
			case "note":
				note = index
			}
		}
		for _, row := range result.Rows {
			notes[row[number].Text] = row[note].Text
		}
		return notes
	}
	result, _ := db.Read(ctx, "shop", "orders", ReadRequest{Where: "number >= 910", Limit: 10, OrderBy: "number"})
	var pk []string
	for _, column := range result.Columns {
		if column.PK > 0 {
			pk = append(pk, column.Name)
		}
	}
	keyOf := func(row int) map[string]string {
		key := map[string]string{}
		for index, name := range pk {
			key[name] = result.Keys[row][index]
		}
		return key
	}
	note := func(row int, from, to string) RowChange {
		return RowChange{Key: keyOf(row), Values: map[string]FieldValue{"note": {Text: to}}, Original: map[string]FieldValue{"note": {Text: from}}}
	}
	// A conflict in the second change undoes the first.
	err := db.ApplyChanges(ctx, "shop", "orders", []RowChange{note(0, "a", "A"), note(1, "stale", "B")})
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("stale original: %v", err)
	}
	if got := read(); got["910"] != "a" {
		t.Errorf("a failed batch left changes: %v", got)
	}
	err = db.ApplyChanges(ctx, "shop", "orders", []RowChange{note(0, "a", "A"), {Key: keyOf(1), Delete: true}, note(2, "c", "C")})
	if err != nil {
		t.Fatal(err)
	}
	got := read()
	if _, deleted := got["911"]; deleted || got["910"] != "A" || got["912"] != "C" {
		t.Errorf("after commit: %v", got)
	}
}

func TestPostgresBatch(t *testing.T) { checkBatch(t, openPG(t, false)) }

func TestMySQLBatch(t *testing.T) {
	eachMySQL(t, func(t *testing.T, kind, uri string) { checkBatch(t, openMy(t, kind, uri, false)) })
}

func TestMSSQLBatch(t *testing.T) { checkBatch(t, openMS(t, false)) }
