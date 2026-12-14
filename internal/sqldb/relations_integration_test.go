//go:build integration

package sqldb

import (
	"context"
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
