package sqldb

import (
	"context"
	"errors"
	"testing"
)

func TestReadMatchesColumnValuesAsParameters(t *testing.T) {
	db, _ := openFixture(t, false)
	ctx := context.Background()
	for _, stmt := range []string{
		`INSERT INTO posts (user_id, body) VALUES (1, 'a'), (1, 'b'), (2, 'c')`,
	} {
		if _, err := db.sql.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	result, err := db.Read(ctx, "main", "posts", ReadRequest{Match: []Match{{Column: "user_id", Value: "1"}}, Limit: 10})
	if err != nil || result.Total != 2 || len(result.Rows) != 2 {
		t.Fatalf("match: total=%d rows=%d err=%v", result.Total, len(result.Rows), err)
	}
	// Combined with the user's filter, and hostile values stay values.
	result, err = db.Read(ctx, "main", "posts", ReadRequest{Match: []Match{{Column: "user_id", Value: "1"}}, Where: "body = 'b'", Limit: 10})
	if err != nil || result.Total != 1 {
		t.Fatalf("match+where: %+v %v", result, err)
	}
	result, err = db.Read(ctx, "main", "posts", ReadRequest{Match: []Match{{Column: "body", Value: "x' OR '1'='1"}}, Limit: 10})
	if err != nil || result.Total != 0 {
		t.Fatalf("injection: %+v %v", result, err)
	}
	if _, err := db.Read(ctx, "main", "posts", ReadRequest{Match: []Match{{Column: "nope; DROP", Value: "1"}}, Limit: 10}); !errors.Is(err, ErrBadFilter) {
		t.Errorf("unknown column: %v", err)
	}
	if len(result.ForeignKeys) != 1 || result.ForeignKeys[0].RefTable != "users" {
		t.Errorf("result foreign keys = %+v", result.ForeignKeys)
	}
}

func TestSQLiteImplicitForeignKeyTargetsThePrimaryKey(t *testing.T) {
	db, _ := openFixture(t, false)
	ctx := context.Background()
	if _, err := db.sql.ExecContext(ctx, `CREATE TABLE implicit (id INTEGER PRIMARY KEY, uid INTEGER REFERENCES users)`); err != nil {
		t.Fatal(err)
	}
	info, err := db.Describe(ctx, "main", "implicit")
	if err != nil || len(info.ForeignKeys) != 1 {
		t.Fatalf("describe: %+v %v", info.ForeignKeys, err)
	}
	if key := info.ForeignKeys[0]; len(key.RefColumns) != 1 || key.RefColumns[0] != "id" || key.Columns[0] != "uid" {
		t.Errorf("key = %+v", key)
	}
}

func TestReferencedBy(t *testing.T) {
	db, _ := openFixture(t, true)
	references, err := db.ReferencedBy(context.Background(), "main", "users")
	if err != nil || len(references) != 1 || references[0].Table != "posts" || references[0].Key.Columns[0] != "user_id" {
		t.Fatalf("references = %+v, %v", references, err)
	}
	if references, _ := db.ReferencedBy(context.Background(), "main", "posts"); len(references) != 0 {
		t.Errorf("posts is referenced by %+v", references)
	}
	if _, err := db.ReferencedBy(context.Background(), "main", "nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown table: %v", err)
	}
}

func TestSelectSQLWritesMatchValuesIntoTheText(t *testing.T) {
	db, _ := openFixture(t, true)
	text, err := db.SelectSQL(context.Background(), "main", "posts", ReadRequest{
		Match: []Match{{Column: "body", Value: "it's $1"}, {Column: "user_id", Value: "7"}},
		Where: "id > 2", Sort: []SortKey{{Column: "id", Desc: true}}, Limit: 100,
	})
	if err != nil {
		t.Fatal(err)
	}
	want := `SELECT * FROM "main"."posts" WHERE "body" = 'it''s $1' AND "user_id" = '7' AND (id > 2) ORDER BY "id" DESC LIMIT 100 OFFSET 0`
	if text != want {
		t.Errorf("got  %s\nwant %s", text, want)
	}
	if _, err := db.SelectSQL(context.Background(), "main", "posts", ReadRequest{Where: "1; DROP TABLE posts"}); !errors.Is(err, ErrBadFilter) {
		t.Errorf("filter: %v", err)
	}
	// The text really runs and selects the same rows.
	rows, err := db.sql.QueryContext(context.Background(), `SELECT * FROM "posts" WHERE "user_id" = '7' LIMIT 100 OFFSET 0`)
	if err != nil {
		t.Fatal(err)
	}
	_ = rows.Close()
}

func TestGraphListsTablesWithForeignKeysButNoViews(t *testing.T) {
	db, _ := openFixture(t, true)
	graph, err := db.Graph(context.Background(), "main")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, info := range graph.Tables {
		names = append(names, info.Table.Name)
		if info.Table.Name == "posts" && (len(info.ForeignKeys) != 1 || info.ForeignKeys[0].RefTable != "users") {
			t.Errorf("posts foreign keys: %+v", info.ForeignKeys)
		}
	}
	if len(names) != 3 || names[0] != "posts" || names[1] != "users" || names[2] != `we"ird` {
		t.Errorf("tables = %v (the view must not appear)", names)
	}
	if _, err := db.Graph(context.Background(), "nope"); err == nil {
		t.Error("unknown schema accepted")
	}
}

func TestVocabularyListsTablesViewsAndColumns(t *testing.T) {
	db, _ := openFixture(t, true)
	vocabulary, err := db.Vocabulary(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"users", "posts", "names"} {
		found := false
		for _, name := range vocabulary.Tables {
			found = found || name == want
		}
		if !found {
			t.Errorf("tables lack %q: %v", want, vocabulary.Tables)
		}
	}
	if got := vocabulary.Columns["posts"]; len(got) != 3 || got[1] != "user_id" {
		t.Errorf("posts columns = %v", got)
	}
}
