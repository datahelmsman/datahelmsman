//go:build integration

package service_test

import (
	"os"
	"strings"
	"testing"

	"github.com/datahelmsman/datahelmsman/internal/config"
)

func TestCouchbase(t *testing.T) {
	uri := os.Getenv("DATAHELMSMAN_TEST_COUCHBASE_URI")
	if uri == "" {
		t.Skip("DATAHELMSMAN_TEST_COUCHBASE_URI is not set")
	}
	pool, _, _ := managed(t)
	ctx := t.Context()
	for name, ro := range map[string]bool{"cb": false, "cb-ro": true} {
		if err := pool.AddConnection(alice, config.Connection{Kind: config.KindCouchbase, Name: name, URI: uri, ReadOnly: ro}); err != nil {
			t.Fatal(err)
		}
	}
	id, ro := idOf(t, pool, alice, "cb"), idOf(t, pool, alice, "cb-ro")
	if err := pool.Ping(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.CBExec(ctx, id, "DELETE FROM demo.shop.orders", false, false); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO demo.shop.orders (KEY, VALUE) VALUES ("o1", {"n": 1, "who": "a"})`,
		`INSERT INTO demo.shop.orders (KEY, VALUE) VALUES ("o2", {"n": 2, "who": "b"})`,
	} {
		if _, err := pool.CBExec(ctx, id, stmt, false, false); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	t.Cleanup(func() { _, _ = pool.CBExec(t.Context(), id, "DELETE FROM demo.shop.orders", false, false) })
	all, err := pool.CBKeyspaces(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, k := range all {
		found = found || (k.Bucket == "demo" && k.Scope == "shop" && k.Collection == "orders")
	}
	if !found {
		t.Fatalf("keyspaces: %v", all)
	}
	page, err := pool.CBRead(ctx, id, "demo", "shop", "orders", "")
	if err != nil || len(page.Rows) != 2 || page.Rows[0][0] != "o1" {
		t.Fatalf("read: %+v %v", page, err)
	}
	if _, err := pool.CBRead(ctx, id, "demo", "shop", "nope", ""); err == nil {
		t.Error("missing collection read")
	}
	res, err := pool.CBExec(ctx, id, "SELECT who, n FROM demo.shop.orders ORDER BY n", false, false)
	if err != nil || len(res.Rows) != 2 || strings.Join(res.Columns, ",") != "n,who" {
		t.Fatalf("select: %+v %v", res, err)
	}
	if _, err := pool.CBExec(ctx, ro, `INSERT INTO demo.shop.orders (KEY, VALUE) VALUES ("x", {})`, false, false); err == nil {
		t.Error("write succeeded on read-only connection")
	}
	if _, err := pool.CBExec(ctx, id, "DELETE FROM demo.shop.orders", false, true); err == nil {
		t.Error("delete succeeded with no-delete")
	}
}
