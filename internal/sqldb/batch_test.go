package sqldb

import (
	"context"
	"errors"
	"testing"
)

func names(t *testing.T, db *DB, where string) string {
	t.Helper()
	result, err := db.Read(context.Background(), "main", "users", ReadRequest{Limit: 50, Where: where, OrderBy: "id"})
	if err != nil {
		t.Fatal(err)
	}
	text := ""
	for _, row := range result.Rows {
		text += row[1].Text + ","
	}
	return text
}

func TestApplyChangesIsAllOrNothing(t *testing.T) {
	db, _ := openFixture(t, false)
	ctx := context.Background()
	rename := func(id, from, to string) RowChange {
		return RowChange{
			Key: map[string]string{"id": id}, Values: map[string]FieldValue{"name": {Text: to}},
			Original: map[string]FieldValue{"name": {Text: from}},
		}
	}
	err := db.ApplyChanges(ctx, "main", "users", []RowChange{
		rename("1", "user01", "first"), rename("2", "user02", "second"), {Key: map[string]string{"id": "3"}, Delete: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := names(t, db, "id <= 4"); got != "first,second,user04," {
		t.Fatalf("after commit: %q", got)
	}

	// The second change violates the unique index: the first must roll back.
	err = db.ApplyChanges(ctx, "main", "users", []RowChange{rename("4", "user04", "fourth"), rename("5", "user05", "first")})
	if !errors.Is(err, ErrBadValue) {
		t.Fatalf("unique violation: %v", err)
	}
	if got := names(t, db, "id IN (4, 5)"); got != "user04,user05," {
		t.Errorf("a failed batch left changes: %q", got)
	}

	// A value changed since the page was loaded is a conflict.
	err = db.ApplyChanges(ctx, "main", "users", []RowChange{rename("4", "stale", "x")})
	if !errors.Is(err, ErrConflict) {
		t.Errorf("stale original: %v", err)
	}
	// Primary keys cannot change, unknown columns and rows are refused.
	for name, change := range map[string]RowChange{
		"pk":      {Key: map[string]string{"id": "4"}, Values: map[string]FieldValue{"id": {Text: "99"}}},
		"column":  {Key: map[string]string{"id": "4"}, Values: map[string]FieldValue{"nope": {Text: "x"}}},
		"missing": {Key: map[string]string{"id": "9999"}, Delete: true},
	} {
		if err := db.ApplyChanges(ctx, "main", "users", []RowChange{change}); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
	tooMany := make([]RowChange, MaxBatchChanges+1)
	if err := db.ApplyChanges(ctx, "main", "users", tooMany); !errors.Is(err, ErrBadValue) {
		t.Errorf("too many: %v", err)
	}
}

func TestApplyChangesRefusesReadOnlyAndKeylessTables(t *testing.T) {
	ro, _ := openFixture(t, true)
	if err := ro.ApplyChanges(context.Background(), "main", "users", []RowChange{{Key: map[string]string{"id": "1"}, Delete: true}}); !errors.Is(err, ErrReadOnly) {
		t.Errorf("read-only: %v", err)
	}
	db, _ := openFixture(t, false)
	if err := db.ApplyChanges(context.Background(), "main", "we\"ird", []RowChange{{Key: map[string]string{"a": "1"}, Delete: true}}); !errors.Is(err, ErrNoPrimaryKey) {
		t.Errorf("no key: %v", err)
	}
}
