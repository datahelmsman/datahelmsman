package sqldb

import (
	"context"
	"testing"
)

func TestSearchFindsTablesAndColumnsIgnoringCase(t *testing.T) {
	db, _ := openFixture(t, false)
	result, err := db.Search(context.Background(), "ID")
	if err != nil || len(result.Hits) == 0 {
		t.Fatalf("search: %+v %v", result, err)
	}
	for _, hit := range result.Hits {
		if hit.Table == "" {
			t.Errorf("hit without table: %+v", hit)
		}
	}
	none, err := db.Search(context.Background(), "no-such-name-zzz")
	if err != nil || len(none.Hits) != 0 {
		t.Errorf("unexpected hits: %+v %v", none, err)
	}
	empty, _ := db.Search(context.Background(), "  ")
	if len(empty.Hits) != 0 {
		t.Errorf("empty query matched: %+v", empty)
	}
}
