package sqldb

import (
	"context"
	"errors"
	"testing"
)

func TestSQLiteInsertUpdateDelete(t *testing.T) {
	db, _ := openFixture(t, false)
	ctx := context.Background()
	err := db.Insert(ctx, "main", "users", map[string]FieldValue{
		"id": {Default: true}, "name": {Text: "new'; DROP TABLE users; --"}, "score": {Text: "7.25"}, "data": {Null: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := db.Read(ctx, "main", "users", ReadRequest{Limit: 1, Where: `name LIKE 'new%'`})
	if err != nil || result.Total != 1 || result.Rows[0][1].Text != "new'; DROP TABLE users; --" || result.Rows[0][2].Text != "7.25" || len(result.Keys) != 1 {
		t.Fatalf("inserted: %+v %v", result, err)
	}
	key := map[string]string{"id": result.Keys[0][0]}

	row, err := db.Row(ctx, "main", "users", key)
	if err != nil || row.Cells[1].Text != "new'; DROP TABLE users; --" || row.Revision == "" {
		t.Fatalf("row: %+v %v", row, err)
	}
	if err := db.Update(ctx, "main", "users", key, row.Revision, map[string]FieldValue{"name": {Text: "renamed"}, "score": {Null: true}}); err != nil {
		t.Fatal(err)
	}
	// The old revision is stale now.
	if err := db.Update(ctx, "main", "users", key, row.Revision, map[string]FieldValue{"name": {Text: "lost update"}}); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale update: %v", err)
	}
	after, err := db.Row(ctx, "main", "users", key)
	if err != nil || after.Cells[1].Text != "renamed" || !after.Cells[2].Null {
		t.Fatalf("after: %+v %v", after, err)
	}
	// Primary keys cannot be edited, unknown columns are refused.
	if err := db.Update(ctx, "main", "users", key, "", map[string]FieldValue{"id": {Text: "999"}}); !errors.Is(err, ErrBadValue) {
		t.Errorf("pk update: %v", err)
	}
	if err := db.Update(ctx, "main", "users", key, "", map[string]FieldValue{`x" = 1; --`: {Text: "1"}}); !errors.Is(err, ErrBadValue) {
		t.Errorf("unknown column: %v", err)
	}
	// Constraint violations come back as user errors.
	if err := db.Update(ctx, "main", "users", key, "", map[string]FieldValue{"name": {Text: "user01"}}); !errors.Is(err, ErrBadValue) {
		t.Errorf("unique violation: %v", err)
	}
	if err := db.Delete(ctx, "main", "users", key); err != nil {
		t.Fatal(err)
	}
	if err := db.Delete(ctx, "main", "users", key); !errors.Is(err, ErrNotFound) {
		t.Errorf("second delete: %v", err)
	}
	if _, err := db.Row(ctx, "main", "users", key); !errors.Is(err, ErrNotFound) {
		t.Errorf("row after delete: %v", err)
	}
}

func TestWritesNeedAPrimaryKeyAndAWritableConnection(t *testing.T) {
	db, _ := openFixture(t, false)
	ctx := context.Background()
	result, err := db.Read(ctx, "main", `we"ird`, ReadRequest{Limit: 5})
	if err != nil || result.Keys != nil {
		t.Fatalf("keys for a table without pk: %v %v", result.Keys, err)
	}
	if err := db.Insert(ctx, "main", `we"ird`, map[string]FieldValue{"a": {Text: "1"}}); !errors.Is(err, ErrNoPrimaryKey) {
		t.Errorf("insert: %v", err)
	}
	if err := db.Delete(ctx, "main", "names", map[string]string{}); !errors.Is(err, ErrNoPrimaryKey) {
		t.Errorf("delete in view: %v", err)
	}
	if err := db.Delete(ctx, "main", "users", map[string]string{"name": "x"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("wrong key columns: %v", err)
	}
	ro, _ := openFixture(t, true)
	if err := ro.Insert(ctx, "main", "users", map[string]FieldValue{"name": {Text: "x"}}); !errors.Is(err, ErrReadOnly) {
		t.Errorf("read-only insert: %v", err)
	}
	if err := ro.Delete(ctx, "main", "users", map[string]string{"id": "1"}); !errors.Is(err, ErrReadOnly) {
		t.Errorf("read-only delete: %v", err)
	}
}

func TestInsertAllDefaults(t *testing.T) {
	db, _ := openFixture(t, false)
	if err := db.Insert(context.Background(), "main", "users", nil); err != nil {
		t.Fatal(err)
	}
}
